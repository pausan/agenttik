package server

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/agent/apiprovider"
	"github.com/pausan/agenttik/app/internal/runner"
	"github.com/pausan/agenttik/app/internal/store"
)

// windows are the choices offered by the Sessions sidebar.
var windows = map[string]time.Duration{
	"1h":  time.Hour,
	"1d":  24 * time.Hour,
	"3d":  72 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"1mo": 30 * 24 * time.Hour,
	"all": 0,
}

const defaultWindow = "1h"

func (s *Server) listSessions(c *fiber.Ctx) error {
	name := c.Query("window", defaultWindow)
	d, ok := windows[name]
	if !ok {
		return badRequest("unknown window %q", name)
	}
	f := store.SessionFilter{
		ProjectID: int64(c.QueryInt("project_id")),
		Query:     c.Query("q"),
		Limit:     c.QueryInt("limit", 200),
		Offset:    c.QueryInt("offset", 0),
		Newest:    c.QueryBool("newest", false),
		// The Sessions list keeps ticked-off sessions; the project views ask
		// for them to be left out, then ask for those alone for their
		// archive filter.
		ExcludeDone: !c.QueryBool("include_done", true),
		OnlyDone:    c.QueryBool("only_done", false),
		Flag:        c.Query("flag"),
	}
	if !store.ValidFlag(f.Flag) {
		return badRequest("flag must be star, warn, danger, or empty")
	}
	if f.Offset < 0 || (f.Offset > 0 && f.Limit <= 0) {
		return badRequest("offset requires a positive limit and must not be negative")
	}
	if d > 0 {
		f.Since = time.Now().Add(-d).UnixMilli()
	}
	sessions, err := s.store.ListSessions(f)
	if err != nil {
		return err
	}
	for i := range sessions {
		if sessions[i].Status == store.StatusRunning {
			sessions[i].BackgroundTasks, sessions[i].AcceptsPrompts = s.runner.BackgroundWork(sessions[i].ID)
		}
	}
	return c.JSON(sessions)
}

