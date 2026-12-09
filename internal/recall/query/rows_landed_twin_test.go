package query

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// R1c: the absorbed queue row of a socket send is the twin of its ID-bearing
// receipt. A text scan must not hand that row to another send of the same text.
func TestScanLandedTextProofIgnoresSocketTwinQueueRow(t *testing.T) {
	const mid = "0b0b0b0b-1111-4222-8333-444455556666"
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return t0.Add(d).Format(time.RFC3339Nano) }
	enqueue := `{"type":"queue-operation","operation":"enqueue","timestamp":"` + ts(0) + `"}` + "\n"
	contentEnqueue := `{"type":"queue-operation","operation":"enqueue","timestamp":"` + ts(0) + `","content":"same text"}` + "\n"
	remove := `{"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn","timestamp":"` + ts(time.Minute) + `","content":"same text"}` + "\n"
	receipt := func(at time.Duration, origin, prompt string) string {
		return `{"type":"attachment","uuid":"att","timestamp":"` + ts(at) + `","attachment":{"type":"queued_command","prompt":"` + prompt + `","isMeta":true,"origin":` + origin + "}}\n"
	}
	peerID := `{"kind":"peer","from":"unknown","msg_id":"` + mid + `"}`
	for _, tc := range []struct {
		name, data string
		wantRow    bool // the queue row stays a text candidate
	}{
		{"twin of an ID receipt", enqueue + remove + receipt(0, peerID, "same text"), false}, // receipt is stamped with the enqueue time, as Claude writes it
		{"receipt first", enqueue + receipt(0, peerID, "same text") + remove, false},
		{"content-bearing enqueue", contentEnqueue + remove + receipt(0, peerID, "same text"), false},
		{"pane send alone (no receipt)", enqueue + remove, true},
		{"receipt without msg_id", enqueue + remove + receipt(time.Minute, `{"kind":"peer","from":"unknown"}`, "same text"), true},
		{"receipt of other text", enqueue + remove + receipt(0, peerID, "other text"), true},
		{"receipt long after the row", enqueue + remove + receipt(time.Hour, peerID, "same text"), true},
		{"row long after the receipt", enqueue + remove + receipt(-time.Hour, peerID, "same text"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rows.jsonl")
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			scan := ScanLanded(context.Background(), "claude", path, "same text", LandedWindow{To: -1})
			if !scan.Complete || scan.Pending || !scan.Present || (len(scan.Candidates) == 1) != tc.wantRow || len(scan.Candidates) > 1 {
				t.Fatalf("scan = %+v, want candidate row: %t (and presence either way)", scan, tc.wantRow)
			}
		})
	}
}
