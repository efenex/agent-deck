package ui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

func remoteWindowRows(t *testing.T, host, fields string) []session.Item {
	t.Helper()
	var sessions []session.RemoteSessionInfo
	if err := json.Unmarshal([]byte(`[{"id":"s1","title":"Worker","group":"work","status":"running"`+fields+`}]`), &sessions); err != nil {
		t.Fatal(err)
	}
	return buildRemoteFlatItems(host, sessions, nil)
}

const twoRemoteWindows = `,"windows":[{"index":1,"name":"main","current_command":"sh","activity":10},{"index":4,"name":"tests","current_command":"go","activity":20}]`

func TestRemoteWindowRows(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	if len(rows) != 4 {
		t.Fatalf("want host, group, session and one extra window, got %d rows", len(rows))
	}
	w := rows[3]
	if !w.IsWindow || w.Type == session.ItemTypeWindow || w.RemoteName != "lab" || w.WindowIndex != 4 || w.Level != rows[2].Level+1 || !w.IsLastWindow {
		t.Fatalf("unexpected remote window %+v", w)
	}
	var b strings.Builder
	(&Home{}).renderItem(&b, w, false, 3, nil, nil, 80)
	if got := stripAnsi(b.String()); !strings.Contains(got, "[4] tests go") || strings.Contains(got, "main") {
		t.Fatalf("unexpected window display %q", got)
	}
}

func TestRemoteWindowRefusesLocalActions(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	h := newTestHomeWithItems(120, 30, rows)
	defer h.cancel()
	h.cursor = len(rows) - 1
	keys := []tea.KeyMsg{
		keyMsg("enter"), {Type: tea.KeyEnter, Alt: true}, keyMsg(string(shiftEnterMarker)),
		{Type: tea.KeyShiftUp}, {Type: tea.KeyShiftDown}, {Type: tea.KeyCtrlUp}, {Type: tea.KeyCtrlDown},
		{Type: tea.KeyShiftLeft}, {Type: tea.KeyShiftRight}, {Type: tea.KeyCtrlG},
		{Type: tea.KeyRunes, Runes: []rune{'l'}, Alt: true},
	}
	for _, k := range strings.Fields("d r K J + - M D A f F X , p P m L y T c x e R s a o Q B V C E I u U W b Y shift+p shift+f shift+m shift+w shift+u shift+y") {
		keys = append(keys, keyMsg(k))
	}
	for _, key := range keys {
		h.clearError()
		_, cmd := h.handleMainKey(key)
		if cmd != nil || h.confirmDialog.IsVisible() || h.groupDialog.IsVisible() || h.err == nil || !strings.Contains(h.err.Error(), "display only") {
			t.Fatalf("%s on remote child should be refused, err=%v confirm=%t", key.String(), h.err, h.confirmDialog.IsVisible())
		}
	}
}

func TestRemoteWindowNavigation(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	h := newTestHomeWithItems(120, 30, rows)
	defer h.cancel()
	for _, key := range []tea.KeyMsg{keyMsg("left"), keyMsg("h"), keyMsg("H"), {Type: tea.KeyUp}} {
		h.cursor = len(rows) - 1
		h.handleMainKey(key)
		if h.cursor != len(rows)-2 || h.err != nil {
			t.Fatalf("%s should reach the parent, cursor=%d err=%v", key.String(), h.cursor, h.err)
		}
	}
}

