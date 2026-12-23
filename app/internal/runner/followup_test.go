package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

// openProvider's first turn streams whatever the test writes to events, so a
// test decides when replies end and prompts are taken. Later turns end at
// once.
type openProvider struct {
	fakeProvider
	runs    atomic.Int32
	events  chan agent.Event
	prompts chan string // what the first turn was handed
	refuse  atomic.Bool // FollowUp.Send fails, as it does once stdin closed
	ctx     context.Context
}

func newOpenProvider() *openProvider {
	return &openProvider{events: make(chan agent.Event), prompts: make(chan string, 4)}
}

func (p *openProvider) Run(ctx context.Context, req agent.TurnRequest) (<-chan agent.Event, error) {
	if p.runs.Add(1) > 1 {
		done := make(chan agent.Event, 1)
		done <- agent.Event{Type: agent.EventDone}
		close(done)
		return done, nil
	}
	p.ctx = ctx
	out := make(chan agent.Event)
	go func() {
		defer close(out)
		for {
			select {
			case ev, ok := <-p.events:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (p *openProvider) followUp() *agent.FollowUp {
	return agent.NewFollowUp(func(prompt string) error {
		if p.refuse.Load() {
			return errors.New("turn has ended")
		}
		p.prompts <- prompt
		return nil
	})
}

func roles(t *testing.T, st *store.Store, sessionID string) []string {
	t.Helper()
	msgs, err := st.ListMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Role + ":" + m.Content
	}
	return out
}

// A turn takes prompts from its first background task on, while the reply that
// started it is still under way. The prompt interrupts nothing: it is stored
// below the prose before it, and the reply goes on.
func TestPromptJoinsAReplyWithBackgroundTasks(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	first, err := r.Send(sess.ID, "run the tests and fix the docs")
	if err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Tests running."}
	if _, err := r.Send(sess.ID, "too early"); !errors.Is(err, ErrBusy) {
		t.Fatalf("a reply without background tasks took a prompt: %v", err)
	}
	started := agent.BackgroundEvent(agent.BackgroundTask{ID: "b1", Status: "running"})
	started.FollowUp = p.followUp()
	p.events <- started
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	if _, waiting := r.PromptState(sess.ID); waiting {
		t.Fatal("the agent is replying, not waiting")
	}

	joined, err := r.Send(sess.ID, "skip the changelog")
	if err != nil || joined.ID != first.ID {
		t.Fatalf("joined turn %+v, err %v; want turn %d", joined, err, first.ID)
	}
	if got := <-p.prompts; got != "skip the changelog" {
		t.Fatalf("provider was handed %q", got)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Fixing docs."}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventText, Text: "Changelog skipped."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { _, waiting := r.PromptState(sess.ID); return waiting }, "the agent to wait")
	p.events <- agent.Event{Type: agent.EventText, Text: "Tests passed."}
	waitFor(t, func() bool { _, waiting := r.PromptState(sess.ID); return !waiting }, "the agent to reply again")
	p.events <- agent.Event{Type: agent.EventDone}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	if p.runs.Load() != 1 {
		t.Fatalf("%d turns ran, want 1", p.runs.Load())
	}

	var got []string
	for _, m := range roles(t, st, sess.ID) {
		if !strings.HasPrefix(m, store.RoleBackground) {
			got = append(got, m)
		}
	}
	want := []string{"user:run the tests and fix the docs", "assistant:Tests running.", "assistant:Fixing docs.",
		"user:skip the changelog", "assistant:Changelog skipped.", "assistant:Tests passed."}
	if !slices.Equal(got, want) {
		t.Fatalf("messages = %q, want %q", got, want)
	}
}

// A prompt sent while the turn waits on background tasks goes into that turn.
// It is stored when the provider starts on it, after the reply it waited
// behind, and the turn ends once the provider closes it.
func TestPromptJoinsATurnWaitingOnBackgroundTasks(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	first, err := r.Send(sess.ID, "build both games")
	if err != nil {
		t.Fatal(err)
	}
	if r.AcceptsPrompts(sess.ID) {
		t.Fatal("a turn takes prompts only once a reply leaves it open")
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Builds started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")

	joined, err := r.Send(sess.ID, "status?")
	if err != nil || joined.ID != first.ID {
		t.Fatalf("follow-up joined turn %+v, err %v; want turn %d", joined, err, first.ID)
	}
	if got := <-p.prompts; got != "status?" {
		t.Fatalf("provider was handed %q", got)
	}
	// Stored on acceptance, without a turn until the provider starts on it.
	if last := lastMessage(t, st, sess.ID); last.Content != "status?" || last.TurnID != 0 {
		t.Fatalf("accepted prompt stored as %+v", last)
	}
	if pending := r.PendingFollowUps(sess.ID); len(pending) != 1 {
		t.Fatalf("pending = %v", pending)
	}
	// A task notification is answered before the prompt is taken.
	p.events <- agent.Event{Type: agent.EventText, Text: "Game A built."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventText, Text: "Game B still building."}
	p.events <- agent.Event{Type: agent.EventDone}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")

	want := []string{"user:build both games", "assistant:Builds started.", "assistant:Game A built.",
		"user:status?", "assistant:Game B still building."}
	if got := roles(t, st, sess.ID); len(got) != len(want) {
		t.Fatalf("messages = %q, want %q", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("messages = %q, want %q", got, want)
			}
		}
	}
	if turns, _ := st.ListTurns(sess.ID); len(turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(turns))
	}
	messages, _ := st.ListMessages(sess.ID)
	for _, m := range messages {
		if m.TurnID != first.ID {
			t.Errorf("message %q has turn %d", m.Content, m.TurnID)
		}
	}
	if r.AcceptsPrompts(sess.ID) {
		t.Error("an ended turn still takes prompts")
	}
}

func lastMessage(t *testing.T, st *store.Store, sessionID string) store.Message {
	t.Helper()
	messages, err := st.ListMessages(sessionID)
	if err != nil || len(messages) == 0 {
		t.Fatalf("messages = %v, err %v", messages, err)
	}
	return messages[len(messages)-1]
}

// A turn that ends before the provider starts on the prompts it accepted —
// stopped, quit, or the CLI gone — keeps them: they move to the end of the
// transcript without a turn, which marks them unprocessed. Send now loses its
// queue row only once the provider has the prompt.
func TestUntakenFollowUpsSurviveTheTurn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	if _, err := r.Send(sess.ID, "status?"); err != nil {
		t.Fatal(err)
	}
	<-p.prompts
	queued, err := r.Enqueue(sess.ID, "deploy when ready")
	if err != nil {
		t.Fatal(err)
	}
	joined, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse)
	if err != nil || joined == nil || joined.Content != "deploy when ready" || joined.TurnID != 0 {
		t.Fatalf("joined %+v, err %v", joined, err)
	}
	<-p.prompts
	p.events <- agent.Event{Type: agent.EventText, Text: "Still working."}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")

	messages, err := st.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range messages {
		got = append(got, fmt.Sprintf("%s:%s:%v", m.Role, m.Content, m.TurnID != 0))
	}
	want := []string{"user:build:true", "assistant:Still working.:true", "user:status?:false", "user:deploy when ready:false"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("messages = %q, want %q", got, want)
	}
	if left, _ := st.ListQueuedMessages(sess.ID); len(left) != 0 {
		t.Fatalf("queue = %+v", left)
	}
}

// After a provider outage agenttik retries the prompt it interrupted by
// itself — here a follow-up, not the turn's prompt, which was answered — and
// prompts it accepted but never started on wait in the queue behind that
// retry. Neither stays in the transcript as well.
func TestUntakenFollowUpsWaitBehindAnOutageRetry(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	for _, prompt := range []string{"status?", "deploy?"} {
		if _, err := r.Send(sess.ID, prompt); err != nil {
			t.Fatal(err)
		}
		<-p.prompts
	}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")

	queued, err := st.ListQueuedMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 2 || queued[0].Prompt != "status?" || queued[0].RetryAt == 0 || queued[1].Prompt != "deploy?" {
		t.Fatalf("queue = %+v", queued)
	}
	for _, m := range mustMessages(t, st, sess.ID) {
		if m.Content == "status?" || m.Content == "deploy?" {
			t.Fatalf("requeued prompt still in the transcript: %+v", m)
		}
	}
}

// An outage while the agent answers a follow-up retries that follow-up, not
// the turn's prompt, which was answered: retrying it would relaunch the work
// it had started.
func TestOutageRetriesTheFollowUpItInterrupted(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	if _, err := r.Send(sess.ID, "status?"); err != nil {
		t.Fatal(err)
	}
	<-p.prompts
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	queued, _ := st.ListQueuedMessages(sess.ID)
	if len(queued) != 1 || queued[0].Prompt != "status?" || queued[0].RetryAt == 0 {
		t.Fatalf("queue = %+v, want only status? waiting for a retry", queued)
	}
	if got, _ := st.GetSession(sess.ID); got.Status != store.StatusWaiting {
		t.Fatalf("session status = %q", got.Status)
	}
}

// sendTogether hands an open turn two prompts, then queues a later one.
func sendTogether(t *testing.T, p *openProvider, r *Runner, sess *store.Session) {
	t.Helper()
	for _, prompt := range []string{"two", "three"} {
		if _, err := r.Send(sess.ID, prompt); err != nil {
			t.Fatal(err)
		}
		<-p.prompts
	}
	time.Sleep(2 * time.Millisecond) // the queue orders by millisecond
	if _, err := r.Enqueue(sess.ID, "four"); err != nil {
		t.Fatal(err)
	}
}

// queueOrder is a session's queue as prompt:held, oldest first.
func queueOrder(t *testing.T, st *store.Store, sessionID string) string {
	t.Helper()
	var order []string
	for _, q := range waiting(t, st, sessionID) {
		order = append(order, fmt.Sprintf("%s:%v", q.Prompt, q.RetryAt != 0))
	}
	return strings.Join(order, " ")
}

// Prompts written during a reply are answered together, so an outage there
// interrupts them all. When nothing was done for them, each goes back to the
// queue, for the same retry, in the order they were sent and ahead of what was
// queued after them. A turn that produced nothing is erased when its own
// prompt goes back too, and must not take the others with it.
func TestOutageRequeuesEveryPromptAnsweredTogether(t *testing.T) {
	for name, tc := range map[string]struct {
		reply      string // to the turn's prompt, or to an old notification
		own        bool   // the turn's prompt is answered with the others
		queue, log string
	}{
		"prompt answered": {"Build started.", false, "two:true three:true four:false",
			"user:build assistant:Build started. error:" + capacityFailure},
		"prompt answered with nothing": {"", false, "two:true three:true four:false",
			"user:build error:" + capacityFailure},
		"with the turn's prompt": {"", true, "build:true two:true three:true four:false", ""},
		"with it after a notification": {"Noted.", true, "build:true two:true three:true four:false",
			"user:build assistant:Noted. error:" + capacityFailure},
	} {
		t.Run(name, func(t *testing.T) {
			p := newOpenProvider()
			r, st, sess := setup(t, p)
			if _, err := r.Send(sess.ID, "build"); err != nil {
				t.Fatal(err)
			}
			if tc.reply != "" {
				p.events <- agent.Event{Type: agent.EventText, Text: tc.reply}
			}
			p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
			waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
			sendTogether(t, p, r, sess)
			if tc.own {
				p.events <- agent.Event{Type: agent.EventPromptTaken}
			}
			p.events <- agent.Event{Type: agent.EventFollowUp}
			p.events <- agent.Event{Type: agent.EventFollowUp}
			p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
			close(p.events)
			waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")

			if got := queueOrder(t, st, sess.ID); got != tc.queue {
				t.Errorf("queue = %s, want %s", got, tc.queue)
			}
			retries := map[int64]bool{}
			for _, q := range waiting(t, st, sess.ID) {
				if q.RetryAt != 0 {
					retries[q.RetryAt] = true
				}
			}
			if len(retries) != 1 {
				t.Errorf("retries = %v, want one", retries)
			}
			if got := strings.Join(roles(t, st, sess.ID), " "); got != tc.log {
				t.Errorf("transcript = %s, want %s", got, tc.log)
			}
			if got, _ := st.GetSession(sess.ID); got.Status != store.StatusWaiting {
				t.Errorf("session status = %q", got.Status)
			}
		})
	}
}

// A prompt queued first and sent into the turn last goes back last: the order
// they were sent in is kept, not the one they were written in.
func TestOutageKeepsTheOrderPromptsWereSentIn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	queued, err := r.Enqueue(sess.ID, "written first")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // the queue orders by millisecond
	if _, err := r.Send(sess.ID, "sent first"); err != nil {
		t.Fatal(err)
	}
	if joined, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse); err != nil || joined == nil {
		t.Fatalf("joined %+v, err %v", joined, err)
	}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	if got := queueOrder(t, st, sess.ID); got != "sent first:true written first:true" {
		t.Fatalf("queue = %s", got)
	}
}

