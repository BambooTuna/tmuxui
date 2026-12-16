package herdr

// autopilot の起動・停止に使う herdr 操作。autopilot はホスト側で動かす必要があるため
// (claude CLI や MCP の設定がホストにある)、herdr に専用 workspace を作ってその中で実行する。

// CreateWorkspace は workspace を作り、その workspace ID と最初の pane ID を返す。
func (b *HerdrBackend) CreateWorkspace(label, cwd string) (workspaceID, paneID string, err error) {
	var out struct {
		Workspace struct {
			WorkspaceID string `json:"workspace_id"`
		} `json:"workspace"`
		RootPane struct {
			PaneID string `json:"pane_id"`
		} `json:"root_pane"`
	}
	params := map[string]any{"focus": false, "label": label}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if err := b.client.call("workspace.create", params, &out); err != nil {
		return "", "", err
	}
	return out.Workspace.WorkspaceID, out.RootPane.PaneID, nil
}

// RunInPane はコマンド文字列を入力して Enter を送る。
func (b *HerdrBackend) RunInPane(paneID, command string) error {
	return b.client.call("pane.send_input", map[string]any{
		"pane_id": paneID, "text": command, "keys": []string{"enter"},
	}, nil)
}

func (b *HerdrBackend) PaneExists(paneID string) bool {
	return b.client.call("pane.get", map[string]string{"pane_id": paneID}, nil) == nil
}

func (b *HerdrBackend) CloseWorkspace(workspaceID string) error {
	return b.client.call("workspace.close", map[string]string{"workspace_id": workspaceID}, nil)
}