func TestRemoteWindowGlobalKeys(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	for _, tc := range []struct {
		key string
		ok  func(*Home) bool
	}{
		{"?", func(h *Home) bool { return h.helpOverlay.IsVisible() }},
		{"S", func(h *Home) bool { return h.settingsPanel.IsVisible() }},
		{"w", func(h *Home) bool { return h.watcherPanel.IsVisible() }},
		{"z", func(h *Home) bool { return h.zoxidePicker.IsVisible() }},
		{"v", func(h *Home) bool { return h.previewMode == PreviewModeOutput }},
		{"alt+v", func(h *Home) bool { return h.sidebarMode == sidebarFlat }},
		{"t", func(h *Home) bool { return h.groupViewMode == session.GroupViewActiveTop }},
		{"O", func(h *Home) bool { return h.getPreviewOrientation() == PreviewOrientationBelow }},
		{"<", func(h *Home) bool { return h.getPreviewPct() < session.DefaultPreviewPct }},
		{">", func(h *Home) bool { return h.getPreviewPct() > session.DefaultPreviewPct }},
		{"alt+d", func(h *Home) bool { return h.deadLetterPanel.IsVisible() }},
		{"alt+t", func(h *Home) bool { return h.triggersPanel.IsVisible() }},
		{"alt+a", func(h *Home) bool { return h.agentsLoaded }},
		{"alt+n", func(h *Home) bool { return h.whatsNewDialog.IsVisible() }},
		{"Z", func(h *Home) bool { return h.reportDialog.IsVisible() }},
	} {
		t.Run(tc.key, func(t *testing.T) {
			setXDGTestHome(t) // Layout keys persist preferences.
			h := newTestHomeWithItems(120, 30, rows)
			defer h.cancel()
			h.embeddedLayout = true
			h.cursor = len(rows) - 1
			h.handleMainKey(keyMsg(tc.key))
			if h.err != nil || !tc.ok(h) {
				t.Fatalf("%s did not reach its global action, err=%v", tc.key, h.err)
			}
		})
	}
}

func TestRemoteWindowGlobalCommands(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	h := newTestHomeWithItems(120, 30, rows)
	defer h.cancel()
	h.cursor = len(rows) - 1
	// These have their own prerequisites or confirmations, independent of the row.
	for _, key := range []string{"i", "ctrl+x", "ctrl+z", "$", "shift+4"} {
		if handled, _ := h.handleRemoteWindowKey(key); handled {
			t.Errorf("%s should reach the main switch", key)
		}
	}
}

func TestRemoteWindowUnboundKey(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	h := newTestHomeWithItems(120, 30, rows)
	defer h.cancel()
	h.cursor = len(rows) - 1
	if _, cmd := h.handleMainKey(keyMsg("Ω")); cmd != nil || h.err != nil || h.cursor != len(rows)-1 {
		t.Fatalf("unbound key should be silent, cursor=%d err=%v", h.cursor, h.err)
	}
}

