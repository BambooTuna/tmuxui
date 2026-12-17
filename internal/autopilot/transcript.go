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

	"github.com/BambooTuna/tmuxui/internal/backend/herdr"
)

const (
	transcriptTail = 512 << 10 // 確認中の tool 呼び出しは transcript の末尾だけ読む
	maxToolJSON    = 8000
	// 判断に渡す発言の量 (文字数)。収まる限り全部渡す。「これは聞かなくていい」のような途中の発言が
	// 後の判断に効くため。超えるときだけ、最初の依頼 (作業の目的) と直近を残して間を捨てる
	maxRequestsLen = 8000
	maxRequestLen  = 1500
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
// 確認中の呼び出しが transcript にまだ書かれていないこともある (並列の呼び出しは、応答全体が
// 終わるまで書かれない)。そのとき直前の、もう済んだ呼び出しを返すと別の操作で判断してしまうので、
// 結果が付いた呼び出しは返さない。Claude 以外や transcript が見つからないときも空を返す。
func (m *Manager) pendingTool(a herdr.Agent) string {
	path := m.transcriptPath(a)
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > transcriptTail {
		f.Seek(-transcriptTail, io.SeekEnd)
	}
	data, _ := io.ReadAll(f)

	type use struct {
		ID    string          `json:"-"`
		Tool  string          `json:"tool"`
		Input json.RawMessage `json:"input"`
	}
	var uses []use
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
			case entry.Type == "assistant" && b.Type == "tool_use":
				uses = append(uses, use{b.ID, b.Name, b.Input})
			case entry.Type == "user" && b.Type == "tool_result":
				done[b.ToolUseID] = true
			}
		}
	}
	var pending []use
	for _, u := range uses {
		if !done[u.ID] {
			pending = append(pending, u)
		}
	}
	if len(pending) == 0 {
		return ""
	}
	b, _ := json.Marshal(pending)
	if r := []rune(string(b)); len(r) > maxToolJSON {
		return string(r[:maxToolJSON])
	}
	return string(b)
}
