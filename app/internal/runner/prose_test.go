package runner

import (
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

// A browser that lost part of a reply re-reads the session while the turn
// still runs. The read must hold the prose not stored yet, and say where it
// ends, or the bubble cannot be repaired until the turn is over.
func TestTranscriptHoldsTheUnstoredReply(t *testing.T) {
	fp := &fakeProvider{gate: make(chan struct{}), script: []agent.Event{
		{Type: agent.EventText, Text: "Hello, "},
		{Type: agent.EventToolUse, Tool: &agent.ToolEvent{Name: "Read"}},
		{Type: agent.EventText, Text: "wörld "},
		{Type: agent.EventText, Text: "😀"},
	}}
	r, _, sess := setup(t, fp)
	ch, unsub := r.Hub().Subscribe(sess.ID)
	defer unsub()

	if _, err := r.Send(sess.ID, "hi"); err != nil {
		t.Fatalf("send: %v", err)
	}
	// Ends count UTF-16 units, as a browser measures a string, across all
	// the prose of the turn: a stored reply does not reset them.
	var ends []int
	timeout := time.After(2 * time.Second)
	for len(ends) < 3 {
		select {
		case ev := <-ch:
			if ev.Event.Type == agent.EventText {
				ends = append(ends, ev.End)
			}
		case <-timeout:
			t.Fatalf("timed out; ends so far %v", ends)
		}
	}
	if ends[0] != 7 || ends[1] != 13 || ends[2] != 15 {
		t.Errorf("ends = %v, want [7 13 15]", ends)
	}

	messages, prose, err := r.Transcript(sess.ID)
	if err != nil {
		t.Fatalf("transcript: %v", err)
	}
	last := messages[len(messages)-1]
	if last.Role != store.RoleAssistant || last.Content != "wörld 😀" || !last.Streaming || last.TurnID == 0 {
		t.Errorf("last message = %+v, want the streaming reply", last)
	}
	if prose == nil || prose.End != 15 || prose.TurnID != last.TurnID {
		t.Errorf("prose = %+v, want end 15 in turn %d", prose, last.TurnID)
	}

	close(fp.gate)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "turn to finish")
	messages, prose, err = r.Transcript(sess.ID)
	if err != nil {
		t.Fatalf("transcript: %v", err)
	}
	last = messages[len(messages)-1]
	if prose != nil || last.Streaming || last.Content != "wörld 😀" || last.ID == 0 {
		t.Errorf("after the turn: prose %+v, last %+v, want only the stored reply", prose, last)
	}
}

// A window draws what streamed during a session read over what it brought, so
// it has to know which rows that read holds and where each reply ended.
func TestEventsSayWhereTheyStand(t *testing.T) {
	fp := &fakeProvider{script: []agent.Event{
		{Type: agent.EventText, Text: "Hello"},
		{Type: agent.EventToolUse, Tool: &agent.ToolEvent{Name: "Read"}},
		{Type: agent.EventText, Text: "Bye"},
		{Type: agent.EventError, Text: "broke"},
		{Type: agent.EventDone, Usage: &agent.Usage{}},
	}}
	r, st, sess := setup(t, fp)
	ch, unsub := r.Hub().Subscribe(sess.ID)
	defer unsub()
	if _, err := r.Send(sess.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	rows := map[string]int64{}
	end := 0
	timeout := time.After(2 * time.Second)
	for end == 0 {
		select {
		case ev := <-ch:
			switch ev.Event.Type {
			case agent.EventToolUse:
				rows[store.RoleTool] = ev.RowID
			case agent.EventError:
				rows[store.RoleError] = ev.RowID
			case agent.EventDone:
				end = ev.End
			}
		case <-timeout:
			t.Fatal("no done event with an end")
		}
	}
	if end != 8 {
		t.Errorf("done ends at %d, want 8", end)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "turn to finish")
	for _, m := range mustMessages(t, st, sess.ID) {
		if want, ok := rows[m.Role]; ok && (want == 0 || want != m.ID) {
			t.Errorf("%s event names row %d, stored as %d", m.Role, want, m.ID)
		}
	}
}