// Once the agent has worked on any of the prompts it answers together, none is
// sent again: one "go on" picks the work up, ahead of what was queued later.
func TestOutageAfterWorkOnPromptsAnsweredTogetherGoesOnOnce(t *testing.T) {
	followUp := agent.Event{Type: agent.EventFollowUp}
	work := agent.Event{Type: agent.EventToolUse, Tool: &agent.ToolEvent{ID: "t1", Name: "Bash", Input: "make"}}
	for name, events := range map[string][]agent.Event{
		"after both":    {followUp, followUp, work},
		"between them":  {followUp, work, followUp},
		"with a detour": {followUp, followUp, {Type: agent.EventText, Text: "On it."}, work},
	} {
		t.Run(name, func(t *testing.T) {
			p := newOpenProvider()
			r, st, sess := setup(t, p)
			openTurnOn(t, p, r, sess)
			sendTogether(t, p, r, sess)
			for _, ev := range events {
				p.events <- ev
			}
			p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
			close(p.events)
			waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
			if got := queueOrder(t, st, sess.ID); got != "go on:true four:false" {
				t.Errorf("queue = %s", got)
			}
			for _, prompt := range []string{"two", "three"} {
				if m := lastUser(t, st, sess.ID, prompt); m.TurnID == 0 {
					t.Errorf("%q left its turn: %+v", prompt, m)
				}
			}
		})
	}
}