func (s *Server) createSession(c *fiber.Ctx) error {
	var body struct {
		ProjectID int64  `json:"project_id"`
		Provider  string `json:"provider"`
		// AccountID is which subscription of that provider to run on. Absent
		// is the provider's default, which is the CLI's own login until
		// Settings says otherwise.
		AccountID  *int64 `json:"account_id"`
		Model      string `json:"model"`
		Effort     string `json:"effort"`
		Permission string `json:"permission"`
		Title      string `json:"title"`
		// ModeID is the mode the task opens with; absent defers to the
		// project's. See 101-modes.md.
		ModeID int64 `json:"mode_id"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	project, err := s.store.GetProject(body.ProjectID)
	if err != nil {
		return err
	}
	if err := s.checkMode(body.ModeID, true); err != nil {
		return err
	}
	provider, ok := s.registry.Get(body.Provider)
	if !ok {
		return badRequest("unknown provider %q", body.Provider)
	}
	if body.Model == "" {
		models := provider.Models()
		if len(models) == 0 {
			return badRequest("enable this provider before selecting a model")
		}
		body.Model = models[0].ID
	}
	accountID, err := s.chooseAccount(provider.Name(), body.AccountID, store.SystemAccount, true)
	if err != nil {
		return err
	}

	sess := &store.Session{
		ID:         uuid.NewString(),
		ProjectID:  project.ID,
		Title:      strings.TrimSpace(body.Title),
		Provider:   provider.Name(),
		AccountID:  accountID,
		Model:      body.Model,
		Effort:     body.Effort,
		Permission: string(agent.Permission(body.Permission).Valid()),
		ModeID:     body.ModeID,
	}
	if err := s.store.CreateSession(sess); err != nil {
		return err
	}
	full, err := s.store.GetSession(sess.ID)
	if err != nil {
		return err
	}
	s.sessionChanged(sess.ID, full)
	return c.Status(fiber.StatusCreated).JSON(full)
}

// sessionDetail is everything the centre panel needs to render a session.
type sessionDetail struct {
	Session  *store.Session  `json:"session"`
	Messages []store.Message `json:"messages"`
	Turns    []store.Turn    `json:"turns"`
	Stats    *store.Stats    `json:"stats"`
	Running  bool            `json:"running"`
	// AcceptsPrompts says the running turn takes prompts now, because it has
	// started background tasks. Waiting says the agent is waiting on them
	// rather than replying.
	AcceptsPrompts bool `json:"accepts_prompts"`
	Waiting        bool `json:"waiting"`
	// PendingFollowUps are the stored prompts that turn accepted and has not
	// started on yet. Other prompts without a turn were never processed.
	PendingFollowUps []int64 `json:"pending_follow_ups"`
	// RunningChoice is what the running turn runs on, and so the only choice
	// it takes prompts on: the window asks before sending on another.
	RunningChoice *runner.Choice `json:"running_choice,omitempty"`
	// Prose is where the running turn's streamed prose ends. Messages end
	// with the part of it not stored yet, marked streaming.
	Prose *runner.Prose `json:"prose,omitempty"`

	// Queued are the prompts waiting their turn, oldest first. The transcript
	// draws them under the messages so a queued prompt is visible.
	Queued []store.QueuedMessage `json:"queued"`

	// Background is what the running turn has left working behind it.
	Background []agent.BackgroundTask `json:"background"`

	// Outputs are the result files each turn left, drawn under its reply.
	Outputs []turnOutput `json:"outputs"`

	// Threads were opened from this conversation's messages; Origin is the
	// thread a spawned task came from. See specs/092-threads.md.
	Threads []store.ThreadRef `json:"threads"`
	Origin  *threadOrigin     `json:"origin,omitempty"`
}

// pendingIDs is never null, so the window can read it as a list.
func pendingIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

func (s *Server) getSession(c *fiber.Ctx) error {
	id := c.Params("id")
	sess, err := s.store.GetSession(id)
	if err != nil {
		return err
	}
	messages, prose, err := s.runner.Transcript(id)
	if err != nil {
		return err
	}
	turns, err := s.store.ListTurns(id)
	if err != nil {
		return err
	}
	stats, err := s.store.SessionStats(id)
	if err != nil {
		return err
	}
	queued, err := s.store.ListQueuedMessages(id)
	if err != nil {
		return err
	}
	threads, err := s.store.ListThreads(id)
	if err != nil {
		return err
	}
	accepts, waiting := s.runner.PromptState(id)
	return c.JSON(sessionDetail{Session: sess, Messages: messages,
		Turns: turns, Stats: stats, Running: s.runner.Running(id),
		AcceptsPrompts: accepts, Waiting: waiting, PendingFollowUps: pendingIDs(s.runner.PendingFollowUps(id)),
		RunningChoice: s.runner.RunningChoice(id), Prose: prose,
		Queued:     queued,
		Background: s.runner.BackgroundTasks(id),
		Outputs:    turnOutputs(sess.ProjectPath, turns, messages),
		Threads:    threads, Origin: s.origin(sess)})
}

// updateSession changes the model, effort or title mid-session.
func (s *Server) updateSession(c *fiber.Ctx) error {
	id := c.Params("id")
	sess, err := s.store.GetSession(id)
	if err != nil {
		return err
	}
	var body struct {
		Provider *string `json:"provider"`
		// AccountID is which subscription of the provider runs the next turn.
		// Absent keeps the one the task has, unless the provider changed, in
		// which case that provider's default answers.
		AccountID  *int64  `json:"account_id"`
		Model      *string `json:"model"`
		Effort     *string `json:"effort"`
		Title      *string `json:"title"`
		Permission *string `json:"permission"`
		Done       *bool   `json:"done"`
		Flag       *string `json:"flag"`
		ModeID     *int64  `json:"mode_id"`
		// WorktreeOffer can only be turned down: the runner makes them.
		WorktreeOffer *string `json:"worktree_offer"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if body.WorktreeOffer != nil && *body.WorktreeOffer == "" {
		if err := s.store.SetWorktreeOffer(id, ""); err != nil {
			return err
		}
	}
	if body.ModeID != nil {
		if err := s.checkMode(*body.ModeID, true); err != nil {
			return err
		}
		// The mode is given with the first prompt, so it is picked before
		// one: something said, waiting, or run is too late.
		hasRun, err := s.store.HasTurns(id)
		if err != nil {
			return err
		}
		if hasRun || sess.Prompt != "" || sess.ProjectPrompt != "" {
			return badRequest("the mode is chosen before the task's first prompt")
		}
	}
	if body.Flag != nil && !store.ValidFlag(*body.Flag) {
		return badRequest("flag must be star, warn, danger, or empty")
	}
	if body.Permission != nil {
		if string(agent.Permission(*body.Permission).Valid()) != *body.Permission {
			return badRequest("permission must be plan, workspace, or full")
		}
		if s.runner.Running(id) {
			return badRequest("stop this task before changing tool access")
		}
	}
	if body.Provider != nil || body.AccountID != nil || body.Model != nil || body.Effort != nil {
		providerName, model, effort := sess.Provider, sess.Model, sess.Effort
		if body.Provider != nil {
			providerName = *body.Provider
		}
		provider, ok := s.registry.Get(providerName)
		if !ok {
			return badRequest("unknown provider %q", providerName)
		}
		if err := provider.Available(); err != nil {
			return badRequest("provider %q is unavailable: %v", providerName, err)
		}
		if body.Model != nil {
			model = *body.Model
		}
		if body.Effort != nil {
			effort = *body.Effort
		}
		knownModel := false
		for _, candidate := range provider.Models() {
			if candidate.ID == model {
				knownModel = true
				break
			}
		}
		if !knownModel {
			return badRequest("unknown model %q for provider %q", model, providerName)
		}
		accountID, err := s.chooseAccount(providerName, body.AccountID, sess.AccountID,
			providerName != sess.Provider)
		if err != nil {
			return err
		}
		// A different subscription opens a new conversation for the same
		// reason a different provider does: the thread id belongs to the
		// account that made it, and the other account cannot resume it.
		switched := providerName != sess.Provider || accountID != sess.AccountID
		if err := s.store.SetSessionModel(id, providerName, accountID, model, effort, switched); err != nil {
			return err
		}
	}
	if body.Permission != nil && *body.Permission != sess.Permission {
		name := sess.Provider
		if body.Provider != nil {
			name = *body.Provider
		}
		provider, _ := s.registry.Get(name)
		_, direct := provider.(*apiprovider.Provider)
		if err := s.store.SetSessionPermission(id, *body.Permission, !direct); err != nil {
			return err
		}
	}
	if body.ModeID != nil {
		if err := s.store.SetSessionMode(id, *body.ModeID); err != nil {
			return err
		}
	}
	if body.Title != nil {
		if err := s.store.SetSessionTitle(id, *body.Title); err != nil {
			return err
		}
	}
	if body.Flag != nil {
		if err := s.store.SetSessionFlag(id, *body.Flag); err != nil {
			return err
		}
	}
	if body.Done != nil {
		if *body.Done && (s.runner.Running(id) || sess.QueueCount > 0) {
			return badRequest("stop the active or scheduled session before archiving it")
		}
		if err := s.store.SetSessionDone(id, *body.Done); err != nil {
			return err
		}
		// What the task came to, written behind the response: the row is
		// archived on the click and grows its summary a few seconds later.
		// See 051-task-outcomes.md.
		if *body.Done {
			s.runner.SummarizeTask(id)
		}
	}
	updated, err := s.store.GetSession(id)
	if err != nil {
		return err
	}
	s.sessionChanged(id, updated)
	return c.JSON(updated)
}

// reorderSessions records the order the project view was dragged into. The
// body lists the project's sessions top to bottom; ids from another project
// are ignored.
func (s *Server) reorderSessions(c *fiber.Ctx) error {
	id, err := projectID(c)
	if err != nil {
		return err
	}
	if _, err := s.store.GetProject(id); err != nil {
		return err
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if len(body.IDs) == 0 {
		return badRequest("ids are required")
	}
	if err := s.store.ReorderSessions(id, body.IDs); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Server) deleteSession(c *fiber.Ctx) error {
	id := c.Params("id")
	s.runner.Stop(id) // no-op when idle
	if threads, err := s.store.ThreadsFrom(id, 0); err == nil {
		s.stopThreads(threads)
	}
	if err := s.store.DeleteSession(id); err != nil {
		return err
	}
	s.sessionChanged(id, nil)
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Server) sessionChanged(id string, session *store.Session) {
	s.runner.Hub().Publish(runner.ProjectsTopic, runner.Event{
		SessionID: id, Session: session,
		Event: agent.Event{Type: runner.EventSessionChanged},
	})
}

func (s *Server) sessionQueueChanged(id string) {
	if session, err := s.store.GetSession(id); err == nil {
		s.sessionChanged(id, session)
	}
}

func (s *Server) postMessage(c *fiber.Ctx) error {
	var body struct {
		Prompt     string `json:"prompt"`
		OnMismatch string `json:"on_mismatch"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return badRequest("prompt is required")
	}
	mismatch, err := mismatchOf(body.OnMismatch, false)
	if err != nil {
		return err
	}
	turn, err := s.runner.SendWith(c.Params("id"), body.Prompt, mismatch)
	// The running turn would not take it and did not end for it, so it is
	// waiting in the queue instead of being lost. Answered as the queue
	// endpoint answers, so the window shows it where it actually is.
	if errors.Is(err, runner.ErrPromptKept) {
		queued, err := s.store.ListQueuedMessages(c.Params("id"))
		if err != nil {
			return err
		}
		s.sessionQueueChanged(c.Params("id"))
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"queued": queued, "queue_count": len(queued)})
	}
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(turn)
}

// mismatchOf reads on_mismatch: what a prompt does about a running turn that
// takes prompts on another model, effort, subscription or provider than the
// prompt's. Absent refuses with 409, "join" runs it on the turn's anyway, and
// "stop", only where queued allows it, stops the turn to run it on its own.
// See specs/083-background-tasks.md.
func mismatchOf(value string, queued bool) (runner.Mismatch, error) {
	switch mismatch := runner.Mismatch(value); mismatch {
	case runner.Refuse, runner.Join:
		return mismatch, nil
	case runner.Stop:
		if queued {
			return mismatch, nil
		}
	}
	return "", badRequest("unknown on_mismatch %q", value)
}

// editMessage rewrites one of your own prompts and carries on from there. The
// transcript is truncated at that message and the new text is sent as an
// ordinary turn.
//
// What this cannot do is rewind the agent. Continuity is the provider's own
// session id and neither CLI offers a way to truncate its history, so the
// agent still remembers the exchange that left our transcript — it reads the
// edit as "I meant this instead", which is the useful half of the intent.
// Nothing on disk is reverted either: the files are whatever the earlier turns
// left behind. The UI says both before you commit to it.
func (s *Server) editMessage(c *fiber.Ctx) error {
	sessionID := c.Params("id")
	if _, err := s.store.GetSession(sessionID); err != nil {
		return err
	}
	messageID, err := strconv.ParseInt(c.Params("message"), 10, 64)
	if err != nil {
		return badRequest("invalid message id")
	}
	var body struct {
		Prompt  string `json:"prompt"`
		Enqueue bool   `json:"enqueue"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return badRequest("prompt is required")
	}

	message, err := s.store.GetMessage(messageID)
	if err != nil {
		return err
	}
	if message.SessionID != sessionID {
		return badRequest("message %d belongs to another session", messageID)
	}
	if message.Role != store.RoleUser {
		return badRequest("only your own prompts can be edited")
	}
	// Refuse before deleting anything: a busy session would otherwise lose the
	// tail of its transcript and not get a turn for it.
	if s.runner.Running(sessionID) {
		return runner.ErrBusy
	}
	// Threads about the removed messages go with them.
	threads, err := s.store.ThreadsFrom(sessionID, messageID)
	if err != nil {
		return err
	}
	s.stopThreads(threads)
	for _, id := range threads {
		if err := s.store.DeleteSession(id); err != nil {
			return err
		}
	}
	if err := s.store.DeleteMessagesFrom(sessionID, messageID); err != nil {
		return err
	}
	if body.Enqueue {
		queued, err := s.runner.Enqueue(sessionID, body.Prompt)
		if err != nil {
			return err
		}
		s.sessionQueueChanged(sessionID)
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"queued": queued, "queue_count": len(queued)})
	}
	turn, err := s.runner.Send(sessionID, body.Prompt)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusAccepted).JSON(turn)
}

