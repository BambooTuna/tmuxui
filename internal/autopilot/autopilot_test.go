package autopilot

import (
	"context"
	"fmt"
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

func writeTranscript(t *testing.T, m *Manager, sid string, lines ...string) herdr.Agent {
	t.Helper()
	dir := filepath.Join(m.home, ".claude", "projects", "proj")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	a := blocked("w1:p1", 1)
	a.Session = &struct {
		Value string `json:"value"`
	}{Value: sid}
	return a
}

const (
	useLine    = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"%s","name":"Bash","input":{"command":"%s"}}]}}`
	resultLine = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"%s","content":"ok"}]}}`
	// API に送った内容の控え。過去の呼び出しが同じ形でもう一度書かれる
	blobLine = `{"type":"api-request-blob","message":{"role":"assistant","content":[{"type":"tool_use","id":"%s","name":"Bash","input":{"command":"%s"}}]}}`
)

func TestPendingToolReadsTranscript(t *testing.T) {
	m, _ := newTestManager(t, &fakeAgents{}, &fakeJudge{}, Settings{})
	a := writeTranscript(t, m, "sid1",
		fmt.Sprintf(useLine, "t1", "rm -rf build"),
		`{"type":"user","message":{"role":"user","content":"x"}}`)
	if got := m.pendingTool(a); !strings.Contains(got, "rm -rf build") {
		t.Fatalf("got %q", got)
	}
}

// 並列の呼び出しは 1 つずつ別の行に書かれる。最後の 1 つではなく、結果が無いものを全部返す
func TestPendingToolReturnsAllUnresolvedParallelCalls(t *testing.T) {
	m, _ := newTestManager(t, &fakeAgents{}, &fakeJudge{}, Settings{})
	a := writeTranscript(t, m, "sid2",
		fmt.Sprintf(useLine, "t0", "ls done"),
		fmt.Sprintf(resultLine, "t0"),
		fmt.Sprintf(useLine, "t1", "firebase delete users"),
		fmt.Sprintf(useLine, "t2", "pnpm test"),
		fmt.Sprintf(resultLine, "t2"),
		fmt.Sprintf(useLine, "t3", "git status"))
	got := m.pendingTool(a)
	if !strings.Contains(got, "firebase delete users") || !strings.Contains(got, "git status") {
		t.Fatalf("結果の無い呼び出しが欠けている: %q", got)
	}
	if strings.Contains(got, "ls done") || strings.Contains(got, "pnpm test") {
		t.Fatalf("済んだ呼び出しが混ざっている: %q", got)
	}
}

// 確認中の呼び出しがまだ書かれていないとき、直前の済んだ呼び出しを返さない (別の操作で判断してしまう)
func TestPendingToolIgnoresResolvedCalls(t *testing.T) {
	m, _ := newTestManager(t, &fakeAgents{}, &fakeJudge{}, Settings{})
	a := writeTranscript(t, m, "sid3",
		fmt.Sprintf(useLine, "t1", "gh pr merge 3"),
		fmt.Sprintf(resultLine, "t1"),
		fmt.Sprintf(blobLine, "t0", "old command outside the tail"), // 結果は読む範囲の外
		fmt.Sprintf(blobLine, "t1", "gh pr merge 3"))
	if got := m.pendingTool(a); got != "" {
		t.Fatalf("got %q", got)
	}
}

type slowJudge struct{ fakeJudge }

func (j *slowJudge) Judge(ctx context.Context, _ Request) (Decision, error) {
	j.calls++
	<-ctx.Done() // 応答が返らない API
	return Decision{}, ctx.Err()
}

// 判断が返らないときは締切で打ち切り、キーを送らず、次の周回でやり直す
func TestJudgeTimeoutDoesNotHangOrApprove(t *testing.T) {
	ag := &fakeAgents{agents: []herdr.Agent{blocked("w1:p1", 1)}, screen: "Do you want to proceed?"}
	m, _ := newTestManager(t, ag, &fakeJudge{}, Settings{Enabled: true})
	j := &slowJudge{}
	m.judge = j
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond) // 締切の代わり
	defer cancel()
	done := make(chan struct{})
	go func() { m.tick(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("判断が返らないと tick が止まったままになる")
	}
	if len(ag.sent) != 0 || m.handled["w1:p1"] == 1 {
		t.Fatalf("sent=%v handled=%v", ag.sent, m.handled)
	}
	// 失敗として数え、次の周回でもう一度判断を試みる
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	m.tick(ctx2)
	if j.calls != 2 {
		t.Fatalf("calls=%d", j.calls)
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
