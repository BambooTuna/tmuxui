package autopilot

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakeHost struct {
	created  int
	closed   []string
	commands []string
	onRun    func()
}

func (h *fakeHost) CreateWorkspace(label, cwd string) (string, string, error) {
	h.created++
	return "w" + strconv.Itoa(h.created), "p" + strconv.Itoa(h.created), nil
}
func (h *fakeHost) RunInPane(pane, cmd string) error {
	h.commands = append(h.commands, cmd)
	if h.onRun != nil {
		h.onRun()
	}
	return nil
}
func (h *fakeHost) PaneExists(string) bool        { return true }
func (h *fakeHost) CloseWorkspace(ws string) error { h.closed = append(h.closed, ws); return nil }

func newTestManager(t *testing.T, host Host) *Manager {
	dir := t.TempDir()
	return &Manager{host: host, dir: filepath.Join(dir, "autopilot"), home: dir,
		now: time.Now, sleep: func(time.Duration) {}}
}

func writeHeartbeat(t *testing.T, m *Manager, at time.Time) {
	t.Helper()
	os.MkdirAll(m.dir, 0o700)
	if err := os.WriteFile(m.path("heartbeat"), []byte(strconv.FormatInt(at.Unix(), 10)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStartRunsScriptAndWaitsForHeartbeat(t *testing.T) {
	host := &fakeHost{}
	m := newTestManager(t, host)
	host.onRun = func() { writeHeartbeat(t, m, time.Now()) }

	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if host.created != 1 || len(host.commands) != 1 || !strings.Contains(host.commands[0], "autopilot.py") {
		t.Fatalf("unexpected host calls: %+v", host)
	}
	if b, _ := os.ReadFile(m.path("autopilot.py")); string(b) != string(script) {
		t.Fatal("script was not written")
	}
	// 動作中なら二重に起動しない
	if err := m.Start(); err != nil || host.created != 1 {
		t.Fatalf("second Start should be no-op: err=%v created=%d", err, host.created)
	}
}

func TestStartReportsMissingHeartbeat(t *testing.T) {
	m := newTestManager(t, &fakeHost{})
	if err := m.Start(); err == nil {
		t.Fatal("expected error when the script never writes a heartbeat")
	}
}

func TestStartReplacesStaleWorkspaceAndStopCloses(t *testing.T) {
	host := &fakeHost{}
	m := newTestManager(t, host)
	os.MkdirAll(m.dir, 0o700)
	m.saveState(state{WorkspaceID: "old", PaneID: "pold"})
	writeHeartbeat(t, m, time.Now().Add(-time.Hour)) // 落ちたスクリプトの古い heartbeat
	host.onRun = func() { writeHeartbeat(t, m, time.Now()) }

	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(host.closed) != 1 || host.closed[0] != "old" {
		t.Fatalf("stale workspace not closed: %v", host.closed)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if host.closed[len(host.closed)-1] != "w1" || m.Running() {
		t.Fatalf("Stop did not close the workspace: %v running=%v", host.closed, m.Running())
	}
}

func TestStartWithoutHerdr(t *testing.T) {
	m := newTestManager(t, nil)
	if err := m.Start(); err == nil {
		t.Fatal("expected error without herdr")
	}
	if m.Status().Available {
		t.Fatal("should not be available without herdr")
	}
}

func TestTextsDefaultAndRoundTrip(t *testing.T) {
	m := newTestManager(t, nil)
	if got := m.Texts(); got.Approve != defaultApprove || got.After != "" {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	want := Texts{Approve: "a", Deny: "d", After: "x", Tools: "mcp__s__t"}
	if err := m.SetTexts(want); err != nil {
		t.Fatal(err)
	}
	if got := m.Texts(); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestEventsNewestFirstAndSkipsBrokenLines(t *testing.T) {
	m := newTestManager(t, nil)
	os.MkdirAll(m.dir, 0o700)
	log := `{"action":"approved","title":"one"}
broken
{"action":"escalated","title":"two"}
`
	os.WriteFile(m.path("log.jsonl"), []byte(log), 0o600)
	ev := m.Events()
	if len(ev) != 2 || ev[0].Title != "two" || ev[1].Title != "one" {
		t.Fatalf("unexpected events: %+v", ev)
	}
}
