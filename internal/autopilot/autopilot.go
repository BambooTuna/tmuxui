// Package autopilot は herdr 上で確認待ち (blocked) になったコーディングエージェントに代わりに答える。
//
// 普段は agent.list を数秒おきに見るだけで LLM は使わない。blocked を見つけたら画面と
// 実行しようとしている操作を Claude に渡し、使う人が文章で書いた条件で判断させる。
//   - approve  → 承認キーを送る
//   - deny     → 却下キーを送る
//   - escalate → 何もしない (本人が答える)
//
// 判断の結果は判断ログ (log.jsonl) に残し、設定に応じて Web Push で知らせる。
// autopilot が止まっている間も、確認待ちが出たら知らせられる。
package autopilot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/BambooTuna/tmuxui/internal/backend/herdr"
	"github.com/BambooTuna/tmuxui/internal/prefs"
	"github.com/BambooTuna/tmuxui/internal/push"
)

const (
	tickInterval = 5 * time.Second
	// focused は herdr 上で最後に触った pane というだけで、本人が見ているとは限らない。
	// 入力の衝突を避けて少し待ち、放置されていたら捌く。
	focusGrace = 30 * time.Second
	// キーを送ってから、確認が消えたかを見るまでの待ち時間
	settleWait = 3 * time.Second
	// 判断 1 回の締切。判断は 1 件ずつ順番に行うので、API の応答が返らないと全 pane の確認が止まる
	// (SDK の既定の締切は 10 分)。打ち切って次の周回でやり直す。普段は数秒〜十数秒で返る。
	judgeTimeout = 60 * time.Second
	// 根拠として書き写された発言の最短の長さ。「はい」のような、どこにでもある言葉を根拠にさせない
	minQuoteLen = 5
	// 画面で省略された確認について、tool 呼び出しの全文が transcript に書かれるのを待つ上限
	toolWait = 20 * time.Second
	// 同じ確認で続けて失敗したら 1 回だけ知らせる回数
	failNotifyAt = 3
	maxEvents    = 50
)

// Agents は autopilot が使う herdr の操作 (herdr.HerdrBackend が実装する)。
type Agents interface {
	ListAgents() ([]herdr.Agent, error)
	GetAgent(target string) (herdr.Agent, error)
	ReadAgentScreen(target string) (string, error)
	SendAgentKeys(target string, keys []string) error
	CloseWorkspace(workspaceID string) error
}

type Judge interface {
	Configured() bool
	Judge(ctx context.Context, req Request) (Decision, error)
}

type Notifier interface {
	Send(ctx context.Context, m push.Message) (int, error)
}

// Request は判断の入力。
type Request struct {
	Agent       herdr.Agent
	Screen      string
	PendingTool string // Claude Code の transcript から取った確認待ちの tool 呼び出し全文 (取れなければ空)
	Requests    string // このセッションでエージェントに送られた発言の抜粋 (取れなければ空)
	Delegated   bool   // 他のエージェントが担当として起こしたセッション (Requests は親エージェントが書いた依頼文)
	Approve     string
	Deny        string
}

// Decision は判断の結果。Keys は approve / deny のときに押すキー。
type Decision struct {
	Decision string `json:"decision"` // approve | deny | escalate
	// Basis は条件のどの扱いに当たると見たか: always (無条件で承認) | requested (頼まれた作業の一部なら承認) |
	// named (その操作を名指しで頼まれたときだけ承認) | owner (本人に回す)
	Basis string `json:"basis"`
	// RequestQuote は Basis が requested / named のとき、根拠にした持ち主の発言の書き写し
	RequestQuote string   `json:"request_quote"`
	Keys         []string `json:"keys"`
	Reason       string   `json:"reason"`
	Summary      string   `json:"summary"`
}

// Settings は preferences.json の "autopilot" キー。
type Settings struct {
	Enabled         bool `json:"enabled"`
	NotifyDecisions bool `json:"notifyDecisions"` // 承認・却下したときも知らせる
	NotifyBlocked   bool `json:"notifyBlocked"`   // autopilot が止まっている間に確認待ちが出たら知らせる
}