// sendUnprocessed sends one of your prompts the agent never processed, as
// postMessage sends a typed one. Unlike an edit, it leaves the transcript
// below it alone: the prompt itself moves to the end. A prompt that joins the
// running turn comes back stored, for the window to show it waiting there.
// See specs/083-background-tasks.md.
func (s *Server) sendUnprocessed(c *fiber.Ctx) error {
	messageID, err := strconv.ParseInt(c.Params("message"), 10, 64)
	if err != nil {
		return badRequest("invalid message id")
	}
	var body struct {
		OnMismatch string `json:"on_mismatch"`
	}
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&body); err != nil {
			return badRequest("invalid body: %v", err)
		}
	}
	mismatch, err := mismatchOf(body.OnMismatch, false)
	if err != nil {
		return err
	}
	turn, joined, err := s.runner.SendUnprocessed(c.Params("id"), messageID, mismatch)
	if err != nil {
		return err
	}
	if joined != nil {
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"joined": true, "turn": turn, "message": joined})
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"turn": turn})
}

// queueUnprocessed puts one of your prompts the agent never processed at the
// end of the task's queue, out of the transcript.
func (s *Server) queueUnprocessed(c *fiber.Ctx) error {
	messageID, err := strconv.ParseInt(c.Params("message"), 10, 64)
	if err != nil {
		return badRequest("invalid message id")
	}
	queued, err := s.runner.QueueUnprocessed(c.Params("id"), messageID)
	if err != nil {
		return err
	}
	s.sessionQueueChanged(c.Params("id"))
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"queued": queued, "queue_count": len(queued)})
}

