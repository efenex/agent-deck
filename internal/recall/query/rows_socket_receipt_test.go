package query

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanLandedSocketReceipt(t *testing.T) {
	const id = "synthetic-msg"
	const peer = `{"kind":"peer","msg_id":"synthetic-msg"}`
	const user = `"type":"user","isMeta":true,"message":{"role":"user","content":"same text"}`
	const attachment = `"type":"attachment","attachment":{"type":"queued_command","prompt":"same text","origin":` + peer + `}`
	for _, tc := range []struct {
		name, fields string
		match        bool
	}{
		{"idle", user + `,"origin":` + peer, true},
		{"busy", attachment, true},
		{"plain identical user input", user, false},
		{"id only in prompt", strings.Replace(user, "same text", id, 1), false},
		{"other origin kind", user + `,"origin":{"kind":"system","msg_id":"synthetic-msg"}`, false},
		{"summary", user + `,"origin":` + peer + `,"isCompactSummary":true`, false},
		{"wrong id", strings.Replace(attachment, id, "SYNTHETIC-MSG", 1), false},
		{"missing id", strings.Replace(attachment, peer, `{"kind":"peer"}`, 1), false},
		{"numeric id", strings.Replace(attachment, `"`+id+`"`, `123`, 1), false},
		{"wrong origin location", strings.Replace(attachment, `,"origin":`+peer, "", 1) + `,"origin":` + peer, false},
		{"hook", strings.Replace(attachment, "queued_command", "hook_additional_context", 1), false},
		{"tool result", `"type":"user","isMeta":true,"origin":` + peer + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool","content":"same text"}]}`, false},
		{"absorbed queue operation", `"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn","content":"same text","origin":` + peer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An enqueue of the same text must neither prove the socket send nor
			// suppress an ID-bearing attachment as the display parser would.
			data := `{"type":"queue-operation","operation":"enqueue","timestamp":"` + rvTS + `","content":"same text"}` + "\n" +
				`{"uuid":"receipt","timestamp":"` + rvTS + `",` + tc.fields + "}\n"
			path := filepath.Join(t.TempDir(), "rows.jsonl")
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			text := "same text"
			if tc.match {
				text = "" // ID proof doesn't even require a message body to compare.
			}
			scan := ScanLanded(context.Background(), "claude", path, text, LandedWindow{To: -1, SocketMsgID: id})
			if !scan.Complete || scan.Pending || scan.Present != tc.match || (tc.match && (len(scan.Candidates) != 1 || scan.Candidates[0].ID != "receipt")) {
				t.Fatalf("scan = %+v, want receipt: %t", scan, tc.match)
			}
		})
	}
}
