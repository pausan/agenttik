package store

// How a project's agents run tools: on their own, asking before changes, or
// asking before every command.
const (
	RunAuto    = "auto"
	RunGuarded = "guarded"
	RunManual  = "manual"
)

type Project struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Kind      string `json:"kind"` // blank for ordinary projects, "orchestrator" for the app-wide one
	CreatedAt int64  `json:"created_at"`

	// Position is the order the Projects sidebar was dragged into. A newly
	// created project is 0, so it stays ahead of manually ordered projects.
	Position   int64 `json:"position"`
	QueueCount int64 `json:"queue_count"`

	// QueuePaused gates automatic dispatch without interrupting active turns.
	QueuePaused bool `json:"queue_paused"`

	// ArchivedAt is 0 while the project is active and the time it was put
	// away otherwise. An archived project leaves every list but Settings;
	// nothing under it is touched. See 041-project-archiving.md.
	ArchivedAt int64 `json:"archived_at"`

	// HiddenAt is 0 while the project is visible and the time it was hidden
	// otherwise. Hidden projects stay active and are restored from the
	// sidebar's hidden-projects menu.
	HiddenAt int64 `json:"hidden_at"`

	// HiddenPosition is the visible row the project occupied when it was
	// hidden. It is storage-only; restoring uses it after other projects have
	// possibly been reordered.
	HiddenPosition int64 `json:"-"`

	// Prompt is what every conversation started in this project is told
	// before the first thing it is asked. Empty injects nothing. See
	// 047-project-prompt.md.
	Prompt string `json:"prompt"`

	// ModeID links the project to a mode whose text goes ahead of Prompt, or
	// is 0 for none. A link, not a copy: editing the mode reaches every project
	// that uses it. See 101-modes.md.
	ModeID int64 `json:"mode_id"`

	// RunMode is RunAuto, where the agent runs what its permission mode
	// allows, RunGuarded, where it asks before changes, or RunManual, where
	// it asks before every command. See 082-tool-approvals.md.
	RunMode string `json:"run_mode"`

	// Filled by ListProjects: titles of the project's open sessions. Always
	// encoded, empty included, so the UI can iterate it without a guard.
	RecentSessions []SessionRef `json:"recent_sessions"`

	// Schedules are the project's open schedules, drawn above its sessions in
	// the sidebar. Same rule: always encoded, empty included.
	Schedules []Schedule `json:"schedules"`

	// ParentProjectID is set on a worktree: the project whose repository it
	// is another checkout of. Its prompt, mode and run mode are the parent's.
	// See 104-worktrees.md.
	ParentProjectID int64 `json:"parent_project_id,omitempty"`

	// Worktrees are the worktrees opened under a project, filled by
	// ListProjects. The rest is read from disk by the server: how many other
	// folders the repository has, opened or not, and for a project with
	// worktrees and each of them, the branch and whether the folder is gone.
	Worktrees     []Project `json:"worktrees,omitempty"`
	WorktreeCount int       `json:"worktree_count,omitempty"`
	Branch        string    `json:"branch,omitempty"`
	Missing       bool      `json:"missing,omitempty"`

	// WorktreeSetup is the command run once in every new worktree.
	WorktreeSetup string `json:"worktree_setup,omitempty"`
}

// HiddenProject is the intentionally small row returned to the sidebar's
// hidden-projects menu. The menu only needs an id to restore and a name to
// display.
type HiddenProject struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type SessionRef struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	QueueCount int64  `json:"queue_count"`

	// LastCompletedTurnID lets clients recover completions missed while away.
	LastCompletedTurnID int64 `json:"last_completed_turn_id"`

	// ScheduleID is the job that spawned this task, or 0. The sidebar draws
	// it as the job's number, so a run can be traced back to the schedule it
	// came from without opening it. See 028-scheduled-jobs.md.
	ScheduleID int64 `json:"schedule_id"`

	// Flag is the user's mark, as on Session.
	Flag string `json:"flag"`

	// LastActiveAt is when the task last ran; the sidebar greys the ones left
	// alone for two days. See specs/103-task-age.md.
	LastActiveAt int64 `json:"last_active_at"`

	// Prompt is what the session was opened with, capped; the sidebar shows it
	// when a row is hovered. See firstPromptCol.
	Prompt string `json:"prompt,omitempty"`

	// BackgroundTasks and AcceptsPrompts describe the running turn: how many
	// of its background tasks still run, and whether it takes prompts
	// meanwhile. The server fills them from the runner; they are not stored.
	// See specs/083-background-tasks.md.
	BackgroundTasks int  `json:"background_tasks,omitempty"`
	AcceptsPrompts  bool `json:"accepts_prompts,omitempty"`
}

