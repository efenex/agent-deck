package query

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/recall/reader"
)

// LandedScanBytes bounds both late-proof scans and failed-reopen presence
// checks. Incomplete coverage is never evidence that content is absent.
const LandedScanBytes int64 = 4 << 20

// LandedWindow restricts a scan to [From, To) and a timestamp interval. A
// matching TranscriptOffset extends coverage past MaxBytes: when [From, To)
// exceeds the cap, the scan starts at the row straddling the offset instead.
// To < 0 means the current EOF. MaxBytes <= 0 uses LandedScanBytes.
// PeerEnvelope accepts envelopes for conservative text presence checks.
// SocketMsgID instead matches only native Claude peer receipts, never text.
type LandedWindow struct {
	From, To            int64
	NotBefore, NotAfter time.Time
	MaxBytes            int64
	PeerEnvelope        bool
	SocketMsgID         string
	// TranscriptOffset proves byte coverage from the send even when the full
	// file exceeds MaxBytes. It must match the current path and file identity.
	TranscriptOffset *reader.TranscriptOffset
}

// LandedCandidate contains no transcript content.
type LandedCandidate struct {
	ID string
	TS string
}

// LandedScan distinguishes absence from incomplete coverage. Present also
// includes matching input still queued in the receiver: reopening that would
// duplicate it. Several Candidates establish presence, not unique attribution.
type LandedScan struct {
	Candidates []LandedCandidate
	Present    bool
	Pending    bool
	Complete   bool
	Reason     string
}

