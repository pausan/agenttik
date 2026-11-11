// Schedules: a prompt plus a clock. See specs/028-scheduled-jobs.md.
package runner

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/store"
)

// EventScheduleChanged tells a window that a schedule fired, skipped, or spent
// a run. It names no schedule: the views re-read what they are showing, as the
// file watcher's event does.
const EventScheduleChanged agent.EventType = "schedule_changed"

// scheduleTick is the resolution of every schedule. A daily one set for 09:00
// fires within fifteen seconds of it — minute-accurate to the eye — and the
// idle cost of the whole feature is one indexed query every quarter minute.
const scheduleTick = 15 * time.Second

// defaultInterval is what an interval schedule falls back to, and the figure
// the dialog opens on.
const defaultInterval = 15 * time.Minute

// RunSchedules resumes queued runs and queues due schedules until ctx is
// cancelled. One goroutine serves all schedules; being due is one comparison.
func (r *Runner) RunSchedules(ctx context.Context) {
	if projects, err := r.store.QueuedScheduleProjects(time.Now().UnixMilli()); err == nil {
		for _, projectID := range projects {
			r.schedule(projectID)
		}
	}
	ticker := time.NewTicker(scheduleTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.tickSchedules(now)
		}
	}
}

func (r *Runner) tickSchedules(now time.Time) {
	r.transfer.RLock()
	due, err := r.store.DueSchedules(now.UnixMilli())
	if err != nil {
		r.transfer.RUnlock()
		return
	}
	for i := range due {
		r.fireSchedule(&due[i], now)
	}
	r.transfer.RUnlock()
	// Dispatch can start a turn and take the transfer lock itself. Keep it
	// outside the tick's read lock so a waiting project move cannot deadlock.
	projects := make(map[int64]bool)
	for _, s := range due {
		if !projects[s.ProjectID] {
			projects[s.ProjectID] = true
			r.schedule(s.ProjectID)
		}
	}
}

// fireSchedule spawns one run, or records a skip. Either way the next run is
// booked before it returns, so a schedule can never fire twice for one slot.
func (r *Runner) fireSchedule(s *store.Schedule, now time.Time) {
	prev := time.UnixMilli(s.NextRunAt)
	_ = r.store.SetScheduleNextRun(s.ID, AdvanceRun(s, prev, now).UnixMilli())
	defer r.publishSchedule(s.ProjectID)

	// Still busy with its own queued or running prompt. Queueing another would pile
	// four 15-minute runs onto 17:00 because 16:00 was slow, so it is passed
	// over — recorded, since a gap with no reason reads as a bug.
	if s.Running {
		_ = r.store.SkipScheduleRun(s.ID)
		return
	}

	sess := &store.Session{
		ID:         uuid.NewString(),
		ProjectID:  s.ProjectID,
		Title:      s.Title,
		Provider:   s.Provider,
		AccountID:  s.AccountID,
		Model:      s.Model,
		Effort:     s.Effort,
		Permission: s.Permission,
		ModeID:     s.ModeID,
		ScheduleID: s.ID,
	}
	if err := r.store.CreateSession(sess); err != nil {
		return
	}
	if _, err := r.store.StartScheduleRun(s.ID, sess.ID); err != nil {
		return
	}
	// The open run guards the schedule while its prompt waits in the project
	// queue, executes, or waits for a provider retry. Only its first turn closes it.
	if _, _, err := r.enqueue(sess.ID, schedulePrompt(s), 0); err != nil {
		r.closeUnstartedScheduleRun(sess.ID, store.RunError)
	}
}

// finishScheduledRun closes a spawned run when its turn ends. The counter goes
// down here rather than at spawn time, because what was asked for is a number
// of runs done, and a run that failed is still over.
//
// It is the run row that decides, not the session: a scheduled session the
// user later prompts by hand has no open run, so it spends nothing. A run
// started by RunScheduleNow spends nothing either, forced-run marker set aside
// for exactly this moment. The task stays open until the user archives it.
//
// A run whose reply has finishMarker on a line of its own found the job's finish condition
// true. It closes as finished and pauses the job, forced or not.
func (r *Runner) finishScheduledRun(sess *store.Session, turnStatus string) {
	status := store.RunDone
	if turnStatus != "ok" {
		status = store.RunError
	} else if reply, err := r.store.LastReply(sess.ID); err == nil && saysFinished(reply) {
		status = store.RunFinished
	}
	closed, err := r.store.FinishScheduleRun(sess.ID, status)
	if err != nil || closed == 0 {
		return
	}
	if !r.popForcedScheduleRun(sess.ID) {
		_ = r.store.SpendScheduleRun(sess.ScheduleID)
	}
	if status == store.RunFinished {
		_ = r.store.SetSchedulePaused(sess.ScheduleID, true)
	}
	r.publishSchedule(sess.ProjectID)
}

// finishMarker is the reply a run gives when the finish condition is true.
// It is odd enough that no ordinary reply carries it by chance.
const finishMarker = "AGENTTIK_JOB_FINISHED"

