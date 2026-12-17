package herdr

// herdr の agent 系 API (agent.list / agent.get / agent.read / agent.send_keys)。
// pane 系と違い、herdr が認識したコーディングエージェントの状態 (idle / working / blocked など)
// を扱える。autopilot が確認待ち (blocked) の検知と応答に使う。

// Agent は agent.list / agent.get が返すエージェント 1 件。
type Agent struct {
	PaneID         string `json:"pane_id"`
	Agent          string `json:"agent"`
	Status         string `json:"agent_status"`
	Cwd            string `json:"cwd"`
	Focused        bool   `json:"focused"`
	StateChangeSeq uint64 `json:"state_change_seq"`
	Title          string `json:"terminal_title_stripped"`
	// Name は herdr 上で付けた agent 名。他のエージェントが spawn した担当には付き、人が開いた pane には付かない
	Name    string `json:"name"`
	Session *struct {
		Value string `json:"value"`
	} `json:"agent_session"`
}

// SessionID は Claude Code などが報告したセッション ID (無ければ空)。
func (a Agent) SessionID() string {
	if a.Session == nil {
		return ""
	}
	return a.Session.Value
}

func (b *HerdrBackend) ListAgents() ([]Agent, error) {
	var out struct {
		Agents []Agent `json:"agents"`
	}
	if err := b.client.call("agent.list", struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Agents, nil
}

func (b *HerdrBackend) GetAgent(target string) (Agent, error) {
	var out struct {
		Agent Agent `json:"agent"`
	}
	err := b.client.call("agent.get", map[string]any{"target": target}, &out)
	return out.Agent, err
}

// ReadAgentScreen は表示中の画面をテキストで返す。blocked 中は alternate screen の
// 履歴 (recent) が読めないため visible を使う (herdr が agent_not_idle を返す)。
func (b *HerdrBackend) ReadAgentScreen(target string) (string, error) {
	var out struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
	}
	err := b.client.call("agent.read", map[string]any{"target": target, "source": "visible"}, &out)
	return out.Read.Text, err
}

// SendAgentKeys は論理キー名 (enter, esc, down, "1" など) を送る。herdr が全キーを検証してから書き込む。
func (b *HerdrBackend) SendAgentKeys(target string, keys []string) error {
	return b.client.call("agent.send_keys", map[string]any{"target": target, "keys": keys}, nil)
}

// CloseWorkspace は旧版 autopilot (herdr workspace で動くスクリプト) を片付けるときに使う。
func (b *HerdrBackend) CloseWorkspace(workspaceID string) error {
	return b.client.call("workspace.close", map[string]string{"workspace_id": workspaceID}, nil)
}