func loadSettings(p *prefs.Preferences) Settings {
	s := Settings{NotifyBlocked: true}
	if raw, ok := p.GetAll()["autopilot"]; ok {
		b, _ := json.Marshal(raw)
		json.Unmarshal(b, &s)
	}
	return s
}

// Texts は判断条件 (~/.config/tmuxui/autopilot/ のテキスト)。
type Texts struct {
	Approve string `json:"approve"` // approve.md 承認する条件
	Deny    string `json:"deny"`    // deny.md 却下する条件
}

// defaultApprove は承認条件の初期値。3 段に分ける: いつでも承認 / そのセッションで頼まれた作業の一部なら承認 /
// 必ず本人に回す。真ん中の段は、判断に渡すセッション内の発言 (Request.Requests) と照らして決まる。
const defaultApprove = `■ いつでも承認
- 読み取り・検索・ビルド・テスト・lint・型チェック・依存インストール・開発サーバー起動
- 作業ディレクトリ (worktree 含む) 内のファイル作成・編集・削除、git add / commit / branch / feature ブランチへの push
- PR 作成・更新、gh の参照系、ローカル docker の操作
- MCP の読み取り系、Web 検索・取得、/tmp 等の一時領域の操作
- フォルダの trust 確認、計画の承認、エージェント自身が提案した次の手順の続行

■ このセッションで頼んだ作業の一部なら承認 (そう言い切れなければ本人に回す)
判断の軸は「頼んだ作業を進めるのに必要で、影響がその作業の範囲に収まるか」。操作の種類では決めない。
- その作業のために作ったものの片付け・作り直し (テスト用のユーザーやデータ、開発環境に作ったクラウドリソース、ブランチ、起動したプロセス)
- 開発環境 (dev・手元) の DB やクラウドリソースのうち、その作業に関わる部分の作成・変更・削除
- 作業ディレクトリの外にある、その作業で作ったファイルや頼まれて触るファイルの変更・削除
- その作業で作ったものではない対象を消す・巻き戻す操作は、その操作を名指しで頼んだ発言があるときだけ
  (他の作業や他人のデータ・ブランチ、開発環境の DB やユーザーの全消し・作り直し、git reset --hard、force push、main への直接 push)

■ 必ず本人に回す (頼んだ発言があっても)
- 人に届くもの (メッセージの送信、他者に見える投稿)
- 本番環境・共有インフラの変更、課金が発生する操作
- 秘密情報を外に出す操作
- 仕様や方針そのものを問う質問`

type Event struct {
	Time   string   `json:"time"`
	Pane   string   `json:"pane"`
	Agent  string   `json:"agent"`
	Title  string   `json:"title"`
	Action string   `json:"action"` // approved | denied | escalated | skipped | error
	Keys   []string `json:"keys"`
	Reason string   `json:"reason"`
	// 以下は、本人待ちになった理由を後から数えるための記録
	Basis     string `json:"basis,omitempty"`
	Delegated bool   `json:"delegated,omitempty"`
	Tool      bool   `json:"tool"` // 確認中の tool 呼び出しの全文を取れたか
}

type Status struct {
	Available bool     `json:"available"` // herdr 連携が有効か
	Judge     bool     `json:"judge"`     // Claude の接続情報があるか
	Running   bool     `json:"running"`   // 有効かつ判断できる状態か
	Settings  Settings `json:"settings"`
	Texts     Texts    `json:"texts"`
	Events    []Event  `json:"events"`
	LastError string   `json:"lastError"`
	// 時刻は画面側でその端末の時間帯に直して出す (サーバーはコンテナ内で UTC のことがある)
	LastErrorAt string `json:"lastErrorAt"`
}

type key struct {
	pane string
	seq  uint64
}