// saysFinished reports whether a line of the reply is the marker alone,
// allowing for Markdown around it. A reply that only quotes the instruction
// does not count.
func saysFinished(reply string) bool {
	for _, line := range strings.Split(reply, "\n") {
		if strings.Trim(line, " \t`*.\"'") == finishMarker {
			return true
		}
	}
	return false
}

// schedulePrompt is what a run sends. A finish condition goes first, so the
// agent checks it before it starts on the task.
func schedulePrompt(s *store.Schedule) string {
	condition := strings.TrimSpace(s.FinishCondition)
	if condition == "" {
		return s.Prompt
	}
	return "Before anything else, check this finish condition:\n\n" + condition +
		"\n\nIf it is true, do nothing else and reply with only " + finishMarker +
		". If it is false, do not mention it and carry on with the task below.\n\n---\n\n" + s.Prompt
}

// RunScheduleNow starts one run outside the schedule's own clock: a manual
// trigger from its view, not a tick of the ticker. Two rules a tick follows do
// not apply here:
//
//   - It ignores the schedule being busy with a previous run rather than
//     recording a skip. Each fire is its own session, so there is nothing for
//     two to conflict over, and forcing one to run anyway is the whole point.
//   - It never spends the counter. Asking for an extra run by hand is not one
//     of the runs that were asked for, so the session it starts is marked
//     here and finishScheduledRun lets it close for free.
//
// enqueue picks Send or Enqueue, the same choice the prompt bar offers: Send
// starts beside whatever else the project is running, Enqueue waits for the
// project to be free.
func (r *Runner) RunScheduleNow(scheduleID int64, enqueue bool) error {
	s, err := r.store.GetSchedule(scheduleID)
	if err != nil {
		return err
	}
	sess := &store.Session{
		ID:         uuid.NewString(),
		ProjectID:  s.ProjectID,
		Title:      s.Title,
		Provider:   s.Provider,
		AccountID:  s.AccountID,
		Model:      s.Model,
		Effort:     s.Effort,
		Permission: s.Permission,
		ModeID:     s.ModeID,
		ScheduleID: s.ID,
	}
	if err := r.store.CreateSession(sess); err != nil {
		return err
	}
	if _, err := r.store.StartScheduleRun(s.ID, sess.ID); err != nil {
		return err
	}
	r.mu.Lock()
	r.forcedScheduleRuns[sess.ID] = true
	r.mu.Unlock()
	defer r.publishSchedule(s.ProjectID)

	if enqueue {
		if _, err := r.Enqueue(sess.ID, schedulePrompt(s)); err != nil {
			r.closeUnstartedScheduleRun(sess.ID, store.RunError)
			return err
		}
		return nil
	}
	// As with the project queue, a provider away is not a
	// failure, the prompt is already waiting for it and the run stays open
	// for the retry to close.
	if _, err := r.Send(sess.ID, schedulePrompt(s)); err != nil && !errors.Is(err, ErrProviderAway) {
		r.closeUnstartedScheduleRun(sess.ID, store.RunError)
		return err
	}
	return nil
}

// popForcedScheduleRun reports whether sessionID was started by
// RunScheduleNow and clears the marker either way, so it is read exactly
// once, when its run closes.
func (r *Runner) popForcedScheduleRun(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	forced := r.forcedScheduleRuns[sessionID]
	delete(r.forcedScheduleRuns, sessionID)
	return forced
}

// closeUnstartedScheduleRun releases a run whose prompt was stopped while
// queued or could not start. No completed turn means no counter is spent.
func (r *Runner) closeUnstartedScheduleRun(sessionID, status string) {
	r.mu.Lock()
	delete(r.forcedScheduleRuns, sessionID)
	r.mu.Unlock()
	_, _ = r.store.FinishScheduleRun(sessionID, status)
}

// NameSchedule names a job the way a task is named (020-task-titles.md): the
// prompt's first line is already on the row, so nothing is ever drawn
// untitled, and a better name is fetched behind it and put in its place. The
// dialog therefore asks for a clock and nothing else — a job that had to be
// named by hand before it existed would be one more field in the way of the
// common case, and F2 renames it afterwards for the times the guess is wrong.
//
// Only the placeholder is replaced, so a job named by hand while the request
// was in flight keeps that name, and a job created with a title of its own is
// never guessed at in the first place.
func (r *Runner) NameSchedule(s *store.Schedule) {
	job := *s
	r.background(func() {
		r.refineScheduleTitle(job.ID, job.ProjectID, job.Provider, job.AccountID, job.Title, job.Prompt)
	})
}

func (r *Runner) refineScheduleTitle(id, projectID int64, providerName string, accountID int64, placeholder, prompt string) {
	title := r.askTitle(providerName, accountID, prompt)
	if title == "" || title == placeholder {
		return
	}
	if replaced, err := r.store.RetitleSchedule(id, title, placeholder); err != nil || !replaced {
		return
	}
	// The sidebar row, the tab strip and the job's own page all draw the
	// title, and every one of them re-reads on this event.
	r.publishSchedule(projectID)
}

