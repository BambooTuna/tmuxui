package autopilot

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BambooTuna/tmuxui/internal/backend/herdr"
)

const (
	transcriptTail = 512 << 10 // 確認中の tool 呼び出しは transcript の末尾だけ読む
	// 確認中の tool 呼び出しを判断に渡す上限 (文字数)。heredoc でスクリプトを書くコマンドは 2 万字を超える。
	// 途中で切ると、全文が取れているのに「全体を確認できない」として本人待ちになる
	maxToolJSON = 40000
	// subagent の transcript のうち、いま動いているものと見なす更新時刻の幅
	subagentFresh = 10 * time.Minute
	// subagent の呼び出しを「画面に出ている確認のもの」と見なすのに要る、一致した行の合計の長さ
	minScreenLine = 12
	// 判断に渡す発言の量 (文字数)。収まる限り全部渡す。「これは聞かなくていい」のような途中の発言が
	// 後の判断に効くため。超えるときだけ、最初の依頼 (作業の目的) と直近を残して間を捨てる
	// 1 件の上限は、他のエージェントが起こしたセッションの依頼文 (作業の範囲そのもの。長いもので 7500 字) が切れない長さにする
	maxRequestsLen = 24000
	maxRequestLen  = 8000
	requestsHead   = 2
)

// transcriptPath は Claude Code のセッションの transcript。Claude 以外や見つからないときは空。
func (m *Manager) transcriptPath(a herdr.Agent) string {
	sid := a.SessionID()
	if a.Agent != "claude" || sid == "" || strings.ContainsAny(sid, `/\*?[`) {
		return ""
	}
	paths, _ := filepath.Glob(filepath.Join(m.home, ".claude", "projects", "*", sid+".jsonl"))
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// sessionRequests は、このセッションで持ち主がエージェントに送った発言を古い順に返す (抜粋)。
// 確認中の操作が「頼まれた作業の一部か」を判断する材料にする。画面と条件だけで判断すると、
// 頼まれた検証の後片付けのような操作も、条件に個別に書かない限り本人待ちになる。
// 人が入力した行 (origin.kind=human) だけを拾う。tool の結果・task の通知・他セッションからの連絡・
// skill の本文は拾わない。ただし herdr 経由で他のエージェントが送った依頼は、人の入力と区別できない。
// ponytail: origin を書かない古い Claude Code、Codex、agy では空を返す。必要になったらそれぞれの記録を読む。
func (m *Manager) sessionRequests(a herdr.Agent) string {
	path := m.transcriptPath(a)
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	var msgs []string
	seen := map[string]bool{}
	// 最初の依頼はファイルの先頭にあるので全体を読む。1 行が数 MB になる (tool の結果など) ため Scanner は使わない
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"kind":"human"`)) { // JSON を解く前に粗く絞る
			var e struct {
				Type        string `json:"type"`
				IsMeta      bool   `json:"isMeta"`
				IsSidechain bool   `json:"isSidechain"`
				Timestamp   string `json:"timestamp"`
				Origin      struct {
					Kind string `json:"kind"`
				} `json:"origin"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			var text string
			if json.Unmarshal(line, &e) == nil && e.Type == "user" && e.Origin.Kind == "human" && !e.IsMeta && !e.IsSidechain &&
				json.Unmarshal(e.Message.Content, &text) == nil && strings.TrimSpace(text) != "" {
				// 同じ発言が控えとして何度も書かれる (copyOf)。時刻と本文で 1 つにまとめる
				if k := e.Timestamp + "\x00" + text; !seen[k] {
					seen[k] = true
					at := strings.Replace(e.Timestamp, "T", " ", 1)
					if len(at) >= 16 {
						at = at[5:16] // 月-日 時:分
					}
					msgs = append(msgs, fmt.Sprintf("[%s] %s", at, clip(strings.TrimSpace(text))))
				}
			}
		}
		if err != nil {
			break
		}
	}
	return strings.Join(fitRequests(msgs), "\n\n")
}

// fitRequests は発言を maxRequestsLen に収める。超えるときは先頭 requestsHead 件と、入るだけの直近を残す
func fitRequests(msgs []string) []string {
	total := 0
	for _, s := range msgs {
		total += len([]rune(s))
	}
	if total <= maxRequestsLen || len(msgs) <= requestsHead {
		return msgs
	}
	used := 0
	for _, s := range msgs[:requestsHead] {
		used += len([]rune(s))
	}
	from := len(msgs)
	for from > requestsHead && used+len([]rune(msgs[from-1])) <= maxRequestsLen {
		from--
		used += len([]rune(msgs[from]))
	}
	out := append([]string{}, msgs[:requestsHead]...)
	out = append(out, fmt.Sprintf("(中略: %d 件)", from-requestsHead))
	return append(out, msgs[from:]...)
}

// clip は長い発言 (貼り付けた資料や、他のエージェントの依頼文) の頭と末尾を残す
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxRequestLen {
		return s
	}
	return string(r[:maxRequestLen*2/3]) + "\n…(中略)…\n" + string(r[len(r)-maxRequestLen/3:])
}

