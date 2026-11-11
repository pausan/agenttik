package claudecode

import (
	"encoding/json"
	"strings"

	"github.com/pausan/agenttik/app/internal/agent"
)

// envelope covers every line shape the CLI emits on stdout with
// --output-format stream-json. Unknown fields and unknown line types are
// ignored, so a CLI update adding events does not break parsing.
type envelope struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`

	SessionID string `json:"session_id"`
	// Subtask messages name the tool call that owns their child agent. Empty
	// means this line belongs to the main conversation.
	ParentToolUseID string `json:"parent_tool_use_id"`

	// type=stream_event
	Event *streamEvent `json:"event"`

	// type=assistant | user
	Message message `json:"message"`
	// type=user: a prompt from stdin, echoed back as the CLI starts on it.
	IsReplay bool `json:"isReplay"`

	// type=rate_limit_event
	RateLimitInfo *rateLimitInfo `json:"rate_limit_info"`

	// type=system, subtype=background_tasks_changed: every background task
	// still running.
	Tasks []backgroundTask `json:"tasks"`

	// type=system, subtype=task_started | task_updated | task_notification:
	// one background task starting, changing and ending.
	TaskID         string     `json:"task_id"`
	TaskType       string     `json:"task_type"`
	Description    string     `json:"description"`
	IsBackgrounded bool       `json:"is_backgrounded"`
	Patch          *taskPatch `json:"patch"`
	Status         string     `json:"status"`
	Summary        string     `json:"summary"`
	OutputFile     string     `json:"output_file"`

	// type=control_request | control_cancel_request
	RequestID string          `json:"request_id"`
	Request   *controlRequest `json:"request"`

	// type=result
	IsError      bool                  `json:"is_error"`
	Result       string                `json:"result"`
	TotalCostUSD float64               `json:"total_cost_usd"`
	Usage        usage                 `json:"usage"`
	ModelUsage   map[string]modelUsage `json:"modelUsage"`
}

type backgroundTask struct {
	TaskID      string `json:"task_id"`
	TaskType    string `json:"task_type"`
	Description string `json:"description"`
}

type taskPatch struct {
	Status  string `json:"status"`
	EndTime int64  `json:"end_time"`
}

// controlRequest is the CLI asking its host something mid-turn. The only one
// answered is can_use_tool: a tool call the permission mode did not settle.
type controlRequest struct {
	Subtype     string          `json:"subtype"`
	ToolName    string          `json:"tool_name"`
	DisplayName string          `json:"display_name"`
	Description string          `json:"description"`
	Input       json.RawMessage `json:"input"`
	// AgentID names the subagent that asks. Empty means the main agent.
	AgentID string `json:"agent_id"`
}

// controlResponse is the host's answer to a control_request, written to stdin.
type controlResponse struct {
	Type     string             `json:"type"`
	Response controlResponseRef `json:"response"`
}

type controlResponseRef struct {
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Response  any    `json:"response,omitempty"`
	Error     string `json:"error,omitempty"`
}

// permissionResult is can_use_tool's answer. Allowing hands the input back
// unchanged; the CLI requires it.
type permissionResult struct {
	Behavior     string          `json:"behavior"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
	Message      string          `json:"message,omitempty"`
}

// userInput is the prompt as a stream-json input line.
type userInput struct {
	Type            string      `json:"type"`
	Message         userMessage `json:"message"`
	ParentToolUseID *string     `json:"parent_tool_use_id"`
	SessionID       string      `json:"session_id"`
}

type userMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// modelUsage is the per-model breakdown on a result line. Only the window and
// the model's own name are read: the window is the CLI's own figure for the
// model it just ran, so it follows a 1M-context variant or an --autocompact
// ceiling without a code change here.
type modelUsage struct {
	ContextWindow  int64  `json:"contextWindow"`
	CanonicalModel string `json:"canonicalModel"`
}

