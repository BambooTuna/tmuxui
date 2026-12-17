package autopilot

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/BambooTuna/tmuxui/internal/backend/herdr"
)

const (
	transcriptTail = 512 << 10 // transcript の末尾だけ読む
	maxToolJSON    = 8000
)

// pendingTool は Claude Code の transcript から、まだ結果が返っていない tool 呼び出しの全文を取る。
// 確認画面は長いコマンドを「… N more lines」と省略するため、画面だけでは中身を判断しきれない。
// 確認中の呼び出しが transcript にまだ書かれていないこともある (並列の呼び出しは、応答全体が
// 終わるまで書かれない)。そのとき直前の、もう済んだ呼び出しを返すと別の操作で判断してしまうので、
// 結果が付いた呼び出しは返さない。Claude 以外や transcript が見つからないときも空を返す。
func (m *Manager) pendingTool(a herdr.Agent) string {
	sid := a.SessionID()
	if a.Agent != "claude" || sid == "" || strings.ContainsAny(sid, `/\*?[`) {
		return ""
	}
	paths, _ := filepath.Glob(filepath.Join(m.home, ".claude", "projects", "*", sid+".jsonl"))
	if len(paths) == 0 {
		return ""
	}
	f, err := os.Open(paths[0])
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
