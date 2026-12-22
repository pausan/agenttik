package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

// sessionLimit is what Claude Code says when the 5-hour allowance is spent.
func sessionLimit(reset time.Time) string {
	return "You've hit your 5-hour limit · resets " + reset.UTC().Format("3:04pm") + " (UTC)"
}

func waiting(t *testing.T, st *store.Store, sessionID string) []store.QueuedMessage {
	t.Helper()
	queued, err := st.ListQueuedMessages(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return queued
}

// expire makes a held prompt due, as waiting out its clock would.
func expire(t *testing.T, st *store.Store, q store.QueuedMessage) {
	t.Helper()
	q.RetryCount--
	if _, err := st.RequeueMessage(q, time.Now().Add(-time.Second).UnixMilli(), q.RetryError); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveQueuedMessage(q.ID); err != nil {
		t.Fatal(err)
	}
}

// openTurnOn starts a turn whose first reply left background tasks running.
func openTurnOn(t *testing.T, p *openProvider, r *Runner, sess *store.Session) {
	t.Helper()
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	p.events <- agent.Event{Type: agent.EventText, Text: "Build started."}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return r.AcceptsPrompts(sess.ID) }, "the turn to take prompts")
}

// failReply is a reply to a task's notification that fails, turn still open.
func failReply(t *testing.T, p *openProvider, st *store.Store, sess *store.Session, failure string) store.QueuedMessage {
	t.Helper()
	p.events <- agent.Event{Type: agent.EventError, Text: failure}
	p.events <- agent.Event{Type: agent.EventDone, FollowUp: p.followUp(), Usage: &agent.Usage{OutputTokens: 10}}
	waitFor(t, func() bool { return len(waiting(t, st, sess.ID)) == 1 }, "the task to wait")
	return waiting(t, st, sess.ID)[0]
}

// A turn cut short by the 5-hour limit goes on by itself a minute after the
// reset, with "go on" rather than the prompt it had been working on. The exit
// code the CLI ends with does not hide why it failed.
func TestSessionLimitGoesOnAfterTheReset(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Truncate(time.Minute)
	fp := &fakeProvider{script: []agent.Event{
		{Type: agent.EventText, Text: "Half done."},
		{Type: agent.EventError, Text: sessionLimit(reset)},
		{Type: agent.EventDone, Usage: &agent.Usage{OutputTokens: 5}},
		{Type: agent.EventError, Text: "exit status 1"},
	}}
	r, st, sess := setup(t, fp)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	queued := waiting(t, st, sess.ID)
	if len(queued) != 1 || queued[0].Prompt != store.ResumePrompt || queued[0].RetryAt != reset.Add(time.Minute).UnixMilli() {
		t.Fatalf("queue = %+v, want go on at %v", queued, reset.Add(time.Minute))
	}
	if got, _ := st.GetSession(sess.ID); got.Status != store.StatusWaiting {
		t.Fatalf("session status = %q", got.Status)
	}

	fp.script = []agent.Event{{Type: agent.EventText, Text: "All done."}, {Type: agent.EventDone}}
	expire(t, st, queued[0])
	r.retryDue(sess.ProjectID)
	waitFor(t, func() bool { return !r.Running(sess.ID) && len(waiting(t, st, sess.ID)) == 0 }, "the task to go on")
	want := "user:build assistant:Half done. error:" + sessionLimit(reset) + " user:go on assistant:All done."
	if got := strings.Join(roles(t, st, sess.ID), " "); got != want {
		t.Fatalf("transcript = %s\nwant %s", got, want)
	}
	if got, _ := st.GetSession(sess.ID); got.Status != store.StatusIdle {
		t.Fatalf("session status = %q", got.Status)
	}
}