// ScanLanded uses the existing native row parser and full-message matcher,
// but never stops at the first match. It tracks queue removal/absorption and
// checks the entire bounded window before claiming a unique landed row.
func ScanLanded(ctx context.Context, harness, path, text string, w LandedWindow) LandedScan {
	unknown := func(reason string) LandedScan { return LandedScan{Reason: reason} }
	if !SupportsDirectRows(harness) || (w.SocketMsgID != "" && harness != "claude") {
		return unknown("unsupported")
	}
	var want string
	if w.SocketMsgID == "" {
		want = normalizeLanded(text)
		if want == "" {
			return unknown("empty_content")
		}
	}
	// An offset taken in another file (a restarted native conversation)
	// says nothing about this one, which keeps the legacy rules.
	if w.TranscriptOffset != nil && w.TranscriptOffset.Path != path {
		w.TranscriptOffset = nil
	}
	f, err := os.Open(path)
	if err != nil {
		if w.TranscriptOffset != nil {
			return unknown("scan_limit")
		}
		return unknown("source_unreadable")
	}
	defer f.Close()
	info, err := f.Stat()
	if w.TranscriptOffset != nil && (err != nil || !w.TranscriptOffset.Matches(f, path, info)) {
		return unknown("scan_limit")
	}
	if err != nil || !info.Mode().IsRegular() || w.From < 0 || info.Size() < w.From {
		return unknown("source_shortened")
	}
	to := w.To
	if to < 0 {
		to = info.Size()
	}
	if to > info.Size() || to < w.From {
		return unknown("source_shortened")
	}
	limit := w.MaxBytes
	if limit <= 0 {
		limit = LandedScanBytes
	}
	start := w.From
	result := LandedScan{Complete: true}
	if offset := w.TranscriptOffset; offset != nil {
		// Never infer byte coverage from timestamps: native rows can be
		// written out of timestamp order. Count the cap from the saved EOF;
		// only the fixed backstep may read bytes before it.
		if offset.Offset < w.From || offset.Offset > to {
			return unknown("scan_limit")
		}
		offsetStart, ok := landedOffsetStart(f, offset.Offset)
		if to-w.From > limit {
			if !ok || to-offset.Offset > limit {
				return unknown("scan_limit")
			}
			// Keep the legacy tail as well: a row of an earlier attempt can
			// sit before this attempt's offset, and the legacy tail scan saw
			// it. Proof scans start at the offset (From), so they gain nothing.
			start = max(w.From, tailStart(f, to, limit))
		}
		// The offset never narrows the legacy window; it only adds the row
		// straddling it and, over the cap, completes the coverage.
		if ok && offsetStart < start {
			start = offsetStart
		}
	} else if to-start > limit {
		start = tailStart(f, to, limit)
		result.Complete, result.Reason = false, "scan_limit"
	}
	// A saved offset must be a line boundary. Starting mid-record could hide
	// queued copies or reinterpret a replaced/truncated source as fresh input.
	if start > 0 {
		var b [1]byte
		if _, err := f.ReadAt(b[:], start-1); err != nil || b[0] != '\n' {
			return unknown("source_boundary")
		}
	}
	fresh := func(ts string) bool {
		t, err := time.Parse(time.RFC3339Nano, ts)
		return err == nil && (w.NotBefore.IsZero() || !t.Before(w.NotBefore.Add(-landedClockSkew))) &&
			(w.NotAfter.IsZero() || !t.After(w.NotAfter))
	}
	// Store only matches, never transcript bodies. Queue rows can be removed
	// or replaced by a native user row later in this same scan.
	matches := make(map[string]LandedCandidate)
	pending := make(map[string]bool)
	// Text proof only: queue-operation rows by ID, and the times of ID-bearing
	// peer receipts carrying the same text (see socketTwins).
	var queueRows map[string]time.Time // latest timestamp per queue-operation row
	var receipts []time.Time
	p := newRowParser(harness, rowParserState{})
	end, err := scanLines(ctx, f, start, to, func(line []byte, _ int64) error {
		if !json.Valid(line) {
			result.Complete, result.Reason = false, "source_malformed"
			return nil
		}
		var frames []RowFrame
		if w.SocketMsgID != "" {
			frames = p.socketReceipt(line, w.SocketMsgID)
		} else {
			if at, ok := idPeerReceipt(line, want); ok {
				receipts = append(receipts, at)
			}
			frames = p.line(line)
		}
		for _, fr := range frames {
			matched := fr.Frame == "row" && fr.Row != nil && (w.SocketMsgID != "" || landedMatchPeer(fr.Row, want, w.PeerEnvelope))
			if matched {
				if _, err := time.Parse(time.RFC3339Nano, fr.Row.TS); err != nil {
					result.Complete, result.Reason = false, "source_timestamp"
				}
			}
			switch {
			case fr.Frame == "remove":
				delete(matches, fr.ID)
				delete(pending, fr.ID)
				delete(queueRows, fr.ID)
			case fr.Row == nil:
			case fr.Frame == "update" && pending[fr.Row.ID] && fr.Row.Queued != nil && !*fr.Row.Queued:
				delete(pending, fr.Row.ID)
				if fresh(fr.Row.TS) {
					matches[fr.Row.ID] = LandedCandidate{ID: fr.Row.ID, TS: fr.Row.TS}
					// The absorbing remove, not the enqueue, is when the row lands.
					if queueRows == nil {
						queueRows = make(map[string]time.Time)
					}
					queueRows[fr.Row.ID], _ = time.Parse(time.RFC3339Nano, fr.Row.TS)
				}
			case !matched:
			case fresh(fr.Row.TS):
				if fr.Row.RawType == "queue-operation" {
					if queueRows == nil {
						queueRows = make(map[string]time.Time)
					}
					queueRows[fr.Row.ID], _ = time.Parse(time.RFC3339Nano, fr.Row.TS)
				}
				if fr.Row.Queued != nil && *fr.Row.Queued {
					pending[fr.Row.ID] = true
				} else {
					matches[fr.Row.ID] = LandedCandidate{ID: fr.Row.ID, TS: fr.Row.TS}
				}
			}
		}
		return nil
	})
	if err != nil || end != to {
		result.Complete, result.Reason = false, "source_incomplete"
	}
	// Appending is allowed; replacement or truncation while scanning is not.
	if current, err := os.Stat(path); err != nil || !os.SameFile(info, current) || current.Size() < to {
		result.Complete, result.Reason = false, "source_changed"
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Complete, result.Reason = false, "scan_timeout"
	}
	// A queue row that is the twin of an ID-bearing peer receipt belongs to
	// the socket send that carried that ID. It stays evidence of presence
	// (a resend would duplicate it) but proves no text send.
	twinned := false
	for id := range matches {
		if at, ok := queueRows[id]; ok && socketTwin(at, receipts) {
			delete(matches, id)
			twinned = true
		}
	}
	for _, candidate := range matches {
		result.Candidates = append(result.Candidates, candidate)
	}
	result.Pending = len(pending) > 0
	result.Present = len(matches) > 0 || result.Pending || twinned
	return result
}