// An outage while the agent answers a background task's notification, with
// no prompt of the user's in flight, sends none of them again: everything asked
// was answered. The task goes on where it was, and a follow-up it had not
// started on waits behind that.
func TestOutageWithNothingInFlightGoesOn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	if _, err := r.Send(sess.ID, "status?"); err != nil {
		t.Fatal(err)
	}
	<-p.prompts
	p.events <- agent.Event{Type: agent.EventText, Text: "Game A built."}
	p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	queued, _ := st.ListQueuedMessages(sess.ID)
	if len(queued) != 2 || queued[0].Prompt != store.ResumePrompt || queued[0].RetryAt == 0 || queued[1].Prompt != "status?" {
		t.Fatalf("queue = %+v", queued)
	}
	if got, _ := st.GetSession(sess.ID); got.Status != store.StatusWaiting {
		t.Fatalf("session status = %q", got.Status)
	}
}

func mustMessages(t *testing.T, st *store.Store, sessionID string) []store.Message {
	t.Helper()
	messages, err := st.ListMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return messages
}

// A prompt the closing turn refuses leaves no trace of the attempt: Send now
// then starts it as a turn of its own, from its queue row.
func TestRefusedSendNowStartsTheNextTurn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	queued, err := r.Enqueue(sess.ID, "deploy when ready")
	if err != nil {
		t.Fatal(err)
	}
	p.refuse.Store(true)
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(p.events)
	}()
	if joined, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse); err != nil || joined != nil {
		t.Fatalf("joined %+v, err %v", joined, err)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) && p.runs.Load() == 2 }, "the prompt's own turn")
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "its turn to end")
	var got []string
	for _, m := range mustMessages(t, st, sess.ID) {
		got = append(got, fmt.Sprintf("%s:%v", m.Content, m.TurnID != 0))
	}
	if fmt.Sprint(got) != fmt.Sprint([]string{"build:true", "deploy when ready:true"}) {
		t.Fatalf("messages = %q", got)
	}
}