// Everything else stops the task, a spent weekly allowance included.
func TestOtherFailuresStop(t *testing.T) {
	for _, failure := range []string{
		"You've hit your weekly limit · resets 4pm (UTC)",
		"Your workspace is out of credits. Add credits to continue.",
		"boom",
	} {
		t.Run(failure, func(t *testing.T) {
			r, st, sess := setup(t, &fakeProvider{script: []agent.Event{
				{Type: agent.EventText, Text: "Half done."}, {Type: agent.EventError, Text: failure}, {Type: agent.EventDone}}})
			if _, err := r.Send(sess.ID, "build"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
			got, _ := st.GetSession(sess.ID)
			if queued := waiting(t, st, sess.ID); len(queued) != 0 || got.Status != store.StatusError {
				t.Fatalf("queue %+v, session %s", queued, got.Status)
			}
		})
	}
}

type meteredProvider struct {
	fakeProvider
	limits []agent.RateLimit
}

func (p *meteredProvider) SubscriptionLimits(context.Context, string) ([]agent.RateLimit, error) {
	return p.limits, nil
}

// Codex does not say which allowance is spent, so its own reading decides.
func TestUnnamedLimitAsksTheSubscription(t *testing.T) {
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	for name, tc := range map[string]struct {
		session, weekly float64
		held            bool
	}{"session": {100, 50, true}, "weekly": {30, 100, false}} {
		t.Run(name, func(t *testing.T) {
			p := &meteredProvider{limits: []agent.RateLimit{{LimitID: "codex",
				Primary:   &agent.RateLimitWindow{UsedPercent: tc.session, WindowDurationMins: 300, ResetsAt: reset.Unix()},
				Secondary: &agent.RateLimitWindow{UsedPercent: tc.weekly, WindowDurationMins: 10080, ResetsAt: reset.Unix()}}}}
			p.script = []agent.Event{{Type: agent.EventText, Text: "Half done."},
				{Type: agent.EventError, Text: "You’ve hit your usage limit. Try again at " + reset.Format("3:04 PM") + "."}}
			r, st, sess := setup(t, p)
			if _, err := r.Send(sess.ID, "build"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
			queued := waiting(t, st, sess.ID)
			if (len(queued) == 1) != tc.held {
				t.Fatalf("queue = %+v", queued)
			}
			if tc.held && queued[0].RetryAt != reset.Add(time.Minute).UnixMilli() {
				t.Fatalf("retry at %v, want a minute after %v", time.UnixMilli(queued[0].RetryAt), reset)
			}
		})
	}
}

// The limit is reached while background tasks keep the turn open: once it
// resets, the open turn is told to go on. Attempts that got nowhere leave
// nothing behind.
func TestOpenTurnIsToldToGoOn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	first := failReply(t, p, st, sess, "connection refused")
	if first.Prompt != store.ResumePrompt || first.RetryCount != 1 {
		t.Fatalf("held = %+v", first)
	}

	expire(t, st, first)
	r.retryDue(sess.ProjectID)
	if got := <-p.prompts; got != store.ResumePrompt {
		t.Fatalf("handed over %q", got)
	}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	second := failReply(t, p, st, sess, "connection refused")
	if second.RetryCount != 2 {
		t.Fatalf("held again = %+v", second)
	}
	want := "user:build assistant:Build started. error:connection refused"
	if got := strings.Join(roles(t, st, sess.ID), " "); got != want {
		t.Fatalf("transcript = %s\nwant %s", got, want)
	}

	expire(t, st, second)
	r.retryDue(sess.ProjectID)
	<-p.prompts
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventText, Text: "All done."}
	p.events <- agent.Event{Type: agent.EventDone, Usage: &agent.Usage{OutputTokens: 10}}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	if got := strings.Join(roles(t, st, sess.ID), " "); got != want+" user:go on assistant:All done." {
		t.Fatalf("transcript = %s", got)
	}
	if got, _ := st.GetSession(sess.ID); got.Status != store.StatusIdle || len(waiting(t, st, sess.ID)) != 0 {
		t.Fatalf("session = %+v", got)
	}
}