func (s *Server) enqueueMessage(c *fiber.Ctx) error {
	var body struct {
		Prompt string `json:"prompt"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return badRequest("prompt is required")
	}
	queued, err := s.runner.Enqueue(c.Params("id"), body.Prompt)
	if err != nil {
		return err
	}
	s.sessionQueueChanged(c.Params("id"))
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"queued": queued, "queue_count": len(queued)})
}

func (s *Server) deleteQueuedMessage(c *fiber.Ctx) error {
	queuedID, err := strconv.ParseInt(c.Params("queuedID"), 10, 64)
	if err != nil || queuedID <= 0 {
		return badRequest("queued id is required")
	}
	if err := s.runner.DeleteQueued(c.Params("id"), queuedID); err != nil {
		return err
	}
	s.sessionQueueChanged(c.Params("id"))
	return c.SendStatus(fiber.StatusNoContent)
}

// updateQueuedMessage changes the text or model choice held by one prompt
// that has not started yet. It deliberately does not change the session's
// picker: the queued choice becomes active only when the runner claims that
// prompt.
func (s *Server) updateQueuedMessage(c *fiber.Ctx) error {
	queuedID, err := strconv.ParseInt(c.Params("queuedID"), 10, 64)
	if err != nil || queuedID <= 0 {
		return badRequest("queued id is required")
	}
	queued, err := s.store.GetQueuedMessage(queuedID)
	if err != nil {
		return err
	}
	if queued.SessionID != c.Params("id") {
		return store.ErrNotFound
	}
	var body struct {
		Prompt    string `json:"prompt"`
		Provider  string `json:"provider"`
		AccountID *int64 `json:"account_id"`
		Model     string `json:"model"`
		Effort    string `json:"effort"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" {
		return badRequest("prompt is required")
	}
	provider, ok := s.registry.Get(body.Provider)
	if !ok {
		return badRequest("unknown provider %q", body.Provider)
	}
	if err := provider.Available(); err != nil {
		return badRequest("provider %q is unavailable: %v", body.Provider, err)
	}
	knownModel := false
	for _, candidate := range provider.Models() {
		if candidate.ID == body.Model {
			knownModel = true
			break
		}
	}
	if !knownModel {
		return badRequest("unknown model %q for provider %q", body.Model, body.Provider)
	}
	accountID, err := s.chooseAccount(body.Provider, body.AccountID, queued.AccountID,
		body.Provider != queued.Provider)
	if err != nil {
		return err
	}
	if err := s.store.SetQueuedMessage(queuedID, prompt, body.Provider, accountID, body.Model, body.Effort); err != nil {
		return err
	}
	s.sessionQueueChanged(queued.SessionID)
	return c.JSON(&store.QueuedMessage{ID: queuedID, SessionID: queued.SessionID, Prompt: prompt,
		Provider: body.Provider, AccountID: accountID, Model: body.Model, Effort: body.Effort,
		CreatedAt: queued.CreatedAt})
}