// A prompt that reaches a turn just as it stops taking prompts waits for that
// turn to end and starts the next one.
func TestPromptMissingTheOpenTurnStartsTheNext(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	first, err := r.Send(sess.ID, "build")
	if err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	p.refuse.Store(true)
	go close(p.events)

	next, err := r.Send(sess.ID, "and now?")
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == first.ID {
		t.Fatal("the prompt joined a turn that had stopped taking prompts")
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the second turn to end")
	if turns, _ := st.ListTurns(sess.ID); len(turns) != 2 {
		t.Fatalf("turns = %d, want 2", len(turns))
	}
}

// Force send on a turn that takes prompts hands the queued prompt to it
// instead of cancelling it, which would kill its background tasks.
func TestForceQueuedJoinsAnOpenTurn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	queued, err := r.Enqueue(sess.ID, "deploy when ready")
	if err != nil || len(queued) != 1 {
		t.Fatalf("queued %+v, err %v", queued, err)
	}
	if joined, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse); err != nil || joined == nil {
		t.Fatalf("joined %v, err %v", joined, err)
	}
	if got := <-p.prompts; got != "deploy when ready" {
		t.Fatalf("provider was handed %q", got)
	}
	if p.ctx.Err() != nil {
		t.Fatal("force send cancelled a turn that takes prompts")
	}
	if left, _ := st.ListQueuedMessages(sess.ID); len(left) != 0 {
		t.Fatalf("still queued: %+v", left)
	}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
}

// endReplyWithoutFollowUp ends the open turn's reply with no way to take
// prompts, as Claude Code does once its stdin is closed, and returns once the
// runner has handled it: each send waits for the one before it to be taken.
func endReplyWithoutFollowUp(p *openProvider) {
	p.events <- agent.Event{Type: agent.EventDone}
	p.events <- agent.Event{Type: agent.EventUsage}
	p.events <- agent.Event{Type: agent.EventUsage}
}

// stopped closes the open turn's events once Force send has stopped it, as
// the process exiting would, and says when that was.
func stopped(p *openProvider) <-chan time.Time {
	at := make(chan time.Time, 1)
	go func() {
		for p.ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		at <- time.Now()
		close(p.events)
	}()
	return at
}

// A turn whose last reply is out is ending by itself and Force send lets it.
// One that keeps going — the CLI found more work after its input closed — is
// stopped once forceGrace runs out, and the prompt starts.
func TestForceQueuedStopsATurnThatKeepsGoing(t *testing.T) {
	defer func(old time.Duration) { forceGrace = old }(forceGrace)
	forceGrace = 150 * time.Millisecond
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	endReplyWithoutFollowUp(p)
	queued, err := r.Enqueue(sess.ID, "deploy when ready")
	if err != nil {
		t.Fatal(err)
	}
	at := stopped(p)
	start := time.Now()
	if joined, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse); err != nil || joined != nil {
		t.Fatalf("joined %+v, err %v", joined, err)
	}
	if waited := (<-at).Sub(start); waited < forceGrace {
		t.Fatalf("stopped after %v, before the %v grace", waited, forceGrace)
	}
	if p.runs.Load() != 2 {
		t.Fatalf("runs = %d, want the prompt's own turn", p.runs.Load())
	}
	if left, _ := st.ListQueuedMessages(sess.ID); len(left) != 0 {
		t.Fatalf("still queued: %+v", left)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the prompt's turn to end")
}

// Force send asked again for a prompt already waiting on its turn stops that
// turn at once, rather than saying a forced prompt is pending.
func TestForceQueuedAgainStopsTheTurn(t *testing.T) {
	defer func(old time.Duration) { forceGrace = old }(forceGrace)
	forceGrace = time.Hour
	p := newOpenProvider()
	r, _, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	endReplyWithoutFollowUp(p)
	queued, err := r.Enqueue(sess.ID, "deploy when ready")
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() {
		_, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse)
		first <- err
	}()
	waitFor(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		_, pending := r.forced[sess.ID]
		return pending
	}, "the first Force send to wait on the turn")
	at := stopped(p)
	if joined, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse); err != nil || joined != nil {
		t.Fatalf("again: joined %+v, err %v", joined, err)
	}
	<-at
	if err := <-first; err != nil {
		t.Fatalf("first Force send: %v", err)
	}
	waitFor(t, func() bool { return p.runs.Load() == 2 && !r.Running(sess.ID) }, "the prompt's turn")
}