type Manager struct {
	agents   Agents // nil なら herdr 連携なし
	judge    Judge
	notifier Notifier
	prefs    *prefs.Preferences
	dir      string // ~/.config/tmuxui/autopilot
	home     string // Claude Code の transcript を探す $HOME
	now      func() time.Time
	sleep    func(time.Duration)
	// 判断 1 回の締切 (テストで短くする)
	judgeTimeout time.Duration

	// 以下は Run のループ (1 goroutine) だけが触る
	handled  map[string]uint64 // pane -> 捌き終えた state_change_seq
	seen     map[key]time.Time // 初めて blocked を見た時刻
	fails    map[key]int
	notified map[key]bool // 停止中の確認待ち通知を送ったか

	errMu     sync.Mutex
	lastErr   string
	lastErrAt string
}

func New(agents Agents, judge Judge, notifier Notifier, p *prefs.Preferences) *Manager {
	home, _ := os.UserHomeDir()
	return &Manager{
		agents: agents, judge: judge, notifier: notifier, prefs: p,
		dir: filepath.Join(home, ".config", "tmuxui", "autopilot"), home: home,
		now: time.Now, sleep: time.Sleep, judgeTimeout: judgeTimeout,
		handled: map[string]uint64{}, seen: map[key]time.Time{}, fails: map[key]int{}, notified: map[key]bool{},
	}
}

func (m *Manager) path(name string) string { return filepath.Join(m.dir, name) }

func (m *Manager) Run(ctx context.Context) {
	if m.agents == nil {
		return
	}
	m.migrateFromWorkspace()
	t := time.NewTicker(tickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.tick(ctx)
		}
	}
}

// migrateFromWorkspace は旧版 (herdr workspace でスクリプトを動かす方式) の後始末。
// 旧スクリプトが動いたままだと同じ確認を二重に捌くため workspace を閉じ、動いていたなら有効のまま引き継ぐ。
// 旧版は「判断後の動き」で承認・却下も知らせる使い方だったので、承認・却下の通知も ON で引き継ぐ。
func (m *Manager) migrateFromWorkspace() {
	b, err := os.ReadFile(m.path("state.json"))
	if err != nil {
		return
	}
	var old struct {
		WorkspaceID string `json:"workspace_id"`
	}
	json.Unmarshal(b, &old)
	if old.WorkspaceID != "" {
		if err := m.agents.CloseWorkspace(old.WorkspaceID); err == nil {
			s := loadSettings(m.prefs)
			s.Enabled = true
			s.NotifyDecisions = true
			m.SaveSettings(s)
			log.Printf("autopilot: 旧版の workspace %s を閉じ、tmuxui 内での実行に切り替えました", old.WorkspaceID)
		}
	}
	for _, f := range []string{"state.json", "heartbeat", "lock", "autopilot.py", "after.md", "tools.txt", "__pycache__"} {
		os.RemoveAll(m.path(f))
	}
}

func (m *Manager) SaveSettings(s Settings) {
	m.prefs.Merge(map[string]any{"autopilot": map[string]any{
		"enabled": s.Enabled, "notifyDecisions": s.NotifyDecisions, "notifyBlocked": s.NotifyBlocked,
	}})
}

func (m *Manager) tick(ctx context.Context) {
	agents, err := m.agents.ListAgents()
	if err != nil {
		m.setErr(err)
		return
	}
	live := map[key]bool{}
	for _, a := range agents {
		if a.Status == "blocked" {
			live[key{a.PaneID, a.StateChangeSeq}] = true
		}
	}
	for k := range m.seen {
		if !live[k] {
			delete(m.seen, k)
			delete(m.fails, k)
			delete(m.notified, k)
		}
	}

	s := loadSettings(m.prefs)
	running := s.Enabled && m.judge.Configured()
	for _, a := range agents {
		if a.Status != "blocked" {
			continue
		}
		k := key{a.PaneID, a.StateChangeSeq}
		first, ok := m.seen[k]
		if !ok {
			first = m.now()
			m.seen[k] = first
		}
		if !running {
			if s.NotifyBlocked && !m.notified[k] {
				m.notified[k] = true
				m.notify(ctx, a, "確認待ち", "", "blocked")
			}
			continue
		}
		if m.handled[a.PaneID] == a.StateChangeSeq || (a.Focused && m.now().Sub(first) < focusGrace) {
			continue
		}
		if err := m.handle(ctx, a, s); err != nil {
			if err != errToolNotYet {
				m.onFail(ctx, a, err)
			}
			continue
		}
		m.handled[a.PaneID] = a.StateChangeSeq // 成功した確認だけ済みにする (失敗なら次周で再試行)
	}
}

