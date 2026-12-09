package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/sendqueue"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

func r1cEvidence(t *testing.T, res sendDeliveryResult) map[string]interface{} {
	inst := session.NewInstanceWithTool("evidence-target", t.TempDir(), "claude")
	b, _ := json.Marshal(sendSuccessData(inst, "x", res, false))
	var m map[string]interface{}
	_ = json.Unmarshal(b, &m)
	return m
}

// R1c: a same-text pane/phone send must not claim the queue row a socket
// send created. Real busy socket shape: content-less enqueue, absorbed remove carrying the
// raw prompt, then the ID-bearing queued_command attachment.
func TestR1cQueueRowClaimedOnlyBySocketSend(t *testing.T) {
	const msg = "same text"
	const mid = "0b0b0b0b-1111-4222-8333-444455556666"
	for _, order := range []string{"socket-first", "pane-first"} {
		for _, guarded := range []bool{true, false} {
			name := order
			if guarded {
				name += "/guarded"
			} else {
				name += "/unguarded"
			}
			t.Run(name, func(t *testing.T) {
				f := newRedeliverFixture(t, false)
				t0 := f.now.Add(-5 * time.Minute)
				ts := func(d time.Duration) string { return t0.Add(d).Format(time.RFC3339Nano) }
				data := `{"type":"queue-operation","operation":"enqueue","timestamp":"` + ts(30*time.Second) + `"}` + "\n" +
					`{"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn","timestamp":"` + ts(90*time.Second) + `","content":"` + msg + `"}` + "\n" +
					`{"type":"attachment","uuid":"att","timestamp":"` + ts(30*time.Second) + `","attachment":{"type":"queued_command","prompt":"` + msg + `","commandMode":"prompt","isMeta":true,"origin":{"kind":"peer","from":"unknown","msg_id":"` + mid + `"}}}` + "\n"
				if err := os.WriteFile(f.path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				s1 := f.record(t, sendqueue.StateTyped)
				s1.Message, s1.SentAt, s1.Settled = msg, ts(0), true
				s1.DeliveryEvidence = r1cEvidence(t, sendDeliveryResult{delivery: deliveryQueuedSocket, transport: "socket", socketMsgID: mid})
				if err := sendqueue.Save(f.dir, s1); err != nil {
					t.Fatal(err)
				}
				s2 := f.record(t, sendqueue.StateTyped)
				s2.Message, s2.SentAt, s2.Settled, s2.RequireInputPrompt = msg, ts(10*time.Second), true, guarded
				s2.DeliveryEvidence = r1cEvidence(t, sendDeliveryResult{delivery: deliveryDelivered, transport: "tmux"})
				if err := sendqueue.Save(f.dir, s2); err != nil {
					t.Fatal(err)
				}
				first, second := s1, s2
				if order == "pane-first" {
					first, second = s2, s1
				}
				a := f.run(t, first, "rv-a", false)
				b := f.run(t, second, "rv-b", false)
				out := map[string]string{}
				if order == "socket-first" {
					out["socket"], out["pane"] = a.Outcome+"/"+a.Reason, b.Outcome+"/"+b.Reason
				} else {
					out["pane"], out["socket"] = a.Outcome+"/"+a.Reason, b.Outcome+"/"+b.Reason
				}
				if out["socket"] != "landed/" {
					t.Errorf("socket send = %s, want landed/ (its exact msg_id receipt is in the transcript)", out["socket"])
				}
				// The pane send never reached the transcript: the absorbed queue row
				// belongs to the socket send, whose receipt carries the same text.
				if out["pane"] != "blocked_unknown/content_present" {
					t.Errorf("pane send (never typed) = %s, want blocked_unknown/content_present", out["pane"])
				}
			})
		}
	}
}