// The project's task rows hear when a turn's background work changes, and
// only then.
func TestProjectHearsBackgroundWork(t *testing.T) {
	p := newOpenProvider()
	r, _, sess := setup(t, p)
	events, unsubscribe := r.Hub().Subscribe(ProjectTopic(sess.ProjectID))
	defer unsubscribe()
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	next := func() Event {
		t.Helper()
		for {
			select {
			case ev := <-events:
				if ev.Event.Type == EventSessionBackground {
					return ev
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no session_background event")
			}
		}
	}
	task := agent.BackgroundTask{ID: "b1", Kind: "shell", Status: "running"}
	p.events <- agent.BackgroundEvent(task)
	if ev := next(); ev.BackgroundTasks != 1 || ev.AcceptsPrompts {
		t.Fatalf("task started: %+v", ev)
	}
	p.events <- agent.BackgroundEvent(task) // unchanged: not repeated
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	if ev := next(); ev.BackgroundTasks != 1 || !ev.AcceptsPrompts {
		t.Fatalf("reply ended: %+v", ev)
	}
	if running, accepts := r.BackgroundWork(sess.ID); running != 1 || !accepts {
		t.Fatalf("BackgroundWork = %d, %v", running, accepts)
	}
	task.Status = "completed"
	p.events <- agent.BackgroundEvent(task)
	if ev := next(); ev.BackgroundTasks != 0 || !ev.AcceptsPrompts {
		t.Fatalf("task ended: %+v", ev)
	}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
}

// Two Send nows on one queued prompt — two windows, a retry — hand it to the
// turn once: the row is taken under the turn's lock, and the second finds it
// gone.
func TestSendNowTwiceHandsThePromptOverOnce(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openOn(t, p, r, sess.ID)
	queued, err := r.Enqueue(sess.ID, "deploy")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := r.ForceQueued(sess.ID, queued[0].ID, Refuse)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	var failed []error
	for err := range errs {
		if err != nil {
			failed = append(failed, err)
		}
	}
	if len(failed) != 1 || !errors.Is(failed[0], store.ErrNotFound) {
		t.Fatalf("errors = %v, want one not found", failed)
	}
	got := 0
	for done := false; !done; {
		select {
		case <-p.prompts:
			got++
		case <-time.After(200 * time.Millisecond):
			done = true
		}
	}
	stored := 0
	for _, m := range mustMessages(t, st, sess.ID) {
		if m.Content == "deploy" {
			stored++
		}
	}
	if got != 1 || stored != 1 {
		t.Fatalf("provider handed %d copies, %d messages stored; want 1 and 1", got, stored)
	}
	if left, _ := st.ListQueuedMessages(sess.ID); len(left) != 0 {
		t.Fatalf("still queued: %+v", left)
	}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
}

// A prompt sent just after the turn's last reply, while the turn winds down,
// waits for it to end and starts the next turn. One sent while the agent is
// still replying is refused at once, as before.
func TestSendJustAfterTheLastReplyStartsTheNext(t *testing.T) {
	p := newOpenProvider()
	r, _, sess := setup(t, p)
	first, err := r.Send(sess.ID, "build")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Send(sess.ID, "now?"); !errors.Is(err, ErrBusy) {
		t.Fatalf("sent while the agent replies: %v", err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	p.events <- agent.Event{Type: agent.EventDone}
	waitFor(t, func() bool { return !r.AcceptsPrompts(sess.ID) }, "the turn to stop taking prompts")
	go func() {
		time.Sleep(300 * time.Millisecond)
		close(p.events)
	}()
	next, err := r.Send(sess.ID, "late")
	if err != nil || next.ID == first.ID {
		t.Fatalf("late prompt: turn %+v, err %v", next, err)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the next turn to end")
}

// A reply that fails while background tasks keep the turn open is that
// reply's failure, not the turn's. The follow-up it interrupted is left as
// never processed, for the user to send again; its error row stays; and the
// turn ends as its last reply does, retrying nothing.
func TestFailedReplyInATurnThatGoesOn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	if _, err := r.Send(sess.ID, "status?"); err != nil {
		t.Fatal(err)
	}
	<-p.prompts
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventError, Text: "boom"}
	// Tasks still run: the failed reply's done keeps the turn open.
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool {
		m, err := st.GetMessage(lastUser(t, st, sess.ID, "status?").ID)
		return err == nil && m.TurnID == 0
	}, "the interrupted follow-up to be left unprocessed")
	if _, err := r.Send(sess.ID, "status again?"); err != nil {
		t.Fatal(err)
	}
	<-p.prompts
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventText, Text: "All good, build done."}
	p.events <- agent.Event{Type: agent.EventDone, Usage: &agent.Usage{OutputTokens: 10}}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")

	queued, _ := st.ListQueuedMessages(sess.ID)
	got, _ := st.GetSession(sess.ID)
	turns, _ := st.ListTurns(sess.ID)
	if len(queued) != 0 || got.Status != store.StatusIdle || len(turns) != 1 || turns[0].Status != "ok" {
		t.Fatalf("queue %+v, session %s, turns %+v", queued, got.Status, turns)
	}
	var order []string
	for _, m := range mustMessages(t, st, sess.ID) {
		order = append(order, fmt.Sprintf("%s:%v", m.Role, m.TurnID != 0))
	}
	want := "[user:true assistant:true user:false error:true user:true assistant:true]"
	if fmt.Sprint(order) != want {
		t.Fatalf("messages = %v, want %s", order, want)
	}
}

