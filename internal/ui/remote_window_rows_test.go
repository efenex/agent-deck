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
	for _, key := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune{'d'}}, {Type: tea.KeyRunes, Runes: []rune{'r'}}, {Type: tea.KeyEnter}} {
		h.clearError()
		_, cmd := h.handleMainKey(key)
		if cmd != nil || h.confirmDialog.IsVisible() || h.groupDialog.IsVisible() || h.err == nil || !strings.Contains(h.err.Error(), "display only") {
			t.Fatalf("%s on remote child should be refused, err=%v confirm=%t", key.String(), h.err, h.confirmDialog.IsVisible())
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
