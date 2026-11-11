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