// Every prompt a failed reply was answering is left unprocessed, and an open
// window hears of each.
func TestFailedReplyLeavesEveryPromptItAnsweredUnprocessed(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	events, cancel := r.Hub().Subscribe(sess.ID)
	defer cancel()
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	for _, prompt := range []string{"two", "three"} {
		if _, err := r.Send(sess.ID, prompt); err != nil {
			t.Fatal(err)
		}
		<-p.prompts
	}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventError, Text: "boom"}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()} // tasks still run
	p.events <- agent.Event{Type: agent.EventText, Text: "All good, build done."}
	p.events <- agent.Event{Type: agent.EventDone}
	close(p.events)

	var told []string
	for ev := range events {
		if ev.Event.Type != agent.EventDone {
			continue
		}
		if ev.Stats != nil {
			break
		}
		if ev.Message != nil {
			told = append(told, fmt.Sprintf("%s:%v:%v", ev.Message.Content, ev.Message.TurnID, ev.AcceptsPrompts))
		}
	}
	if want := "[two:0:true three:0:true]"; fmt.Sprint(told) != want {
		t.Errorf("done events carried %v, want %s", told, want)
	}
	for _, prompt := range []string{"two", "three"} {
		if m := lastUser(t, st, sess.ID, prompt); m.TurnID != 0 {
			t.Errorf("%q still reads as answered: %+v", prompt, m)
		}
	}
	if queued, _ := st.ListQueuedMessages(sess.ID); len(queued) != 0 {
		t.Errorf("queue = %+v", queued)
	}
}

// The same holds for a reply to a background task's notification, with no
// prompt of the user's in flight: the turn goes on and ends fine.
func TestFailedNotificationReplyInATurnThatGoesOn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	p.events <- agent.Event{Type: agent.EventError, Text: capacityFailure}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	p.events <- agent.Event{Type: agent.EventText, Text: "Game A built."}
	p.events <- agent.Event{Type: agent.EventDone, Usage: &agent.Usage{OutputTokens: 10}}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	queued, _ := st.ListQueuedMessages(sess.ID)
	got, _ := st.GetSession(sess.ID)
	turns, _ := st.ListTurns(sess.ID)
	if len(queued) != 0 || got.Status != store.StatusIdle || len(turns) != 1 || turns[0].Status != "ok" {
		t.Fatalf("queue %+v, session %s, turns %+v", queued, got.Status, turns)
	}
}

func lastUser(t *testing.T, st *store.Store, sessionID, content string) store.Message {
	t.Helper()
	messages := mustMessages(t, st, sessionID)
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == store.RoleUser && messages[i].Content == content {
			return messages[i]
		}
	}
	t.Fatalf("no prompt %q in %+v", content, messages)
	return store.Message{}
}

// Send now hands over the queued prompt as it stands when the turn takes it,
// read under the turn's lock, and stores what it handed over: an edit made in
// another window after the request read the row is what goes, not the text
// the request first saw.
func TestSendNowHandsOverTheRowAsItStands(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openOn(t, p, r, sess.ID)
	queued, err := r.Enqueue(sess.ID, "deploy game A")
	if err != nil {
		t.Fatal(err)
	}
	seen := queued[0]
	if err := st.SetQueuedMessage(seen.ID, "deploy game B", seen.Provider, seen.AccountID, seen.Model, seen.Effort); err != nil {
		t.Fatal(err)
	}
	_, joined, _, err := r.followUp(seen, 0, false)
	if err != nil || joined == nil || joined.Content != "deploy game B" {
		t.Fatalf("joined %+v, err %v", joined, err)
	}
	if got := <-p.prompts; got != "deploy game B" {
		t.Fatalf("provider was handed %q", got)
	}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
}