// forceQueuedMessage runs the selected queued prompt now rather than when the
// project's queue reaches it. It starts beside the project's other turns, and
// interrupts only this session's own turn, which cannot host a second prompt.
func (s *Server) forceQueuedMessage(c *fiber.Ctx) error {
	var body struct {
		QueuedID   int64  `json:"queued_id"`
		OnMismatch string `json:"on_mismatch"`
	}
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if body.QueuedID <= 0 {
		return badRequest("queued_id is required")
	}
	mismatch, err := mismatchOf(body.OnMismatch, true)
	if err != nil {
		return err
	}
	joined, err := s.runner.ForceQueued(c.Params("id"), body.QueuedID, mismatch)
	if err != nil {
		return err
	}
	if joined != nil {
		// The prompt went into the running turn, which goes on streaming.
		// The window adds the stored prompt and re-reads only the queue: a
		// whole transcript read here would land after newer streamed rows.
		queued, err := s.store.ListQueuedMessages(c.Params("id"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"joined": true, "message": joined, "queued": queued, "queue_count": len(queued)})
	}
	return c.SendStatus(fiber.StatusAccepted)
}

func (s *Server) stopSession(c *fiber.Ctx) error {
	if err := s.runner.Stop(c.Params("id")); err != nil {
		return err
	}
	s.sessionQueueChanged(c.Params("id"))
	return c.SendStatus(fiber.StatusNoContent)
}

// listApprovals is every tool call waiting on the user, across all tasks. A
// window reads it whenever its stream opens, so it shows requests published
// while it was away. See specs/082-tool-approvals.md.
func (s *Server) listApprovals(c *fiber.Ctx) error {
	return c.JSON(s.runner.Approvals())
}

// answerApproval allows or denies one waiting tool call, or answers its
// questions. The first answer from any window wins; a later one gets 409.
func (s *Server) answerApproval(c *fiber.Ctx) error {
	var body struct {
		Allow    *bool               `json:"allow"`
		Answers  map[string][]string `json:"answers"`
		Remember string              `json:"remember"`
	}
	if err := c.BodyParser(&body); err != nil || body.Allow == nil {
		return badRequest("allow must be true or false")
	}
	reply := agent.Reply{Allow: *body.Allow, Answers: body.Answers, Remember: body.Remember}
	if err := s.runner.Answer(c.Params("id"), c.Params("approval"), reply); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// holdApproval stops a request's countdown, so it waits for an answer.
func (s *Server) holdApproval(c *fiber.Ctx) error {
	if err := s.runner.Hold(c.Params("id"), c.Params("approval")); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