// ValidFlag reports whether flag is a task mark, or "" for none.
func ValidFlag(flag string) bool {
	return flag == "" || flag == "star" || flag == "warn" || flag == "danger"
}

type Session struct {
	ID        string `json:"id"`
	ProjectID int64  `json:"project_id"`
	Title     string `json:"title"`
	Provider  string `json:"provider"`

	// AccountID is which subscription of that provider runs the turns, 0 for
	// the machine's own signed-in CLI. It travels with the provider because
	// the thread id below belongs to the account that opened it: the other
	// account cannot resume it. See 050-subscription-accounts.md.
	AccountID         int64  `json:"account_id"`
	ProviderSessionID string `json:"provider_session_id"`
	Model             string `json:"model"`
	Effort            string `json:"effort"`
	Permission        string `json:"permission"`
	Source            string `json:"source"`
	Status            string `json:"status"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
	LastActiveAt      int64  `json:"last_active_at"`

	// DoneAt is 0 while the session is open and the time it was ticked off
	// otherwise. Position is the order the project view was dragged into; 0
	// means never dragged, which sorts a new session to the top.
	DoneAt     int64 `json:"done_at"`
	Position   int64 `json:"position"`
	QueueCount int64 `json:"queue_count"`

	// BackgroundTasks and AcceptsPrompts describe the running turn, as on
	// SessionRef. Only session listings fill them; they are not stored.
	BackgroundTasks int  `json:"background_tasks,omitempty"`
	AcceptsPrompts  bool `json:"accepts_prompts,omitempty"`

	// Flag is the user's mark: "", "star", "warn" or "danger". The archived
	// list filters by it. See 098-task-flags.md.
	Flag string `json:"flag"`

	// ScheduleID is the schedule that spawned this session, or 0 for one
	// started by hand. It is the job's number on screen, drawn on the run so
	// the two are readable as parent and child. See 028-scheduled-jobs.md.
	ScheduleID int64 `json:"schedule_id"`

	// ParentID is set on a thread: the conversation it was opened from, at
	// AnchorMessageID, about AnchorQuote. Threads stay out of every task list
	// and are drawn under their message instead. OriginID is set on a task
	// spawned from a thread, naming that thread. See specs/092-threads.md.
	ParentID        string `json:"parent_id,omitempty"`
	AnchorMessageID int64  `json:"anchor_message_id,omitempty"`
	AnchorQuote     string `json:"anchor_quote,omitempty"`
	OriginID        string `json:"origin_id,omitempty"`

	// ProjectPrompt is the copy of the project's prompt this conversation was
	// opened with, taken when it accepted its first prompt and prepended to
	// the first prompt the provider was given. It is kept rather than looked
	// up so a later edit to the project does not rewrite what this
	// conversation was actually told. Empty means nothing was injected.
	ProjectPrompt string `json:"project_prompt,omitempty"`

	// ModeID is the mode the task opens with: ModeOfProject, ModeNone or a
	// mode's ID. It only matters until the first prompt; ModeTitle is then the
	// copy of the title that went in with ProjectPrompt, empty for none. See
	// 101-modes.md.
	ModeID    int64  `json:"mode_id"`
	ModeTitle string `json:"mode_title,omitempty"`

	// MovedFrom is the folder the provider's conversation last ran in, set
	// when the task moved to another worktree and cleared by its next turn.
	// WorktreeOffer is a worktree the task made and could move to. See
	// 104-worktrees.md.
	MovedFrom     string `json:"-"`
	WorktreeOffer string `json:"worktree_offer,omitempty"`

	// Denormalised for list views.
	ProjectName string `json:"project_name,omitempty"`
	ProjectPath string `json:"project_path,omitempty"`
	ProjectKind string `json:"project_kind,omitempty"`

	// Prompt is what the session was opened with, capped; the sidebar shows it
	// when a row is hovered. See firstPromptCol.
	Prompt string `json:"prompt,omitempty"`

	// Summary is what the task turned out to be: one line written from its
	// last reply when it was archived, drawn under the row in the project's
	// task list. Empty means nothing was written, which is every task archived
	// before there was a summary to write. See 051-task-outcomes.md.
	Summary string `json:"summary,omitempty"`
}

type QueuedMessage struct {
	ID        int64  `json:"id"`
	SessionID string `json:"session_id"`
	Prompt    string `json:"prompt"`
	Provider  string `json:"provider"`
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	CreatedAt int64  `json:"created_at"`

	// A prompt whose turn failed because the provider was away is held here
	// until RetryAt, keeping the CreatedAt it was accepted with so it goes
	// back to the place in the queue it left. RetryAt is 0 for a prompt that
	// is only waiting its turn; RetryError is the failure that put it back.
	// See 045-provider-outage-retry.md.
	RetryAt    int64  `json:"retry_at,omitempty"`
	RetryCount int64  `json:"retry_count,omitempty"`
	RetryError string `json:"retry_error,omitempty"`
}

// Mode is a way of working kept apart from any project: standing instructions
// a project or a task can open its conversations with. See 101-modes.md.
type Mode struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

// Schedule is a prompt plus a clock. Each time it comes due it starts a new
// session with the same prompt; it has no transcript, turns or provider thread
// of its own. See 028-scheduled-jobs.md.
type Schedule struct {
	ID         int64  `json:"id"`
	ProjectID  int64  `json:"project_id"`
	Title      string `json:"title"`
	Prompt     string `json:"prompt"`
	Provider   string `json:"provider"`
	AccountID  int64  `json:"account_id"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Permission string `json:"permission"`

	// FinishCondition, when set, is put before the prompt of every run. A
	// run that finds it true pauses the job. Empty means none.
	FinishCondition string `json:"finish_condition"`

	// ModeID is the mode every run opens with, as on a Session.
	ModeID int64 `json:"mode_id"`

	// Every is how the next run is worked out. IntervalMinutes carries the
	// whole X hours Y minutes for EveryInterval; AtMinute is minutes past
	// local midnight for the calendar forms. AnchorAt fixes the starting date,
	// weekly weekday and monthly day. WeekdayMask uses Sunday as bit 0.
	Every           string `json:"every"`
	IntervalMinutes int64  `json:"interval_minutes"`
	AtMinute        int64  `json:"at_minute"`
	DayInterval     int64  `json:"day_interval"`
	WeekdayMask     int64  `json:"weekday_mask"`
	AnchorAt        int64  `json:"anchor_at"`

	// Remaining is how many runs are left, -1 for forever. It goes down when a
	// run finishes, never when one is skipped.
	Remaining int64 `json:"remaining"`
	Paused    bool  `json:"paused"`
	NextRunAt int64 `json:"next_run_at"`
	CreatedAt int64 `json:"created_at"`

	// DoneAt is 0 while the schedule is open and the time it was archived
	// otherwise. Position orders the sidebar, as on a session.
	DoneAt   int64 `json:"done_at"`
	Position int64 `json:"position"`

	// Running means a session this schedule started is still in flight, which
	// is what turns the next run into a skip.
	Running bool `json:"running"`

	// Denormalised for list views, as on Session.
	ProjectName string `json:"project_name,omitempty"`
	ProjectPath string `json:"project_path,omitempty"`
}