// A turn whose provider refuses a follow-up is not always a turn that is
// ending. Claude Code closes its stdin at a reply that leaves no background
// task running, and the CLI then keeps working all the same -- a task started
// as that reply ended, or a late notification, wakes the agent again. The turn
// runs on for as long as that work does, and every prompt written to it fails.
// The user's prompt must survive that: it waits in the queue for the turn to
// end. Observed on 2026-11-11, where it was dropped instead.
func TestPromptRefusedByATurnThatGoesOnIsKept(t *testing.T) {
	defer func(d time.Duration) { forceWait = d }(forceWait)
	forceWait = 200 * time.Millisecond
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")

	// Stdin is closed, but the turn goes on: its background work still runs.
	p.refuse.Store(true)
	defer close(p.events)

	done := make(chan error, 1)
	go func() { _, err := r.Send(sess.ID, "status?"); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Logf("Send reported %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Send is still waiting on a turn that is not ending")
	}
	if !r.Running(sess.ID) {
		t.Fatal("the turn ended; this test is about one that does not")
	}
	// The prompt is somewhere the user can still see it: waiting in the
	// queue, or stored in the transcript as one the agent never processed.
	queued, err := st.ListQueuedMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range queued {
		if q.Prompt == "status?" {
			return
		}
	}
	for _, m := range mustMessages(t, st, sess.ID) {
		if m.Content == "status?" {
			return
		}
	}
	t.Fatalf("the prompt was dropped: queue=%d, messages=%q", len(queued), roles(t, st, sess.ID))
}

// A prompt sent after one the turn refused is kept like it, not refused as
// busy: the turn's input is closed for both.
func TestPromptAfterARefusedOneIsKeptToo(t *testing.T) {
	defer func(d time.Duration) { forceWait = d }(forceWait)
	forceWait = 50 * time.Millisecond
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
	p.refuse.Store(true)
	defer close(p.events)
	for _, prompt := range []string{"A", "B"} {
		if _, err := r.Send(sess.ID, prompt); !errors.Is(err, ErrPromptKept) {
			t.Fatalf("Send %s = %v, want ErrPromptKept", prompt, err)
		}
	}
	queued, err := st.ListQueuedMessages(sess.ID)
	if err != nil || len(queued) != 2 || queued[0].Prompt != "A" || queued[1].Prompt != "B" {
		t.Fatalf("queue = %+v, err %v; want A then B", queued, err)
	}
}

// A prompt kept by keepRefused must not wait behind the project's ordering:
// it already missed the turn it was meant for once, and a paused queue or
// another busy session in the project could otherwise hold it indefinitely.
// It runs as soon as its own turn ends, the same way a forced prompt does.
func TestKeptPromptRunsWhenItsTurnEndsEvenWithTheQueuePaused(t *testing.T) {
	defer func(d time.Duration) { forceWait = d }(forceWait)
	forceWait = 200 * time.Millisecond
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp()}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")

	// Nothing should be able to dispatch this prompt through the ordinary
	// queue: it is paused, so only the forced path can run it.
	if err := r.SetProjectQueuePaused(sess.ProjectID, true); err != nil {
		t.Fatal(err)
	}

	// Stdin is closed, but the turn goes on: its background work still runs.
	p.refuse.Store(true)

	done := make(chan error, 1)
	go func() { _, err := r.Send(sess.ID, "status?"); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrPromptKept) {
			t.Fatalf("Send returned %v, want ErrPromptKept", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Send is still waiting on a turn that is not ending")
	}
	if !r.Running(sess.ID) {
		t.Fatal("the turn ended; this test is about one that does not")
	}
	queued, err := st.ListQueuedMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0].Prompt != "status?" {
		t.Fatalf("queued = %+v, want the kept prompt alone", queued)
	}

	// The turn ends; the kept prompt must run despite the paused queue.
	close(p.events)
	waitFor(t, func() bool {
		for _, m := range mustMessages(t, st, sess.ID) {
			if m.Content == "status?" && m.TurnID != 0 {
				return true
			}
		}
		return false
	}, "the kept prompt to run once the turn ended")

	waitFor(t, func() bool {
		q, _ := st.ListQueuedMessages(sess.ID)
		return len(q) == 0
	}, "the kept prompt's row to go")
}

// keepOne leaves prompt waiting as the session's forced prompt, behind a turn
// that refuses prompts and goes on.
func keepOne(t *testing.T, p *openProvider, r *Runner, sessionID, prompt string) {
	t.Helper()
	defer func(d time.Duration) { forceWait = d }(forceWait)
	forceWait = 50 * time.Millisecond
	if _, err := r.Send(sessionID, "build"); err != nil {
		t.Fatal(err)
	}
	// The last reply closed stdin, but the CLI goes on.
	p.events <- agent.Event{Type: agent.EventDone}
	p.events <- agent.Event{Type: agent.EventText, Text: "more"}
	p.events <- agent.Event{Type: agent.EventText, Text: " work"}
	if _, err := r.Send(sessionID, prompt); !errors.Is(err, ErrPromptKept) {
		t.Fatalf("Send = %v, want ErrPromptKept", err)
	}
}

