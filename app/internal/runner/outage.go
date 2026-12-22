// Going on by itself once a provider that was away is back. See specs/045-provider-outage-retry.md.
package runner

import (
	"context"
	"regexp"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

// retryTick is how often held prompts are looked at. It matches the schedule
// clock: being due is one indexed query, and a minute's wait that is checked
// every quarter minute is a minute to the eye.
const retryTick = 15 * time.Second

const (
	// An unavailable service is tried again after a minute, then twice as
	// long each time, up to a quarter hour.
	retryFirst = time.Minute
	retryMax   = 15 * time.Minute
	// Model availability can recover at any moment.
	retryCapacity = 30 * time.Second
	// How long after the reset it named a provider is trusted to have given
	// the allowance back.
	resetMargin = time.Minute
)

// retryAt is when work that has just failed should be tried again. retries is
// how many attempts it had already cost, so 0 is the first failure.
//
// A reset the provider named beats the backoff: it knows when its allowance
// comes back and guessing shorter only burns attempts against a wall. It is
// still not honoured below the minimum delay, since a reset already upon us
// would otherwise retry straight into the same failure.
func retryAt(now, resetAt time.Time, retries int64, kind agent.OutageKind) time.Time {
	delay := retryFirst
	switch kind {
	case agent.AtCapacity:
		delay = retryCapacity
	case agent.Unreachable:
		// An attempt with no connection reaches nobody and costs nothing, so
		// it is the check for the connection being back, and never slows down.
	default:
		for i := int64(0); i < retries && delay < retryMax; i++ {
			delay *= 2
		}
		delay = min(delay, retryMax)
	}
	soonest := now.Add(delay)
	if resetAt.IsZero() {
		return soonest
	}
	if at := resetAt.Add(resetMargin); at.After(soonest) {
		return at
	}
	return soonest
}

// turnInput is an input the agent is answering: the turn's prompt, or a
// follow-up it took, whose stored message is then message. worked says the
// agent has done something since it started on it.
type turnInput struct {
	queued  store.QueuedMessage
	message int64
	worked  bool
}

// interruption is where a failure caught the agent: the input it was
// answering, nil for a background task's notification, and whether the turn's
// last reply was already out, when nothing is left to go on with.
type interruption struct {
	input    *turnInput
	ended    bool
	errorRow int64
}

// bareExit is how os/exec reports a failed process that said nothing itself.
var bareExit = regexp.MustCompile(`^exit status \d+$`)

// stopped reports whether the turn was cancelled for the user, by Stop or by
// a prompt forced in its place, rather than by the app quitting.
func (r *Runner) stopped(ctx context.Context) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ctx.Err() != nil && !r.stopping
}

// outage reads a failure as agent.Outage does, and asks the provider which
// allowance is spent when the failure did not say.
func (r *Runner) outage(sess *store.Session, failure string) (agent.OutageKind, time.Time) {
	now := time.Now()
	kind, resetAt := agent.Outage(failure, now)
	if kind != agent.UnnamedLimit {
		return kind, resetAt
	}
	var limits []agent.RateLimit
	if provider, ok := r.registry.Get(sess.Provider); ok {
		if metered, ok := provider.(agent.Metered); ok {
			if home, err := r.accountHome(sess.Provider, sess.AccountID); err == nil {
				limits, _ = metered.SubscriptionLimits(r.lifetime, home)
			}
		}
	}
	return agent.NameLimit(limits, resetAt, now)
}

// hold queues what continues the task once the provider is back, and reports
// its row, or 0 when the failure is not an outage. taken is the prompt's
// message when it goes back out of the transcript, 0 when it is not in it.
func (r *Runner) hold(sess *store.Session, queued store.QueuedMessage, taken int64, failure string) int64 {
	kind, resetAt := r.outage(sess, failure)
	if kind == agent.NoOutage {
		return 0
	}
	_ = r.store.DropResumes(sess.ID, 0)
	at := retryAt(time.Now(), resetAt, queued.RetryCount, kind)
	row, err := r.store.RequeueTaken(queued, at.UnixMilli(), failure, taken)
	if err != nil {
		// It could not be put anywhere safe, so the failure is reported as
		// the one it is rather than quietly dropped.
		return 0
	}
	return row.ID
}

// resumePrompt is the prompt that picks up a turn's work, on the choice the
// turn ran on. It goes ahead of the prompts queued while the turn ran.
func (r *Runner) resumePrompt(queued store.QueuedMessage, retries int64) store.QueuedMessage {
	queued.Prompt, queued.RetryCount, queued.CreatedAt = store.ResumePrompt, retries, time.Now().UnixMilli()
	if waiting, err := r.store.ListQueuedMessages(queued.SessionID); err == nil && len(waiting) > 0 {
		queued.CreatedAt = min(queued.CreatedAt, waiting[0].CreatedAt)
	}
	return queued
}

