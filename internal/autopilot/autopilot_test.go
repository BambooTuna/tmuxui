package autopilot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BambooTuna/tmuxui/internal/backend/herdr"
	"github.com/BambooTuna/tmuxui/internal/prefs"
	"github.com/BambooTuna/tmuxui/internal/push"
)

type fakeAgents struct {
	agents   []herdr.Agent
	screen   string
	sent     [][]string
	closed   []string
	clearsOn bool // キーを受け取ったら確認が消える
}

func (f *fakeAgents) ListAgents() ([]herdr.Agent, error) { return f.agents, nil }
func (f *fakeAgents) GetAgent(t string) (herdr.Agent, error) {
	for _, a := range f.agents {
		if a.PaneID == t {
			return a, nil
		}
	}
	return herdr.Agent{}, os.ErrNotExist
}
func (f *fakeAgents) ReadAgentScreen(string) (string, error) { return f.screen, nil }
func (f *fakeAgents) SendAgentKeys(t string, keys []string) error {
	f.sent = append(f.sent, keys)
	if f.clearsOn {
		for i := range f.agents {
			if f.agents[i].PaneID == t {
				f.agents[i].Status = "working"
			}
		}
	}
	return nil
}
func (f *fakeAgents) CloseWorkspace(ws string) error { f.closed = append(f.closed, ws); return nil }

type fakeJudge struct {
	d     Decision
	calls int
	got   Request
}

func (j *fakeJudge) Configured() bool { return true }
func (j *fakeJudge) Judge(_ context.Context, r Request) (Decision, error) {
	j.calls++
	j.got = r
	return j.d, nil
}

type fakeNotifier struct{ msgs []push.Message }

func (n *fakeNotifier) Send(_ context.Context, m push.Message) (int, error) {
	n.msgs = append(n.msgs, m)
	return 1, nil
}

func newTestManager(t *testing.T, agents *fakeAgents, judge *fakeJudge, s Settings) (*Manager, *fakeNotifier) {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // prefs.New は $HOME/.config/tmuxui に保存する
	p := prefs.New()
	n := &fakeNotifier{}
	m := New(agents, judge, n, p)
	m.sleep = func(time.Duration) {}
	m.SaveSettings(s)
	return m, n
}

func blocked(pane string, seq uint64) herdr.Agent {
	return herdr.Agent{PaneID: pane, Agent: "claude", Status: "blocked", StateChangeSeq: seq, Title: "task"}
}

func TestApproveSendsKeysOnceAndRecords(t *testing.T) {
	ag := &fakeAgents{agents: []herdr.Agent{blocked("w1:p1", 5)}, screen: "Do you want to proceed?\n❯ 1. Yes\n  2. No", clearsOn: true}
	j := &fakeJudge{d: Decision{Decision: "approve", Keys: []string{"1"}, Reason: "テスト実行"}}
	m, n := newTestManager(t, ag, j, Settings{Enabled: true, NotifyDecisions: true})

	m.tick(context.Background())
	m.tick(context.Background())
	if len(ag.sent) != 1 || ag.sent[0][0] != "1" || j.calls != 1 {
		t.Fatalf("sent=%v calls=%d", ag.sent, j.calls)
	}
	if ev := m.Events(); len(ev) != 1 || ev[0].Action != "approved" {
		t.Fatalf("events=%+v", ev)
	}
	if len(n.msgs) != 1 || !strings.Contains(n.msgs[0].URL, "pane=herdr%3Aw1%3Ap1") {
		t.Fatalf("notifications=%+v", n.msgs)
	}
}

func TestEscalateLeavesPromptAndNotifies(t *testing.T) {
	ag := &fakeAgents{agents: []herdr.Agent{blocked("w1:p1", 5)}, screen: "Send Slack message?"}
	j := &fakeJudge{d: Decision{Decision: "escalate", Reason: "外部送信", Summary: "Slack 送信の確認"}}
	m, n := newTestManager(t, ag, j, Settings{Enabled: true})

	m.tick(context.Background())
	m.tick(context.Background())
	if len(ag.sent) != 0 || j.calls != 1 {
		t.Fatalf("escalate must not send keys or re-judge: sent=%v calls=%d", ag.sent, j.calls)
	}
	if len(n.msgs) != 1 || !strings.HasPrefix(n.msgs[0].Title, "判断待ち") || n.msgs[0].Body != "Slack 送信の確認" {
		t.Fatalf("notifications=%+v", n.msgs)
	}
}

func TestTruncatedScreenWithoutToolEscalates(t *testing.T) {
	ag := &fakeAgents{agents: []herdr.Agent{blocked("w1:p1", 5)}, screen: "rm -rf build\n… 12 more lines\n❯ 1. Yes", clearsOn: true}
	j := &fakeJudge{d: Decision{Decision: "approve", Keys: []string{"1"}}}
	m, _ := newTestManager(t, ag, j, Settings{Enabled: true})

	m.tick(context.Background())
	if len(ag.sent) != 0 {
		t.Fatalf("should not approve a truncated prompt: %v", ag.sent)
	}
	if ev := m.Events(); len(ev) != 1 || ev[0].Action != "escalated" {
		t.Fatalf("events=%+v", ev)
	}
}

