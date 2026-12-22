package runner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

const capacityFailure = "Selected model is at capacity. Please try a different model."

func TestRetryAt(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		retries int64
		kind    agent.OutageKind
		reset   time.Duration // 0 for none named
		want    time.Duration
	}{
		{"first outage", 0, agent.Unavailable, 0, time.Minute},
		{"repeated outage", 1, agent.Unavailable, 0, 2 * time.Minute},
		{"capped outage", 100, agent.Unavailable, 0, 15 * time.Minute},
		{"no connection", 0, agent.Unreachable, 0, time.Minute},
		{"still no connection", 100, agent.Unreachable, 0, time.Minute},
		{"first capacity refusal", 0, agent.AtCapacity, 0, 30 * time.Second},
		{"repeated capacity refusal", 100, agent.AtCapacity, 0, 30 * time.Second},
		{"allowance reset", 0, agent.SessionLimit, time.Hour, time.Hour + time.Minute},
		{"allowance reset gone by", 0, agent.SessionLimit, -time.Hour, time.Minute},
		{"allowance with no reset", 1, agent.SessionLimit, 0, 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reset time.Time
			if tc.reset != 0 {
				reset = now.Add(tc.reset)
			}
			if got := retryAt(now, reset, tc.retries, tc.kind); !got.Equal(now.Add(tc.want)) {
				t.Fatalf("retry in %v, want %v", got.Sub(now), tc.want)
			}
		})
	}
}

// capacityProvider refuses two attempts, then recovers on the same model.
type capacityProvider struct {
	fakeProvider
	requests  chan agent.TurnRequest
	remaining int
	startup   bool
	partial   bool
}

func (p *capacityProvider) Run(_ context.Context, req agent.TurnRequest) (<-chan agent.Event, error) {
	p.requests <- req
	fail := p.remaining > 0
	if fail {
		p.remaining--
		if p.startup {
			return nil, errors.New(capacityFailure)
		}
	}
	out := make(chan agent.Event, 4)
	out <- agent.Event{Type: agent.EventSessionStarted, ProviderSessionID: "provider-thread"}
	if fail {
		if p.partial {
			out <- agent.Event{Type: agent.EventText, Text: "work before capacity refusal"}
		}
		out <- agent.Event{Type: agent.EventError, Text: capacityFailure}
	} else {
		out <- agent.Event{Type: agent.EventText, Text: "resumed"}
		out <- agent.Event{Type: agent.EventDone}
	}
	close(out)
	return out, nil
}

func TestCapacityWaitAndRecovery(t *testing.T) {
	for _, mode := range []string{"startup", "stream", "partial"} {
		t.Run(mode, func(t *testing.T) {
			fp := &capacityProvider{requests: make(chan agent.TurnRequest, 4), remaining: 2,
				startup: mode == "startup", partial: mode == "partial"}
			r, st, sess := setup(t, fp)
			t.Cleanup(r.Shutdown)
			started := time.Now()
			sent := "original prompt"
			_, err := r.Send(sess.ID, "original prompt")
			if err != nil && !errors.Is(err, ErrProviderAway) {
				t.Fatal(err)
			}
			for attempt := int64(1); attempt <= 2; attempt++ {
				waitFor(t, func() bool { return !r.Running(sess.ID) }, "capacity refusal")
				// Join the completion's scheduler before changing its queue.
				r.schedule(sess.ProjectID)
				updated, err := st.GetSession(sess.ID)
				if err != nil || updated.Status != store.StatusWaiting {
					t.Fatalf("session = %+v, %v", updated, err)
				}
				queue, err := st.ListQueuedMessages(sess.ID)
				if err != nil || len(queue) == 0 {
					t.Fatalf("queue = %+v, %v", queue, err)
				}
				q := queue[0]
				// Expiring the persisted deadline below also counts as a requeue.
				held := sent
				if fp.partial {
					held = store.ResumePrompt
				}
				if q.Prompt != held || q.Model != sess.Model || q.Effort != sess.Effort ||
					q.RetryError != capacityFailure || q.RetryCount != 2*attempt-1 {
					t.Fatalf("held prompt = %+v", q)
				}
				if q.RetryAt < started.Add(30*time.Second).UnixMilli() ||
					q.RetryAt > time.Now().Add(30*time.Second).UnixMilli() {
					t.Fatalf("capacity deadline = %v", time.UnixMilli(q.RetryAt))
				}
				request := <-fp.requests
				if request.Prompt != sent || request.Model != sess.Model || request.Effort != sess.Effort {
					t.Fatalf("request = %+v", request)
				}
				sent = held
				if attempt == 1 {
					if _, err := r.Enqueue(sess.ID, "later prompt"); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case req := <-fp.requests:
					t.Fatalf("ran while waiting: %+v", req)
				default:
				}
				turns, err := st.ListTurns(sess.ID)
				if err != nil {
					t.Fatal(err)
				}
				wantTurns := 0
				if fp.partial {
					wantTurns = int(attempt)
				}
				if len(turns) != wantTurns {
					t.Fatalf("turns = %+v; want %d", turns, wantTurns)
				}
				// Simulate the persisted deadline becoming due, then invoke the
				// same scheduler used by the retry clock. No user send is needed.
				// The new row goes in first: with neither there, a scheduler
				// still running would start the later prompt.
				if _, err := st.RequeueMessage(q, time.Now().Add(-time.Second).UnixMilli(), capacityFailure); err != nil {
					t.Fatal(err)
				}
				if err := st.RemoveQueuedMessage(q.ID); err != nil {
					t.Fatal(err)
				}
				r.schedule(sess.ProjectID)
			}
			waitFor(t, func() bool {
				count, _ := st.QueueCount(sess.ID)
				return count == 0 && !r.Running(sess.ID)
			}, "recovered task and follow-up to finish")
			for _, prompt := range []string{sent, "later prompt"} {
				req := <-fp.requests
				if req.Prompt != prompt || req.Model != sess.Model {
					t.Fatalf("recovery request = %+v, want %q", req, prompt)
				}
				if !fp.startup && req.ProviderSessionID != "provider-thread" {
					t.Fatalf("lost provider conversation: %+v", req)
				}
			}
			updated, err := st.GetSession(sess.ID)
			if err != nil || updated.Status != store.StatusIdle {
				t.Fatalf("recovered session = %+v, %v", updated, err)
			}
			messages, err := st.ListMessages(sess.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, msg := range messages {
				if msg.Role == store.RoleError && !fp.partial {
					t.Fatalf("empty refusal left an error: %+v", msg)
				}
			}
		})
	}
}