// ScheduleRun is one fire of a schedule: the session it started, or a skip.
type ScheduleRun struct {
	ID         int64  `json:"id"`
	ScheduleID int64  `json:"schedule_id"`
	SessionID  string `json:"session_id"`
	Status     string `json:"status"`
	StartedAt  int64  `json:"started_at"`
	EndedAt    int64  `json:"ended_at"`

	// Count is how many fires this row stands for. Always 1, except a run of
	// skips: those collapse into the most recent skip row rather than adding a
	// new one, so a schedule stuck behind a slow run for three hours reads as
	// one line — a count and a time range — instead of one row per fire.
	Count int64 `json:"count"`

	// Title is the spawned session's title, so the runs list needs no request
	// per row. Empty for a skip, which has no session.
	Title string `json:"title,omitempty"`
}

type Turn struct {
	ID                int64   `json:"id"`
	SessionID         string  `json:"session_id"`
	Model             string  `json:"model"`
	Effort            string  `json:"effort"`
	StartedAt         int64   `json:"started_at"`
	EndedAt           int64   `json:"ended_at"`
	InputTokens       int64   `json:"input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	CacheReadTokens   int64   `json:"cache_read_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	CostUSD           float64 `json:"cost_usd"`
	EstimatedCostUSD  float64 `json:"estimated_cost_usd"`
	CostEstimateBasis string  `json:"cost_estimate_basis"`
	Status            string  `json:"status"`
	Error             string  `json:"error"`

	// ContextTokens is the size of the root agent's latest prompt during the
	// turn, not a sum over the task's root and child requests.
	ContextTokens int64 `json:"context_tokens"`
	// ContextIsMain distinguishes a provider-confirmed root prompt from
	// context values recorded before agent identity was available.
	ContextIsMain bool `json:"context_is_main"`
	// ContextWindow is the window the provider reported for this turn, or 0
	// when it reported none. See the migration that adds the column.
	ContextWindow int64 `json:"context_window"`

	// Providers that expose agent identity partition the task's aggregate
	// usage into the root conversation and delegated child agents. A false
	// UsageBreakdown leaves this turn unclassified.
	MainInputTokens          int64 `json:"main_input_tokens"`
	MainOutputTokens         int64 `json:"main_output_tokens"`
	MainCacheReadTokens      int64 `json:"main_cache_read_tokens"`
	MainCacheWriteTokens     int64 `json:"main_cache_write_tokens"`
	SubagentInputTokens      int64 `json:"subagent_input_tokens"`
	SubagentOutputTokens     int64 `json:"subagent_output_tokens"`
	SubagentCacheReadTokens  int64 `json:"subagent_cache_read_tokens"`
	SubagentCacheWriteTokens int64 `json:"subagent_cache_write_tokens"`
	SubagentCount            int64 `json:"subagent_count"`
	UsageBreakdown           bool  `json:"usage_breakdown"`

	// RateLimits is the subscription allowance the provider volunteered during
	// the turn, as the JSON the API serves, or empty when it volunteered none.
	RateLimits string `json:"rate_limits,omitempty"`
}