// truncated は「この先に隠れた行がある」という表示 (… +12 lines / 12 more lines)。
// 単なる … や ... は作業ログや長いパスの表示にも出るので、手がかりにしない (agy や Codex の確認が全部本人待ちになる)。
var truncated = regexp.MustCompile(`(?i)\+\s?\d+ (more )?lines|\d+ more lines`)

// errToolNotYet は、確認中の tool 呼び出しがまだ transcript に無いので次の周回で読み直す、という合図 (失敗には数えない)。
var errToolNotYet = errors.New("確認中の tool 呼び出しがまだ記録されていません")

func (m *Manager) handle(ctx context.Context, a herdr.Agent, s Settings) error {
	screen, err := m.agents.ReadAgentScreen(a.PaneID)
	if err != nil {
		return err
	}
	tool, full := m.pendingTool(a, screen)
	// 画面で省略されているのに全文がまだ transcript に無いときは、書かれるのを少し待つ (数秒遅れて書かれることがある)。
	// ponytail: 1 つの応答に tool 呼び出しが複数あると、最初の確認に答えるまで書かれないことがあり、待っても取れない。
	// 確実に取るには Claude Code の hook で tool の入力を受け取る
	if !full && truncated.MatchString(screen) && m.transcriptPath(a) != "" &&
		m.now().Sub(m.seen[key{a.PaneID, a.StateChangeSeq}]) < toolWait {
		return errToolNotYet
	}
	t := m.Texts()
	start := m.now()
	jctx, cancel := context.WithTimeout(ctx, m.judgeTimeout)
	req := Request{Agent: a, Screen: screen, PendingTool: tool,
		Requests: m.sessionRequests(a), Delegated: a.Name != "", Approve: t.Approve, Deny: t.Deny}
	d, err := m.judge.Judge(jctx, req)
	cancel()
	// 「止まっていた」の原因を後から切り分けられるよう、判断にかかった時間と、確認に気づいてからの時間を残す
	log.Printf("autopilot: %s 判断 %s (検知から %s)", a.PaneID, m.now().Sub(start).Round(time.Second),
		m.now().Sub(m.seen[key{a.PaneID, a.StateChangeSeq}]).Round(time.Second))
	if err != nil {
		if jctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("判断が %d 秒以内に返りませんでした (API の応答待ち)", int(m.judgeTimeout.Seconds()))
		}
		return err
	}
	d = requireRequest(req, d)
	// 確認対象に隠れた行があり、全文も取れないなら、承認・却下せず本人へ
	if d.Decision != "escalate" && !full && truncated.MatchString(screen) {
		d = Decision{Decision: "escalate", Reason: "確認内容が画面外で省略されていて全文を確認できませんでした。" + d.Reason}
	}
	if (d.Decision == "approve" || d.Decision == "deny") && len(d.Keys) > 0 {
		if !m.stillBlocked(a) { // 判断中に本人が答えていたら何もしない
			m.record(a, Event{Action: "skipped", Reason: "判断中に状態が変わった"})
			return nil
		}
		if err := m.agents.SendAgentKeys(a.PaneID, d.Keys); err != nil {
			return err
		}
		m.sleep(settleWait)
		if !m.stillBlocked(a) {
			action, label := "approved", "承認"
			if d.Decision == "deny" {
				action, label = "denied", "却下"
			}
			reason := d.Reason
			if d.RequestQuote != "" {
				reason += fmt.Sprintf(" (根拠にした発言:「%s」)", truncate(d.RequestQuote, 80))
			}
			m.record(a, Event{Action: action, Keys: d.Keys, Reason: reason, Basis: d.Basis, Delegated: req.Delegated, Tool: full})
			if s.NotifyDecisions {
				m.notify(ctx, a, label, reason, action)
			}
			return nil
		}
		d.Summary = fmt.Sprintf("キー %v を送ったが確認が消えませんでした。%s", d.Keys, d.Reason)
	}
	reason := d.Summary
	if reason == "" {
		reason = d.Reason
	}
	m.record(a, Event{Action: "escalated", Reason: reason, Basis: d.Basis, Delegated: req.Delegated, Tool: full})
	m.notify(ctx, a, "判断待ち", reason, "escalated")
	return nil
}