// Prompts answered together when an outage fails their reply stay in a turn
// that stays open: one "go on" picks them all up. When it fails again beside a
// prompt of the user's, only the "go on" leaves the transcript.
func TestOpenTurnGoesOnForPromptsAnsweredTogether(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	send := func(prompt string) {
		t.Helper()
		if _, err := r.Send(sess.ID, prompt); err != nil {
			t.Fatal(err)
		}
		<-p.prompts
	}
	send("two")
	send("three")
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	first := failReply(t, p, st, sess, "connection refused")
	if first.Prompt != store.ResumePrompt || first.RetryCount != 1 {
		t.Fatalf("held = %+v", first)
	}

	expire(t, st, first)
	r.retryDue(sess.ProjectID)
	<-p.prompts
	send("four")
	p.events <- agent.Event{Type: agent.EventFollowUp}
	p.events <- agent.Event{Type: agent.EventFollowUp}
	second := failReply(t, p, st, sess, "connection reset")
	if second.Prompt != store.ResumePrompt || second.RetryCount != 2 {
		t.Fatalf("held again = %+v", second)
	}
	want := "user:build assistant:Build started. user:two user:three error:connection refused user:four error:connection reset"
	if got := strings.Join(roles(t, st, sess.ID), " "); got != want {
		t.Fatalf("transcript = %s\nwant %s", got, want)
	}
	for _, m := range mustMessages(t, st, sess.ID) {
		if m.TurnID == 0 {
			t.Errorf("left unprocessed: %+v", m)
		}
	}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
}

// A "go on" the open turn refuses, its input just closed, stays in the queue
// and starts the next turn, once.
func TestRefusedResumeStartsTheNextTurn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	held := failReply(t, p, st, sess, "connection refused")
	p.refuse.Store(true)
	if _, joined, ending, err := r.followUp(held, 0, false); joined != nil || ending == nil || err != nil {
		t.Fatalf("joined %+v, ending %v, err %v", joined, ending, err)
	}
	p.events <- agent.Event{Type: agent.EventError, Text: "exit status 1"}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	if queued := waiting(t, st, sess.ID); len(queued) != 1 || queued[0].ID != held.ID {
		t.Fatalf("queue = %+v", queued)
	}
	expire(t, st, held)
	r.retryDue(sess.ProjectID)
	waitFor(t, func() bool {
		return p.runs.Load() == 2 && !r.Running(sess.ID) && len(waiting(t, st, sess.ID)) == 0
	}, "the task to go on")
	want := "user:build assistant:Build started. error:connection refused user:go on"
	if got := strings.Join(roles(t, st, sess.ID), " "); got != want {
		t.Fatalf("transcript = %s\nwant %s", got, want)
	}
}

// Refusing a prompt is not the turn's last reply being out: an outage after it
// still leaves work to go on with.
func TestOutageAfterARefusedPromptGoesOn(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	queued, err := r.Enqueue(sess.ID, "later")
	if err != nil {
		t.Fatal(err)
	}
	p.refuse.Store(true)
	if _, joined, ending, err := r.followUp(queued[0], 0, false); joined != nil || ending == nil || err != nil {
		t.Fatalf("joined %+v, ending %v, err %v", joined, ending, err)
	}
	p.events <- agent.Event{Type: agent.EventError, Text: "connection refused"}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	if queue := queueOrder(t, st, sess.ID); queue != "go on:true later:false" {
		t.Fatalf("queue = %s", queue)
	}
}