type Message struct {
	ID        int64  `json:"id"`
	SessionID string `json:"session_id"`
	TurnID    int64  `json:"turn_id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"created_at"`
	// Streaming marks the reply a running turn has not stored yet. Such a row
	// has no id: it only exists in a session read. See specs/004-ui.md, Live updates.
	Streaming bool `json:"streaming,omitempty"`
}

// Stats aggregates turns: every turn in a session, or every turn of every
// session in a project.
type Stats struct {
	Turns            int64   `json:"turns"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	DurationMS       int64   `json:"duration_ms"`

	// ContextTokens is the last turn's context size, carried here so the
	// prompt bar's gauge needs no second request. It is not summed.
	ContextTokens int64 `json:"context_tokens"`
	// ContextWindow is the window the provider last reported, which the gauge
	// prefers over the static per-model figure. 0 falls back to that figure.
	ContextWindow int64 `json:"context_window"`

	MainInputTokens          int64 `json:"main_input_tokens"`
	MainOutputTokens         int64 `json:"main_output_tokens"`
	MainCacheReadTokens      int64 `json:"main_cache_read_tokens"`
	MainCacheWriteTokens     int64 `json:"main_cache_write_tokens"`
	SubagentInputTokens      int64 `json:"subagent_input_tokens"`
	SubagentOutputTokens     int64 `json:"subagent_output_tokens"`
	SubagentCacheReadTokens  int64 `json:"subagent_cache_read_tokens"`
	SubagentCacheWriteTokens int64 `json:"subagent_cache_write_tokens"`
	SubagentCount            int64 `json:"subagent_count"`
	// UsageBreakdownTurns tells the UI whether the scoped zero values above
	// mean "none" or "the provider did not identify agents".
	UsageBreakdownTurns int64 `json:"usage_breakdown_turns"`
}

// ProjectStats is Stats over a whole project plus the session counts the
// project view shows. Sessions may run concurrently, so Running can exceed 1
// and DurationMS is summed agent time, not wall time.
type ProjectStats struct {
	Stats
	Sessions     int64 `json:"sessions"`
	Running      int64 `json:"running"`
	LastActiveAt int64 `json:"last_active_at"`
}

// DailyMetric is one UTC calendar day's project activity. A turn belongs to
// the day it started; its duration is still the whole agent time it consumed.
type DailyMetric struct {
	Date       string `json:"date"`
	Sessions   int64  `json:"sessions"`
	DurationMS int64  `json:"duration_ms"`
}

// Account is one subscription a provider can run under: an alias to
// recognise it by, and the directory its CLI keeps that login in. Home is
// never a credential — the CLI reads its own, as it always has. Id 0 is not
// an Account: it is the machine's own signed-in CLI, named in the UI as the
// system account. See 050-subscription-accounts.md.
type Account struct {
	ID       int64  `json:"id"`
	Provider string `json:"provider"`
	Alias    string `json:"alias"`
	Home     string `json:"home"`

	// IsDefault marks what a new task on this provider starts on. No flagged
	// row for a provider means the CLI's own login.
	IsDefault bool  `json:"is_default"`
	CreatedAt int64 `json:"created_at"`
}

type Star struct {
	Provider  string `json:"provider"`
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	Position  int64  `json:"position"`
	CreatedAt int64  `json:"created_at"`
}

// HiddenModelChoice is a subscription/provider group when Model is empty,
// or one model in that group otherwise. Rows are preferences for model
// pickers; they do not invalidate tasks that already use the choice.
type HiddenModelChoice struct {
	Provider  string `json:"provider"`
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
}

// ServerConfig is whether and where the desktop window's server is also
// exposed for a browser to reach, beyond the loopback connection the window
// itself uses. Host is blank and Port is 0 until ever saved; the caller
// fills those in with the app's own default rather than a second copy of it
// living here. See 043-exposed-server.md.
type ServerConfig struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`

	// The lock in front of that exposed listener, and nothing else: the
	// window's own connection never asks for it. An enabled lock requires a
	// password and, unless TOTPDisabled, an authenticator seed. Missing
	// required credentials block all sign-ins.
	// PasswordHash is bcrypt and never leaves the process; TOTPSecret has to
	// be readable, because Settings shows it as text and as a QR to pair
	// from. See 043-exposed-server.md.
	TOTPDisabled bool   `json:"-"`
	AuthEnabled  bool   `json:"auth_enabled"`
	PasswordHash string `json:"-"`
	TOTPSecret   string `json:"-"`

	// The public trycloudflare.com address, a third way in that needs no
	// open port. TunnelCredentials is the last tunnel handed out, as
	// quicktunnel's JSON, kept so the next start can ask for the same
	// address back; it holds that tunnel's secret and never leaves the
	// process. See 084-quick-tunnel.md.
	TunnelEnabled     bool   `json:"-"`
	TunnelCredentials string `json:"-"`

	// ScreenEnabled lets viewers and agents see and drive this machine's
	// screen. On by default on every machine. See
	// 096-screen.md.
	ScreenEnabled bool `json:"-"`
}