// A prompt kept first runs first: one sent while the turn winds down must not
// start ahead of it.
func TestKeptPromptRunsBeforeALaterOne(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	keepOne(t, p, r, sess.ID, "A")
	if err := r.SetProjectQueuePaused(sess.ProjectID, true); err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() { _, err := r.Send(sess.ID, "B"); sent <- err }()
	time.Sleep(50 * time.Millisecond) // B waits for the turn to end
	// A needs this lock to start, so without the fix B always wins.
	lock := r.dispatchLock(sess.ProjectID)
	lock.Lock()
	close(p.events)
	time.Sleep(200 * time.Millisecond)
	lock.Unlock()
	if err := <-sent; err != nil && !errors.Is(err, ErrPromptKept) {
		t.Fatal(err)
	}
	ran := func() (out []string) {
		for _, m := range mustMessages(t, st, sess.ID) {
			if m.Role == store.RoleUser && m.TurnID != 0 {
				out = append(out, m.Content)
			}
		}
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(ran()) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ran(); len(got) != 3 || got[1] != "A" || got[2] != "B" {
		t.Fatalf("ran %q, want build, A, B", got)
	}
}

// gatedProvider's later turns last until the test ends each one.
type gatedProvider struct {
	*openProvider
	end chan struct{}
}

func (p *gatedProvider) Run(ctx context.Context, req agent.TurnRequest) (<-chan agent.Event, error) {
	if p.runs.Load() == 0 {
		return p.openProvider.Run(ctx, req)
	}
	out := make(chan agent.Event, 1)
	go func() {
		defer close(out)
		<-p.end
		out <- agent.Event{Type: agent.EventDone}
	}()
	return out, nil
}

// Nor may the later prompt leave it behind in a paused queue, where nothing
// would run it.
func TestKeptPromptIsNotStranded(t *testing.T) {
	p := newOpenProvider()
	g := &gatedProvider{p, make(chan struct{})}
	r, st, sess := setup(t, g)
	keepOne(t, p, r, sess.ID, "A")
	if err := r.SetProjectQueuePaused(sess.ProjectID, true); err != nil {
		t.Fatal(err)
	}
	sent := make(chan struct{})
	go func() { r.Send(sess.ID, "B"); close(sent) }()
	time.Sleep(30 * time.Millisecond)
	lock := r.dispatchLock(sess.ProjectID)
	lock.Lock()
	close(p.events)
	time.Sleep(60 * time.Millisecond)
	lock.Unlock()
	<-sent
	time.Sleep(60 * time.Millisecond)
	for i := 0; i < 2; i++ {
		select {
		case g.end <- struct{}{}:
		case <-time.After(300 * time.Millisecond):
		}
		time.Sleep(30 * time.Millisecond)
	}
	var order []string
	for _, m := range mustMessages(t, st, sess.ID) {
		if m.Role == store.RoleUser && m.TurnID != 0 {
			order = append(order, m.Content)
		}
	}
	q, _ := st.ListQueuedMessages(sess.ID)
	if len(order) != 3 || order[1] != "A" || order[2] != "B" || len(q) != 0 {
		t.Fatalf("ran %q with %d left in the queue, want build, A, B and 0", order, len(q))
	}
}

// send holds the transfer lock while it keeps a prompt. Waiting for the
// dispatch lock there can deadlock with a project move.
func TestKeepingAPromptDoesNotWaitForTheDispatchLock(t *testing.T) {
	p := newOpenProvider()
	r, _, sess := setup(t, p)
	keepOne(t, p, r, sess.ID, "A")
	defer close(p.events)
	defer func(d time.Duration) { forceWait = d }(forceWait)
	forceWait = 50 * time.Millisecond
	lock := r.dispatchLock(sess.ProjectID)
	lock.Lock()
	defer lock.Unlock()
	sent := make(chan error, 1)
	go func() { _, err := r.Send(sess.ID, "B"); sent <- err }()
	select {
	case err := <-sent:
		if !errors.Is(err, ErrPromptKept) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Send holds the transfer lock while it waits for the dispatch lock")
	}
}

// A resumed turn answers old notifications first. What those replies did, and
// the tokens they cost, is not work on the turn's own prompt: an outage right
// after the agent starts on it puts the prompt back as it was. The turn stays,
// for what the replies did. Work on the prompt itself makes it "go on".
func TestOutageAfterANotificationReplyRequeuesThePrompt(t *testing.T) {
	for name, tc := range map[string]struct {
		text   string
		tokens int64 // the turn's total when the failed reply ends
		want   string
	}{
		"nothing done": {"", 10, "build:true"},
		"prose":        {"Building.", 10, "go on:true"},
		"tokens only":  {"", 15, "go on:true"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newOpenProvider()
			r, st, sess := setup(t, p)
			if _, err := r.Send(sess.ID, "build"); err != nil {
				t.Fatal(err)
			}
			p.events <- agent.Event{Type: agent.EventText, Text: "noted"}
			p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
			p.events <- agent.Event{Type: agent.EventPromptTaken}
			if tc.text != "" {
				p.events <- agent.Event{Type: agent.EventText, Text: tc.text}
			}
			p.events <- agent.Event{Type: agent.EventError, Text: "API Error: 529 overloaded"}
			p.events <- agent.Event{Type: agent.EventDone, Usage: &agent.Usage{OutputTokens: tc.tokens}}
			close(p.events)
			waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
			got, _ := st.GetSession(sess.ID)
			if queue := queueOrder(t, st, sess.ID); queue != tc.want || got.Status != store.StatusWaiting {
				t.Fatalf("queue %s, status %s; want %s", queue, got.Status, tc.want)
			}
			if log := roles(t, st, sess.ID); len(log) < 2 || log[1] != "assistant:noted" {
				t.Fatalf("transcript = %q", log)
			}
		})
	}
}
