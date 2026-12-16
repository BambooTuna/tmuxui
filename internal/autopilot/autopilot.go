// Package autopilot は、herdr 上で確認待ちになったエージェントを代わりに捌くスクリプト (autopilot.py)
// の起動・停止と、その判断条件テキストの読み書きを受け持つ。
//
// 判断と通知はスクリプト側 (ホスト上の claude CLI) が行う。tmuxui はコンテナ内で動くことがあり
// claude CLI や MCP の設定に触れないため、herdr に専用 workspace を作ってホスト側で実行させる。
// ドメイン知識 (どの通知手段を使うか等) は持たず、使う人がテキストで書く。
package autopilot

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed autopilot.py
var script []byte

const (
	workspaceLabel = "【削除不可】autopilot"
	// スクリプトは毎周 (5 秒) heartbeat を書く。これより古ければ止まっているとみなす
	heartbeatTTL = 30 * time.Second
	maxEvents    = 50
	// 起動後に heartbeat を待つ回数 (0.5 秒刻み)
	startWaitSteps = 20
)

// Host は autopilot を動かす herdr の操作 (herdr.HerdrBackend が実装する)。
type Host interface {
	CreateWorkspace(label, cwd string) (workspaceID, paneID string, err error)
	RunInPane(paneID, command string) error
	PaneExists(paneID string) bool
	CloseWorkspace(workspaceID string) error
}

// Texts は判断条件。ファイル名はスクリプトと共有している。
type Texts struct {
	Approve string `json:"approve"` // approve.md 承認する条件
	Deny    string `json:"deny"`    // deny.md 却下する条件
	After   string `json:"after"`   // after.md 判断後の動き (空なら何もしない)
	Tools   string `json:"tools"`   // tools.txt 判断後の動きで使ってよいツール
}

var textFiles = []struct {
	name string
	get  func(*Texts) *string
}{
	{"approve.md", func(t *Texts) *string { return &t.Approve }},
	{"deny.md", func(t *Texts) *string { return &t.Deny }},
	{"after.md", func(t *Texts) *string { return &t.After }},
	{"tools.txt", func(t *Texts) *string { return &t.Tools }},
}

// defaultApprove は承認条件の初期値。外部送信や本番操作はここに含めず、どちらにも当たらない確認として本人に回す。
const defaultApprove = `- 読み取り・検索・ビルド・テスト・lint・型チェック・依存インストール・開発サーバー起動
- 作業ディレクトリ (worktree 含む) 内のファイル作成・編集・削除、git add / commit / branch / feature ブランチへの push
- PR 作成・更新、gh の参照系、ローカル docker の操作
- MCP の読み取り系、Web 検索・取得、/tmp 等の一時領域の操作
- フォルダの trust 確認、計画の承認、エージェント自身が提案した次の手順の続行
ただし次は承認しない: 外部へのメッセージ送信、本番環境・共有インフラの変更、取り返しのつかない操作
(force push、main への直接 push、作業外の削除など)、秘密情報の送出、仕様そのものを問う質問`

type Event struct {
	Time   string   `json:"time"`
	Pane   string   `json:"pane"`
	Agent  string   `json:"agent"`
	Title  string   `json:"title"`
	Action string   `json:"action"` // approved | denied | escalated | skipped | error
	Keys   []string `json:"keys"`
	Reason string   `json:"reason"`
}

type Status struct {
	Available bool    `json:"available"` // herdr 連携が有効か
	Running   bool    `json:"running"`
	Texts     Texts   `json:"texts"`
	Events    []Event `json:"events"`
}

type state struct {
	WorkspaceID string `json:"workspace_id"`
	PaneID      string `json:"pane_id"`
}

type Manager struct {
	host  Host // nil なら herdr 連携なし
	dir   string
	home  string
	now   func() time.Time
	sleep func(time.Duration)
}

func New(host Host) *Manager {
	home, _ := os.UserHomeDir()
	return &Manager{host: host, home: home, dir: filepath.Join(home, ".config", "tmuxui", "autopilot"),
		now: time.Now, sleep: time.Sleep}
}

func (m *Manager) path(name string) string { return filepath.Join(m.dir, name) }

func (m *Manager) loadState() state {
	var s state
	b, _ := os.ReadFile(m.path("state.json"))
	json.Unmarshal(b, &s)
	return s
}

func (m *Manager) saveState(s state) error {
	b, _ := json.Marshal(s)
	return os.WriteFile(m.path("state.json"), b, 0o600)
}

// Running はスクリプトの heartbeat が新しいかで判断する (pane が残っていてもスクリプトが落ちていれば false)。
func (m *Manager) Running() bool {
	b, err := os.ReadFile(m.path("heartbeat"))
	if err != nil {
		return false
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return err == nil && m.now().Sub(time.Unix(sec, 0)) < heartbeatTTL
}

func (m *Manager) Start() error {
	if m.host == nil {
		return fmt.Errorf("herdr 連携が無効なため autopilot を起動できません")
	}
	if m.Running() {
		return nil
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	// pane は残っているがスクリプトが落ちている場合は作り直す
	if s := m.loadState(); s.WorkspaceID != "" {
		m.host.CloseWorkspace(s.WorkspaceID)
	}
	// スクリプトは tmuxui のバージョンに合わせて毎回書き直す
	scriptPath := m.path("autopilot.py")
	if err := os.WriteFile(scriptPath, script, 0o700); err != nil {
		return err
	}
	ws, pane, err := m.host.CreateWorkspace(workspaceLabel, m.home)
	if err != nil {
		return err
	}
	if err := m.saveState(state{WorkspaceID: ws, PaneID: pane}); err != nil {
		return err
	}
	// workspace を作った直後はシェルが初期化中で入力を取りこぼすことがあるため、少し待ってから流す
	m.sleep(time.Second)
	if err := m.host.RunInPane(pane, "python3 -I "+shellQuote(scriptPath)); err != nil {
		return err
	}
	// heartbeat が書かれるまで待って、起動できたかを呼び出し元に返す
	for i := 0; i < startWaitSteps; i++ {
		if m.Running() {
			return nil
		}
		m.sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("起動しましたが応答がありません。herdr の %q workspace の表示を確認してください", workspaceLabel)
}

func (m *Manager) Stop() error {
	if m.host == nil {
		return nil
	}
	s := m.loadState()
	os.Remove(m.path("heartbeat"))
	if s.WorkspaceID == "" {
		return nil
	}
	m.saveState(state{})
	return m.host.CloseWorkspace(s.WorkspaceID)
}

func (m *Manager) Texts() Texts {
	t := Texts{}
	for _, f := range textFiles {
		b, err := os.ReadFile(m.path(f.name))
		if err == nil {
			*f.get(&t) = string(b)
		} else if f.name == "approve.md" {
			*f.get(&t) = defaultApprove
		}
	}
	return t
}

func (m *Manager) SetTexts(t Texts) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	for _, f := range textFiles {
		if err := os.WriteFile(m.path(f.name), []byte(*f.get(&t)), 0o600); err != nil {
			return err
		}
	}
	return nil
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
	return Status{Available: m.host != nil, Running: m.Running(), Texts: m.Texts(), Events: m.Events()}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