func (r *Runner) publishSchedule(projectID int64) {
	r.hub.Publish(ProjectTopic(projectID), Event{ProjectID: projectID,
		Event: agent.Event{Type: EventScheduleChanged}})
}

// FirstRun is when a schedule should fire next, counting from now. Creating a
// schedule and resuming a paused one both use it: a pause holds runs back, it
// does not save them up.
func FirstRun(s *store.Schedule, now time.Time) time.Time {
	switch s.Every {
	case store.EveryDay:
		at := atClock(now, s.AtMinute)
		if !at.After(now) {
			at = at.AddDate(0, 0, 1)
		}
		return at

	case store.EveryDays:
		anchor := time.UnixMilli(s.AnchorAt).In(now.Location())
		step := max(1, s.DayInterval)
		// Compare calendar dates in UTC, so a 23- or 25-hour local day still
		// counts as one day. Jump directly to the next matching date.
		date := func(t time.Time) time.Time {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		}
		days := int64(date(now).Sub(date(anchor)) / (24 * time.Hour))
		if days < 0 {
			return atClock(anchor, s.AtMinute)
		}
		offset := (step - days%step) % step
		at := atClock(now.AddDate(0, 0, int(offset)), s.AtMinute)
		if !at.After(now) {
			at = atClock(now.AddDate(0, 0, int(offset+step)), s.AtMinute)
		}
		return at

	case store.EveryWeekdays:
		for offset := 0; offset <= 7; offset++ {
			day := now.AddDate(0, 0, offset)
			at := atClock(day, s.AtMinute)
			if s.WeekdayMask&(1<<day.Weekday()) != 0 && at.After(now) {
				return at
			}
		}
		// Invalid masks are rejected by the API; keep a corrupt row from
		// becoming due again on every tick.
		return atClock(now.AddDate(0, 0, 7), s.AtMinute)

	case store.EveryWeek:
		// The weekday is the one the schedule was created on. The dialog asks
		// for the three words the user gave it and nothing more; the anchor
		// answers the rest without another control.
		anchor := time.UnixMilli(s.AnchorAt).In(now.Location())
		at := atClock(now, s.AtMinute)
		at = at.AddDate(0, 0, (int(anchor.Weekday())-int(at.Weekday())+7)%7)
		if !at.After(now) {
			at = at.AddDate(0, 0, 7)
		}
		return at

	case store.EveryMonth:
		day := time.UnixMilli(s.AnchorAt).In(now.Location()).Day()
		at := monthDay(now.Year(), now.Month(), day, s.AtMinute, now.Location())
		if !at.After(now) {
			at = monthDay(now.Year(), now.Month()+1, day, s.AtMinute, now.Location())
		}
		return at

	default: // store.EveryInterval, and anything unrecognised
		return now.Add(intervalStep(s))
	}
}

// AdvanceRun books the run after one that has just fired. An interval counts
// from the slot rather than from now, so a cadence does not drift by however
// long the tick was late.
//
// Whole intervals are skipped in one step, not one tick at a time: a machine
// that was asleep for three hours catches up to the next slot instead of
// firing twelve times in a row. Nothing was in the way for those, so nothing
// is recorded as skipped either.
func AdvanceRun(s *store.Schedule, prev, now time.Time) time.Time {
	if s.Every != store.EveryInterval && s.Every != "" {
		return FirstRun(s, now)
	}
	step := intervalStep(s)
	next := prev.Add(step)
	if !next.After(now) {
		next = next.Add(step * (now.Sub(next)/step + 1))
	}
	return next
}

func intervalStep(s *store.Schedule) time.Duration {
	step := time.Duration(s.IntervalMinutes) * time.Minute
	if step < time.Minute {
		return defaultInterval
	}
	return step
}

// atClock is the given day at the schedule's hh:mm, in local time — the clock
// on the wall is what "every day at 9" is read off.
func atClock(day time.Time, atMinute int64) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(),
		int(atMinute/60), int(atMinute%60), 0, 0, day.Location())
}

// monthDay clamps to the month's last day, so a schedule anchored on the 31st
// still fires in February. time.Date normalises month 13 into next January.
func monthDay(year int, month time.Month, day int, atMinute int64, loc *time.Location) time.Time {
	if last := time.Date(year, month+1, 0, 0, 0, 0, 0, loc).Day(); day > last {
		day = last
	}
	return time.Date(year, month, day, int(atMinute/60), int(atMinute%60), 0, 0, loc)
}

// RunPinnedPrompt starts an ordinary task from a saved prompt. It has no
// schedule run or counter.
func (r *Runner) RunPinnedPrompt(s *store.Schedule, prompt string) (*store.Session, error) {
	sess := &store.Session{ID: uuid.NewString(), ProjectID: s.ProjectID,
		Provider: s.Provider, AccountID: s.AccountID, Model: s.Model,
		Effort: s.Effort, Permission: s.Permission, ModeID: s.ModeID}
	if err := r.store.CreateSession(sess); err != nil {
		return nil, err
	}
	if _, err := r.Send(sess.ID, prompt); err != nil && !errors.Is(err, ErrProviderAway) {
		return nil, err
	}
	return sess, nil
}