// Session status values. Waiting is idle with a reason: the session has a
// prompt it cannot run yet because the provider it needs is away, and the
// clock is what will start it. See 045-provider-outage-retry.md.
const (
	StatusIdle    = "idle"
	StatusRunning = "running"
	StatusError   = "error"
	StatusWaiting = "waiting"
)

// Recurrence kinds.
const (
	EveryPinned   = "pinned" // Saved prompt, only run by an explicit user action.
	EveryInterval = "interval"
	EveryDay      = "day"
	EveryDays     = "days"
	EveryWeekdays = "weekdays"
	EveryWeek     = "week"
	EveryMonth    = "month"
)

// Schedule run statuses. Interrupted is what a restart leaves behind: the run
// started, the process did not survive, and nobody can say it finished.
const (
	RunRunning     = "running"
	RunDone        = "done"
	RunError       = "error"
	RunInterrupted = "interrupted"
	// RunFinished is a run that found the job's finish condition true.
	RunFinished = "finished"
	RunSkipped  = "skipped"
)

// Message roles.
const (
	RoleUser            = "user"
	RoleAssistant       = "assistant"
	RoleThinking        = "thinking"
	RoleTool            = "tool"
	RoleBackground      = "background"
	RoleError           = "error"
	RoleAnswer          = "answer"
	RoleQuestion        = "question"
	RoleMoved           = "moved" // the folder the task moved to
	RoleAutomaticAnswer = "automatic_answer"
)