func TestRemoteWindowDoubleClick(t *testing.T) {
	rows := remoteWindowRows(t, "lab", twoRemoteWindows)
	h := newTestHomeWithItems(120, 30, rows)
	defer h.cancel()
	click := tea.MouseMsg{X: 5, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	for click.Y < h.height && h.mouseYToItemIndex(click.Y) != len(rows)-1 {
		click.Y++
	}
	h.handleMouse(click)
	if h.cursor != len(rows)-1 {
		t.Fatal("first click did not select the window")
	}
	if _, cmd := h.handleMouse(click); cmd != nil || h.lastClickIndex != -1 || h.isAttaching.Load() {
		t.Fatal("expected a double click without an attach")
	}
}

func TestRemoteWindowCreationUsesParent(t *testing.T) {
	for _, key := range []string{"n", "N", "g"} {
		t.Run(key, func(t *testing.T) {
			h := armHomeWithOneRemoteSession(t)
			defer h.cancel()
			h.flatItems = remoteWindowRows(t, "lab", twoRemoteWindows)
			h.cursor = len(h.flatItems) - 1
			_, cmd := h.handleMainKey(keyMsg(key))
			switch key {
			case "n":
				if h.pendingRemoteName != "lab" || h.newDialog.GetSelectedGroup() != "work" {
					t.Fatalf("new session target = %q, group = %q", h.pendingRemoteName, h.newDialog.GetSelectedGroup())
				}
			case "N":
				// Only the configured remote path arms the SSH attach. Never run it.
				if cmd == nil || !h.isAttaching.Load() || len(h.instances) != 0 {
					t.Fatal("quick create did not prepare a remote attach")
				}
			case "g":
				if h.groupDialog.RemoteName() != "lab" || h.groupDialog.contextParentPath != "work" || h.groupDialog.GetParentPath() != "" {
					t.Fatal("expected remote root group with a subgroup toggle under work")
				}
			}
		})
	}
}

func TestRemoteWindowCreationWithoutParent(t *testing.T) {
	rows := remoteWindowRows(t, "other", "")
	// A matching session ID on another host must never serve as the parent.
	rows = append(rows, remoteWindowRows(t, "lab", twoRemoteWindows)[3])
	h := newTestHomeWithItems(120, 30, rows)
	defer h.cancel()
	h.cursor = len(rows) - 1
	for _, k := range []string{"n", "N", "g"} {
		h.clearError()
		if _, cmd := h.handleMainKey(keyMsg(k)); cmd != nil || h.err == nil || !strings.Contains(h.err.Error(), "display only") {
			t.Fatalf("%s without a parent should be refused, err=%v", k, h.err)
		}
	}
}

func TestRemoteWindowLegacyAndSingle(t *testing.T) {
	for _, fields := range []string{"", `,"windows":[]`, `,"windows":[{"index":1,"name":"main"}]`} {
		rows := remoteWindowRows(t, "lab", fields)
		if len(rows) != 3 || rows[2].Type != session.ItemTypeRemoteSession || !rows[2].IsLastInGroup {
			t.Fatalf("expected unchanged remote tree, got %+v", rows)
		}
	}
}

func TestRemoteWindowIdentity(t *testing.T) {
	lab := remoteWindowRows(t, "lab", twoRemoteWindows)
	if len(lab) != 4 {
		t.Fatal("missing extra window")
	}
	h := &Home{flatItems: lab, cursor: 3}
	id := h.captureSelectedItemIdentity()
	other := remoteWindowRows(t, "other", twoRemoteWindows)
	local := session.Item{Type: session.ItemTypeWindow, WindowSessionID: "s1", WindowIndex: 4}
	h.flatItems = append(append([]session.Item{local}, other...), lab...)
	if _, ok := lab[3].Identity(); !ok || len(duplicateRowIdentities(h.flatItems)) != 0 {
		t.Fatal("expected unique window identities across local and both remotes")
	}
	if !h.restoreSelectedItemIdentity(id) || h.cursor != len(h.flatItems)-1 {
		t.Fatalf("cursor crossed hosts: %d", h.cursor)
	}
	h.flatItems = h.flatItems[:len(h.flatItems)-1]
	if !h.restoreSelectedItemIdentity(id) || h.cursor != len(h.flatItems)-1 {
		t.Fatalf("closed window did not fall back to remote parent: %d", h.cursor)
	}
}

func TestRemoteWindowRefreshAndSiblingOrder(t *testing.T) {
	h := seamBNewHome()
	apply := func(fields string) {
		t.Helper()
		var rows []session.RemoteSessionInfo
		if err := json.Unmarshal([]byte(`[{"id":"s1","group":"work"`+fields+`},{"id":"s2","group":"work"}]`), &rows); err != nil {
			t.Fatal(err)
		}
		h.applyRemoteFetch(h.pushedRemoteFetch(session.RemoteChange{Remote: "lab", Sessions: rows, HasData: true}))
	}
	apply("")
	h.cursor = h.remoteFlatItemIndex("lab", "s2")
	apply(twoRemoteWindows)
	if h.cursor < 1 || h.cursor != h.remoteFlatItemIndex("lab", "s2") || !h.flatItems[h.cursor-1].IsWindow {
		t.Fatal("inserting a window should keep the next session selected")
	}
	if id, ok := h.adjacentRemoteSibling(h.flatItems[h.cursor], -1); !ok || id != "s1" {
		t.Fatal("window blocked moving the session to its sibling")
	}
	h.cursor--
	apply(strings.Replace(twoRemoteWindows, "tests", "checks", 1))
	if h.flatItems[h.cursor].WindowName != "checks" {
		t.Fatal("window-only rename did not reach the selected row")
	}
	apply("")
	if h.cursor != h.remoteFlatItemIndex("lab", "s1") {
		t.Fatal("lost the remote parent after closing its extra window")
	}
}