// pendingTool は Claude Code の transcript から、まだ結果が返っていない tool 呼び出しの全文を取る。
// 確認画面は長いコマンドを「… N more lines」と省略するため、画面だけでは中身を判断しきれない。
// 確認中の呼び出しが transcript にまだ書かれていないこともある。そのとき直前の、もう済んだ呼び出しを返すと
// 別の操作で判断してしまうので、結果が付いた呼び出しは返さない。Claude 以外や transcript が見つからないときも空を返す。
// subagent の中の呼び出しは本体の transcript には書かれず、<session>/subagents/agent-*.jsonl にある。
// いま動いている subagent の分は、画面のコマンド欄と合うものだけを合わせて返す。subagent が並んで動いていると、確認と
// 関係ない呼び出しも結果待ちのまま残る。それを返すと、確認中の全文が取れていないのに「取れた」ことになる。
// full は、返した文が呼び出しの全文か (1 つも取れないときと、長さの上限で切ったときは false)。
func (m *Manager) pendingTool(a herdr.Agent, screen string) (text string, full bool) {
	path := m.transcriptPath(a)
	if path == "" {
		return "", false
	}
	pending := pendingUses(path) // 長さの上限で切れるのは後ろなので、本体を先に置く
	block := commandBlock(screen)
	subs, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents", "agent-*.jsonl"))
	for _, p := range subs {
		// 途中で止められた subagent には、結果の無い呼び出しが残り続ける。最近書かれたものだけを見る
		if st, err := os.Stat(p); err == nil && m.now().Sub(st.ModTime()) < subagentFresh {
			for _, u := range pendingUses(p) {
				if explains(u, block) {
					pending = append(pending, u)
				}
			}
		}
	}
	if len(pending) == 0 {
		return "", false
	}
	b, _ := json.Marshal(pending)
	if r := []rune(string(b)); len(r) > maxToolJSON {
		return string(r[:maxToolJSON]) + "\n…(長さの上限で、ここから先は省略)", false
	}
	return string(b), true
}

type toolUse struct {
	ID    string          `json:"-"`
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// commandBlock は、確認画面に出ているコマンドの行 (枠線を外したもの)。Claude Code の確認はコマンドを点線 (╌) で挟んで出す。
// 長いコマンドは下の端だけが見えるので、下の点線から上へたどる。点線が無い画面 (別のエージェントや別の tool) では空。
func commandBlock(screen string) []string {
	lines := strings.Split(screen, "\n")
	end := len(lines) - 1
	for ; end >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[end]), "╌╌╌"); end-- {
	}
	var out []string
	for i := end - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "╌╌╌") {
			break
		}
		if l = strings.TrimSpace(strings.TrimPrefix(l, "│")); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// explains は、画面に出ているコマンドの行がすべて、その呼び出しのコマンドに含まれるかを見る。
// 1 行でも合わなければ別の呼び出しと見なす (全文が取れていないのに「取れた」ことにしないため、厳しい側に倒す)。
// ponytail: Bash のコマンドだけを照らす。subagent の Write / Edit の確認は対象外で、画面だけの判断になる
func explains(u toolUse, block []string) bool {
	var in struct {
		Command string `json:"command"`
	}
	json.Unmarshal(u.Input, &in)
	matched := 0
	for _, line := range block {
		if !strings.Contains(in.Command, line) {
			return false
		}
		matched += len([]rune(line))
	}
	return matched >= minScreenLine
}

// pendingUses は transcript 1 つの末尾から、結果が返っていない tool 呼び出しを取る。
// subagent に仕事を渡す呼び出し (Agent) は除く。subagent が動いている間ずっと結果が無いままで、確認が出ている操作でもない。
// 残すと、確認中の呼び出しがまだ書かれていないのに「取れた」ことになる。
func pendingUses(path string) []toolUse {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > transcriptTail {
		f.Seek(-transcriptTail, io.SeekEnd)
	}
	data, _ := io.ReadAll(f)

	var uses []toolUse
	done := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		var entry struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		var blocks []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
		}
		// content が文字列の行 (ユーザーの発言) は blocks にならず、読み飛ばされる
		if json.Unmarshal([]byte(line), &entry) != nil || json.Unmarshal(entry.Message.Content, &blocks) != nil {
			continue
		}
		// 会話そのものの行だけを見る。API に送った内容の控え (api-request-blob) には過去の呼び出しが
		// 同じ id でもう一度書かれていて、読む範囲の外に結果がある古い呼び出しを拾ってしまう。
		for _, b := range blocks {
			switch {
			case entry.Type == "assistant" && b.Type == "tool_use" && b.Name != "Agent" && b.Name != "Task":
				uses = append(uses, toolUse{b.ID, b.Name, b.Input})
			case entry.Type == "user" && b.Type == "tool_result":
				done[b.ToolUseID] = true
			}
		}
	}
	var pending []toolUse
	for _, u := range uses {
		if !done[u.ID] {
			pending = append(pending, u)
		}
	}
	return pending
}