// discards は、未コミットの変更や履歴を捨てる git の操作 (checkout -- / restore / reset / clean / stash drop)。
var discards = regexp.MustCompile(`git\s+(-C\s+\S+\s+)?(checkout\s+(\S+\s+)?--(\s|$)|restore\b|reset\b|clean\b|stash\s+(drop|clear))`)

// requireRequest は、判断の食い違いを承認にしないための最後の確認。
// 「頼まれた作業の一部だから承認」という判断には、発言の裏付けを求める。
// 画面とエージェント自身の説明だけで承認に倒れるのを防ぐ: 根拠の書き写しが、判断に渡した発言の中に
// 実在しなければ本人へ回す。発言が取れないセッションも同じ。
// 他のエージェントが起こしたセッションの発言は、親エージェントが書いた依頼文。任された作業の範囲の根拠にはするが、
// 名指しの依頼が要る操作 (named) の根拠にはしない。親エージェントは持ち主の代わりに許可を出せない。
func requireRequest(req Request, d Decision) Decision {
	// 本人に回す扱い (owner) と見たのに承認、という食い違った判断は通さない
	if d.Decision == "approve" && d.Basis == "owner" {
		return Decision{Decision: "escalate", Basis: d.Basis, Reason: "本人に回す扱いの操作と判断されたため、承認しません。" + d.Reason}
	}
	// 他のエージェントが起こしたセッションでは、変更を捨てる操作を通さない。同じ作業ツリーで別の担当が動いていることがあり、
	// 捨てる対象が自分の変更だけかを、判断からは確かめられない
	if d.Decision == "approve" && req.Delegated &&
		discards.MatchString(req.PendingTool+"\n"+strings.Join(commandBlock(req.Screen), "\n")) {
		return Decision{Decision: "escalate", Basis: d.Basis, Reason: "他のエージェントが依頼したセッションで、未コミットの変更や履歴を捨てる操作を含むため、承認しません。" + d.Reason}
	}
	if d.Decision != "approve" || (d.Basis != "requested" && d.Basis != "named") {
		return d
	}
	why := ""
	quote := strings.Join(strings.Fields(d.RequestQuote), "")
	switch {
	case req.Delegated && d.Basis == "named":
		why = "他のエージェントが依頼したセッションなので、持ち主が名指しで頼んだ操作かを確認できません。"
	case req.Requests == "":
		why = "このセッションでの依頼の発言を読めないので、依頼の範囲内かを判断できません。"
	case len([]rune(quote)) < minQuoteLen || !strings.Contains(strings.Join(strings.Fields(req.Requests), ""), quote):
		why = "依頼の範囲内と判断した根拠の発言を確認できませんでした。"
	default:
		return d
	}
	return Decision{Decision: "escalate", Basis: d.Basis, Reason: why + d.Reason}
}