// queueResume queues ResumePrompt after a reply that failed on an outage while
// its turn goes on, and reports its row, 0 when there is nothing to wait for.
// An earlier ResumePrompt that got nowhere leaves the transcript with its
// error, so a long outage does not fill it with attempts.
func (r *Runner) queueResume(ctx context.Context, sess *store.Session, queued store.QueuedMessage, cut *interruption, retries int64, failure string) int64 {
	if r.stopped(ctx) {
		return 0
	}
	id := r.hold(sess, r.resumePrompt(queued, retries), 0, failure)
	if id == 0 {
		_ = r.store.DropResumes(sess.ID, 0)
		return 0
	}
	if in := cut.input; in != nil && in.message != 0 && !in.worked && in.queued.Prompt == store.ResumePrompt {
		_ = r.store.DeleteMessage(in.message)
		_ = r.store.DeleteMessage(cut.errorRow)
	}
	return id
}

// holdInterrupted holds a turn that ended on failure, when the failure is an
// outage. An input the agent had done nothing for goes back as it was. Past
// that, sending it again would do the work twice: ResumePrompt goes instead.
func (r *Runner) holdInterrupted(sess *store.Session, queued store.QueuedMessage, cut *interruption, turn *store.Turn, failure string, produced bool, resumes int64) bool {
	if in := cut.input; in != nil && in.message == 0 && !produced {
		return r.holdForOutage(sess, in.queued, 0, turn, failure, true)
	} else if in != nil && in.message != 0 && !in.worked {
		in.queued.RetryCount = resumes
		return r.holdForOutage(sess, in.queued, in.message, turn, failure, false)
	}
	if cut.ended {
		return false
	}
	return r.holdForOutage(sess, r.resumePrompt(queued, max(resumes, queued.RetryCount)), 0, turn, failure, false)
}

// holdForOutage ends a turn that failed because the provider was away, with
// queued waiting to continue it, and reports whether it did. A failure that is
// the request's own fault is not one of these and is left to be reported.
//
// discard says the turn never got anywhere. Such an attempt is erased —
// otherwise a provider that is down for an afternoon leaves a prompt bubble
// and an error bubble per attempt in the transcript, and counts each one among
// the turns the session is said to have spent, for work that never happened.
// An attempt that did produce something is kept and closed as the failure it
// was: whatever it did to the project is real.
func (r *Runner) holdForOutage(sess *store.Session, queued store.QueuedMessage, taken int64, turn *store.Turn, failure string, discard bool) bool {
	if r.hold(sess, queued, taken, failure) == 0 {
		return false
	}
	if discard {
		_ = r.store.DiscardTurn(turn.ID)
	} else {
		turn.Status, turn.Error = "error", failure
		_ = r.store.FinishTurn(turn)
	}
	_ = r.store.SetSessionStatus(sess.ID, store.StatusWaiting)
	return true
}

// publishQueue tells open windows that a session's queue changed on its own.
func (r *Runner) publishQueue(sessionID string) {
	sess, err := r.store.GetSession(sessionID)
	if err != nil {
		return
	}
	r.hub.Publish(sessionID, Event{SessionID: sessionID, ProjectID: sess.ProjectID,
		Event: agent.Event{Type: EventSessionChanged}, Session: sess})
}

// retryDue continues a project's held work whose wait is over. A turn that is
// open and takes prompts gets it directly; anything else goes through the
// ordinary scheduler, which keeps the held task first and starts it once the
// project's active turns have finished.
func (r *Runner) retryDue(projectID int64) {
	lock := r.dispatchLock(projectID)
	lock.Lock()
	defer lock.Unlock()
	if project, err := r.store.GetProject(projectID); err != nil || project.QueuePaused {
		return
	}
	r.mu.Lock()
	var active []string
	for id, turn := range r.active {
		if turn.projectID == projectID {
			active = append(active, id)
		}
	}
	r.mu.Unlock()
	for _, id := range active {
		if !r.AcceptsPrompts(id) {
			continue
		}
		queued, err := r.store.NextQueuedMessage(id, time.Now().UnixMilli())
		if err != nil || queued == nil || queued.RetryAt == 0 {
			continue
		}
		if _, joined, _, err := r.followUp(*queued, 0, false); err == nil && joined != nil {
			r.publishQueue(id)
		}
	}
	r.dispatch(projectID)
}

// RunQueueRetries starts held prompts whose wait is over, until ctx is
// cancelled. It is also what recovers an outage the app was restarted during:
// the wait is on the queue row rather than in this process, so a prompt that
// came due while it was down is picked up on the first tick, and one still
// waiting keeps waiting instead of retrying on the way up.
func (r *Runner) RunQueueRetries(ctx context.Context) {
	ticker := time.NewTicker(retryTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			projects, err := r.store.RetryProjects(now.UnixMilli())
			if err != nil {
				continue
			}
			for _, projectID := range projects {
				go r.retryDue(projectID)
			}
		}
	}
}