// A turn that ends before the provider is back leaves the task waiting, and
// the exit code of its CLI does not change that.
func TestOpenTurnEndingLeavesTheTaskWaiting(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	held := failReply(t, p, st, sess, sessionLimit(time.Now().Add(time.Hour)))
	// A background subagent can work on a little longer.
	p.events <- agent.Event{Type: agent.EventToolUse, Tool: &agent.ToolEvent{ID: "t1", Name: "Read", Input: "a.go", Subagent: true}}
	p.events <- agent.Event{Type: agent.EventError, Text: "exit status 1"}
	close(p.events)
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	got, _ := st.GetSession(sess.ID)
	if queued := waiting(t, st, sess.ID); len(queued) != 1 || queued[0].ID != held.ID || got.Status != store.StatusWaiting {
		t.Fatalf("queue %+v, session %s", queued, got.Status)
	}
	expire(t, st, held)
	r.retryDue(sess.ProjectID)
	waitFor(t, func() bool { return p.runs.Load() == 2 && !r.Running(sess.ID) }, "the task to go on")
	if last := lastMessage(t, st, sess.ID); last.Content != store.ResumePrompt || last.TurnID == 0 {
		t.Fatalf("last message = %+v", last)
	}
}

// Stop drops the "go on" instead of leaving it in the transcript as a prompt
// of the user's, whether the turn is still open or has ended.
func TestStopDropsTheResume(t *testing.T) {
	for _, ended := range []bool{false, true} {
		p := newOpenProvider()
		r, st, sess := setup(t, p)
		openTurnOn(t, p, r, sess)
		failReply(t, p, st, sess, "connection refused")
		if ended {
			close(p.events)
			waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
		}
		if err := r.Stop(sess.ID); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to stop")
		if queued := waiting(t, st, sess.ID); len(queued) != 0 {
			t.Fatalf("queue = %+v", queued)
		}
		if got, _ := st.GetSession(sess.ID); got.Status != store.StatusIdle {
			t.Fatalf("session status = %q", got.Status)
		}
		if got := lastMessage(t, st, sess.ID); got.Role != store.RoleError {
			t.Fatalf("last message = %+v", got)
		}
	}
}

// A failure already in when the user stops the turn does not start it again.
func TestStopWinsOverAnOutage(t *testing.T) {
	fp := &fakeProvider{gate: make(chan struct{}), script: []agent.Event{
		{Type: agent.EventText, Text: "Half done."}, {Type: agent.EventError, Text: "connection refused"}}}
	r, st, sess := setup(t, fp)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(roles(t, st, sess.ID)) == 3 }, "the failure")
	if err := r.Stop(sess.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to stop")
	if queued := waiting(t, st, sess.ID); len(queued) != 0 {
		t.Fatalf("queue = %+v", queued)
	}
}

// A prompt the user sends while the task waits takes the place of "go on".
func TestSendingReplacesTheResume(t *testing.T) {
	fp := &fakeProvider{script: []agent.Event{
		{Type: agent.EventText, Text: "Half done."}, {Type: agent.EventError, Text: "connection refused"}}}
	r, st, sess := setup(t, fp)
	if _, err := r.Send(sess.ID, "build"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the turn to end")
	if len(waiting(t, st, sess.ID)) != 1 {
		t.Fatal("the task does not wait")
	}
	fp.script = []agent.Event{{Type: agent.EventText, Text: "Sure."}, {Type: agent.EventDone}}
	if _, err := r.Send(sess.ID, "do this instead"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !r.Running(sess.ID) }, "the new turn to end")
	if queued := waiting(t, st, sess.ID); len(queued) != 0 {
		t.Fatalf("queue = %+v", queued)
	}
}

// Quitting the app is not Stop: a task waiting in an open turn still goes on
// after a restart.
func TestQuittingKeepsTheResume(t *testing.T) {
	p := newOpenProvider()
	r, st, sess := setup(t, p)
	openTurnOn(t, p, r, sess)
	failReply(t, p, st, sess, "connection refused")
	r.Shutdown()
	got, _ := st.GetSession(sess.ID)
	if queued := waiting(t, st, sess.ID); len(queued) != 1 || got.Status != store.StatusWaiting {
		t.Fatalf("queue %+v, session %s", queued, got.Status)
	}
}
