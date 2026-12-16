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

// pendingTool は Claude Code の transcript から、確認待ちになっている tool 呼び出しの全文を取る。
// 確認画面は長いコマンドを「… N more lines」と省略するため、画面だけでは中身を判断しきれない。
// Claude 以外や transcript が見つからないときは空を返す。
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
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var entry struct {
			Message struct {
				Role    string            `json:"role"`
				Content []json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(lines[i]), &entry) != nil || entry.Message.Role != "assistant" {
			continue
		}
		var uses []map[string]any
		for _, c := range entry.Message.Content {
			var block struct {
				Type  string          `json:"type"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			}
			if json.Unmarshal(c, &block) == nil && block.Type == "tool_use" {
				uses = append(uses, map[string]any{"tool": block.Name, "input": block.Input})
			}
		}
		if len(uses) == 0 {
			continue
		}
		b, _ := json.Marshal(uses)
		s := []rune(string(b))
		if len(s) > maxToolJSON {
			s = s[:maxToolJSON]
		}
		return string(s)
	}
	return ""
}