// 作業ログや縮めたパスの … は「隠れた行がある」表示ではないので、承認を止めない
func TestEllipsisInLogDoesNotBlockApproval(t *testing.T) {
	screen := "● Ran 7 commands (gh pr edit 1993 --body-file /home/dev/sc...) (ctrl+o to expand)\n… 16 more actions …\nRun this command?\n> 1. Yes"
	ag := &fakeAgents{agents: []herdr.Agent{blocked("w1:p1", 5)}, screen: screen, clearsOn: true}
	j := &fakeJudge{d: Decision{Decision: "approve", Keys: []string{"1"}}}
	m, _ := newTestManager(t, ag, j, Settings{Enabled: true})

	m.tick(context.Background())
	if len(ag.sent) != 1 {
		t.Fatalf("ellipsis in the work log must not block approval: sent=%v events=%+v", ag.sent, m.Events())
	}
}

func TestFocusedPaneWaitsForGrace(t *testing.T) {
	a := blocked("w1:p1", 5)
	a.Focused = true
	ag := &fakeAgents{agents: []herdr.Agent{a}, clearsOn: true}
	j := &fakeJudge{d: Decision{Decision: "approve", Keys: []string{"1"}}}
	m, _ := newTestManager(t, ag, j, Settings{Enabled: true})
	now := time.Now()
	m.now = func() time.Time { return now }

	m.tick(context.Background())
	if j.calls != 0 {
		t.Fatal("focused pane should wait")
	}
	now = now.Add(focusGrace + time.Second)
	m.tick(context.Background())
	if j.calls != 1 || len(ag.sent) != 1 {
		t.Fatalf("should handle after grace: calls=%d sent=%v", j.calls, ag.sent)
	}
}

func TestDisabledOnlyNotifiesBlockedOnce(t *testing.T) {
	ag := &fakeAgents{agents: []herdr.Agent{blocked("w1:p1", 5)}}
	j := &fakeJudge{}
	m, n := newTestManager(t, ag, j, Settings{Enabled: false, NotifyBlocked: true})

	m.tick(context.Background())
	m.tick(context.Background())
	if j.calls != 0 || len(n.msgs) != 1 || !strings.HasPrefix(n.msgs[0].Title, "確認待ち") {
		t.Fatalf("calls=%d msgs=%+v", j.calls, n.msgs)
	}
}

func TestPendingToolReadsTranscript(t *testing.T) {
	ag := &fakeAgents{}
	m, _ := newTestManager(t, ag, &fakeJudge{}, Settings{})
	dir := filepath.Join(m.home, ".claude", "projects", "proj")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "sid1.jsonl"), []byte(
		`{"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"rm -rf build"}}]}}`+"\n"+
			`{"message":{"role":"user","content":"x"}}`+"\n"), 0o600)
	a := blocked("w1:p1", 1)
	a.Session = &struct {
		Value string `json:"value"`
	}{Value: "sid1"}
	if got := m.pendingTool(a); !strings.Contains(got, "rm -rf build") {
		t.Fatalf("got %q", got)
	}
}

func TestMigrateClosesOldWorkspaceAndKeepsEnabled(t *testing.T) {
	ag := &fakeAgents{}
	m, _ := newTestManager(t, ag, &fakeJudge{}, Settings{})
	os.MkdirAll(m.dir, 0o700)
	os.WriteFile(m.path("state.json"), []byte(`{"workspace_id":"w9","pane_id":"w9:p1"}`), 0o600)
	os.WriteFile(m.path("autopilot.py"), []byte("x"), 0o600)

	m.migrateFromWorkspace()
	if len(ag.closed) != 1 || ag.closed[0] != "w9" || !loadSettings(m.prefs).Enabled {
		t.Fatalf("closed=%v enabled=%v", ag.closed, loadSettings(m.prefs).Enabled)
	}
	if _, err := os.Stat(m.path("autopilot.py")); !os.IsNotExist(err) {
		t.Fatal("old script should be removed")
	}
}

func TestTextsDefaultAndRoundTrip(t *testing.T) {
	m, _ := newTestManager(t, &fakeAgents{}, &fakeJudge{}, Settings{})
	if got := m.Texts(); got.Approve != defaultApprove || got.Deny != "" {
		t.Fatalf("defaults=%+v", got)
	}
	want := Texts{Approve: "a", Deny: "d"}
	if err := m.SetTexts(want); err != nil {
		t.Fatal(err)
	}
	if got := m.Texts(); got != want {
		t.Fatalf("got %+v", got)
	}
}