func (m *Manager) onFail(ctx context.Context, a herdr.Agent, err error) {
	log.Printf("autopilot: %s: %v", a.PaneID, err)
	m.setErr(err)
	k := key{a.PaneID, a.StateChangeSeq}
	m.fails[k]++
	// 黙って失敗し続けないよう、同じ確認で続けて失敗したら 1 回だけ記録して知らせる
	if m.fails[k] == failNotifyAt {
		m.record(a, Event{Action: "error", Reason: err.Error()})
		m.notify(ctx, a, "捌けず止まっています", err.Error(), "error")
	}
}

func (m *Manager) stillBlocked(a herdr.Agent) bool {
	cur, err := m.agents.GetAgent(a.PaneID)
	return err == nil && cur.Status == "blocked" && cur.StateChangeSeq == a.StateChangeSeq
}

// notify は Web Push で知らせる。タップするとその pane を開く。
func (m *Manager) notify(ctx context.Context, a herdr.Agent, label, body, kind string) {
	if m.notifier == nil {
		return
	}
	if body == "" {
		body = a.Cwd
	}
	msg := push.Message{
		Title: fmt.Sprintf("%s: %s", label, title(a)),
		Body:  truncate(body, 300),
		URL:   "/?pane=" + url.QueryEscape("herdr:"+a.PaneID),
		Tag:   fmt.Sprintf("%s#%d", a.PaneID, a.StateChangeSeq),
	}
	if _, err := m.notifier.Send(ctx, msg); err != nil {
		log.Printf("autopilot: push (%s): %v", kind, err)
		m.setErr(fmt.Errorf("通知に失敗: %w", err))
	}
}

func (m *Manager) record(a herdr.Agent, e Event) {
	if e.Keys == nil {
		e.Keys = []string{}
	}
	e.Time, e.Pane, e.Agent, e.Title = m.now().Format(time.RFC3339), a.PaneID, a.Agent, title(a)
	log.Printf("autopilot: %s %s %s %v %s", e.Pane, e.Agent, e.Action, e.Keys, e.Reason)
	b, _ := json.Marshal(e)
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(m.path("log.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}

func (m *Manager) Texts() Texts {
	t := Texts{Approve: defaultApprove}
	if b, err := os.ReadFile(m.path("approve.md")); err == nil {
		t.Approve = string(b)
	}
	if b, err := os.ReadFile(m.path("deny.md")); err == nil {
		t.Deny = string(b)
	}
	return t
}

func (m *Manager) SetTexts(t Texts) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(m.path("approve.md"), []byte(t.Approve), 0o600); err != nil {
		return err
	}
	return os.WriteFile(m.path("deny.md"), []byte(t.Deny), 0o600)
}

// Events は判断ログ (log.jsonl) の新しい順に最大 maxEvents 件。
func (m *Manager) Events() []Event {
	f, err := os.Open(m.path("log.jsonl"))
	if err != nil {
		return []Event{}
	}
	defer f.Close()
	// ponytail: ログを毎回頭から読む。数 MB を超えて重くなったら末尾だけ読むかローテートする
	var all []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
		}
	}
	out := []Event{}
	for i := len(all) - 1; i >= 0 && len(out) < maxEvents; i-- {
		out = append(out, all[i])
	}
	return out
}

func (m *Manager) Status() Status {
	s := loadSettings(m.prefs)
	judge := m.judge.Configured()
	m.errMu.Lock()
	lastErr, lastErrAt := m.lastErr, m.lastErrAt
	m.errMu.Unlock()
	return Status{
		Available: m.agents != nil, Judge: judge, Running: m.agents != nil && s.Enabled && judge,
		Settings: s, Texts: m.Texts(), Events: m.Events(), LastError: lastErr, LastErrorAt: lastErrAt,
	}
}

func (m *Manager) setErr(err error) {
	m.errMu.Lock()
	m.lastErr, m.lastErrAt = err.Error(), m.now().Format(time.RFC3339)
	m.errMu.Unlock()
}

func title(a herdr.Agent) string {
	if a.Title != "" {
		return a.Title
	}
	return a.PaneID
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