// socketReceipt feeds only native peer inputs bearing the child's exact ID to
// the parser. In particular, text-based queue operations cannot prove delivery
// or hide a later queued_command receipt through timeline deduplication.
func (p *rowParser) socketReceipt(line []byte, msgID string) []RowFrame {
	rec := timelineObject(line)
	if timelineString(rec["uuid"]) == "" {
		return nil
	}
	var origin map[string]json.RawMessage
	switch timelineString(rec["type"]) {
	case "user":
		if string(rec["isMeta"]) != "true" || string(rec["isCompactSummary"]) == "true" {
			return nil
		}
		origin = timelineObject(rec["origin"])
	case "attachment":
		a := timelineObject(rec["attachment"])
		if timelineString(a["type"]) != "queued_command" {
			return nil
		}
		origin = timelineObject(a["origin"])
	default:
		return nil
	}
	if timelineString(origin["kind"]) != "peer" || timelineString(origin["msg_id"]) != msgID {
		return nil
	}
	for _, fr := range p.claude(rec, line) {
		// A native meta prompt or consumed attachment, never a tool result.
		if fr.Frame == "row" && fr.Row.Kind == "system" {
			return []RowFrame{fr}
		}
	}
	return nil
}

// Claude stamps a socket send's queued_command receipt with the ENQUEUE time
// but writes it when the turn absorbs the message, right after the absorbing
// remove row, which carries the (later) absorb time. Measured on real busy
// socket transcripts: remove 8-84s after the receipt's timestamp, the receipt
// 1-7 lines after the remove. So a queue row is the receipt's twin when it
// lands at most socketTwinWindow after the receipt's timestamp (the redelivery
// proof window: nothing later is ever proof), give or take clock rounding.
// Being near a same-text receipt is ambiguity, and ambiguity fails closed.
const (
	socketTwinSkew   = 5 * time.Second
	socketTwinWindow = 10 * time.Minute
)

func socketTwin(at time.Time, receipts []time.Time) bool {
	if at.IsZero() {
		return len(receipts) > 0 // unreadable time: fail closed
	}
	for _, r := range receipts {
		if r.IsZero() || (!at.Before(r.Add(-socketTwinSkew)) && !at.After(r.Add(socketTwinWindow))) {
			return true
		}
	}
	return false
}

// idPeerReceipt reports a queued_command attachment from a peer whose origin
// carries a msg_id and whose prompt is the wanted text. Only a socket send
// produces one (the ID is the sender's wire msg_id, kept by Claude for UUIDs).
// The parser drops that attachment when the same text was absorbed from the
// queue, so the queue row is the only row left and must not be taken for a
// text send. The time is zero when the row's timestamp cannot be read.
func idPeerReceipt(line []byte, want string) (time.Time, bool) {
	rec := timelineObject(line)
	if timelineString(rec["type"]) != "attachment" {
		return time.Time{}, false
	}
	a := timelineObject(rec["attachment"])
	if timelineString(a["type"]) != "queued_command" {
		return time.Time{}, false
	}
	origin := timelineObject(a["origin"])
	if timelineString(origin["kind"]) != "peer" || timelineString(origin["msg_id"]) == "" {
		return time.Time{}, false
	}
	prompt := timelineString(a["prompt"])
	text, _ := UnwrapPastedContent(prompt)
	if normalizeLanded(text) != want && !landedPeerMatch(prompt, want) {
		return time.Time{}, false
	}
	at, _ := time.Parse(time.RFC3339Nano, timelineString(rec["timestamp"]))
	return at, true
}

// landedOffsetStart includes the row straddling EOF at send time. A row
// completed before the capture was written before anything was typed, so it is
// never this send's row and stays outside the window (a proof scan must not
// claim it). Never skip a partial row: if its start is outside this bounded
// backstep, fail closed.
func landedOffsetStart(f *os.File, offset int64) (int64, bool) {
	const backstep int64 = 64 << 10
	start := max(int64(0), offset-backstep)
	b := make([]byte, offset-start)
	if len(b) == 0 {
		return 0, true
	}
	if _, err := f.ReadAt(b, start); err != nil {
		return 0, false
	}
	if b[len(b)-1] == '\n' {
		return offset, true
	}
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		return start + int64(i) + 1, true
	}
	return 0, start == 0
}