// contextWindow is the window the CLI reported for the session's own model.
//
// A turn routinely runs more than one: auto mode classifies with a small
// model, and a subagent can use another again. Only the main conversation's
// window describes what the gauge measures, so the alias we asked for is
// matched against the canonical ids the CLI reports — a haiku session read
// against a 1M window looks far emptier than it is. The largest window is the
// fallback when nothing matches, so an unrecognised alias never shrinks the
// gauge below the conversation's real ceiling.
func (e envelope) contextWindow(model string) int64 {
	alias := strings.ToLower(model)
	// "opus[1m]" and friends name a variant of the same alias.
	if i := strings.IndexByte(alias, '['); i > 0 {
		alias = alias[:i]
	}
	var mine, largest int64
	for id, m := range e.ModelUsage {
		if m.ContextWindow > largest {
			largest = m.ContextWindow
		}
		if alias == "" || m.ContextWindow <= mine {
			continue
		}
		if strings.Contains(strings.ToLower(m.CanonicalModel), alias) ||
			strings.Contains(strings.ToLower(id), alias) {
			mine = m.ContextWindow
		}
	}
	if mine > 0 {
		return mine
	}
	return largest
}

// rateLimitInfo is the subscription allowance the CLI volunteers on a
// rate_limit_event line. It describes one bucket — whichever is nearest its
// ceiling — not the whole allowance, and only arrives once a turn has crossed
// a warning threshold.
type rateLimitInfo struct {
	Status         string  `json:"status"`
	RateLimitType  string  `json:"rateLimitType"`
	Utilization    float64 `json:"utilization"`
	ResetsAt       int64   `json:"resetsAt"`
	IsUsingOverage bool    `json:"isUsingOverage"`
}

// windowLabels names the buckets the CLI reports. The event carries no window
// duration, so the type is the only thing to label it with; an unseen type is
// shown as it arrived rather than guessed at.
var windowLabels = map[string]string{
	"five_hour": "5-hour",
	"seven_day": "Weekly",
	"session":   "Session",
	"weekly":    "Weekly",
	"overage":   "Overage",
}

// limits converts one rate_limit_event into the shape every provider reports
// its allowance in. Utilization is a fraction; the panel reads percent.
func (r rateLimitInfo) limits() []agent.RateLimit {
	label := windowLabels[r.RateLimitType]
	if label == "" && r.RateLimitType != "" {
		label = strings.ToUpper(r.RateLimitType[:1]) + strings.ReplaceAll(r.RateLimitType[1:], "_", " ")
	}
	if label == "" {
		label = "Allowance"
	}
	return []agent.RateLimit{{
		LimitID:     r.RateLimitType,
		LimitName:   label,
		ReachedType: reachedType(r),
		Primary: &agent.RateLimitWindow{
			Label:       label,
			UsedPercent: r.Utilization * 100,
			ResetsAt:    r.ResetsAt,
		},
	}}
}

// reachedType turns the CLI's own status into the note the panel shows. Only a
// state worth reading about is returned; the ordinary case says nothing.
func reachedType(r rateLimitInfo) string {
	switch {
	case r.IsUsingOverage:
		return "using overage"
	case r.Status == "allowed":
		return ""
	default:
		return r.Status
	}
}

type message struct {
	Content contentBlocks `json:"content"`
	Usage   usage         `json:"usage"`
}

// contentBlocks also accepts a plain string, which is how an echoed prompt
// carries its text: it decodes to one text block.
type contentBlocks []contentBlock

func (c *contentBlocks) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*c = contentBlocks{{Type: "text", Text: text}}
		return nil
	}
	return json.Unmarshal(data, (*[]contentBlock)(c))
}

// text is the blocks' text, which for an echoed prompt is the prompt.
func (c contentBlocks) text() string {
	var b strings.Builder
	for _, block := range c {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`

	// tool_use
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`

	// tool_result
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type streamEvent struct {
	Type  string `json:"type"`
	Delta *delta `json:"delta"`
}

type delta struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
}

type usage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

// contextTokens is how much of the model's window one request filled: the
// prompt, whether it was cached or sent again.
func (u usage) contextTokens() int64 {
	return u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

func (u *usage) add(o usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheReadInputTokens += o.CacheReadInputTokens
	u.CacheCreationInputTokens += o.CacheCreationInputTokens
}

func (u usage) hasTokens() bool {
	return u.InputTokens != 0 || u.OutputTokens != 0 ||
		u.CacheReadInputTokens != 0 || u.CacheCreationInputTokens != 0
}
