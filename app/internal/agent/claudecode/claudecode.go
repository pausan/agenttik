// Package claudecode drives the locally installed Claude Code CLI.
//
// agenttik never touches subscription credentials: the CLI authenticates with
// whatever account is already configured in ~/.claude.
package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/process"
)

// Binary is the CLI we shell out to. A variable so tests can point at a fake.
var Binary = "claude"

type Provider struct{ cache modelCache }

func New() *Provider { return &Provider{} }

func (p *Provider) Name() string        { return "claude" }
func (p *Provider) DisplayName() string { return "Claude Code" }

// CanFork is true: `--resume <id> --fork-session` copies a conversation.
func (p *Provider) CanFork() bool { return true }

// MoveConversation has nothing to do: `--resume` finds a conversation from any
// worktree of its repository, and goes on in the folder it is run from.
func (p *Provider) MoveConversation(_ context.Context, _, id, _ string) (string, error) {
	return id, nil
}

func (p *Provider) Efforts() []string {
	return []string{"low", "medium", "high", "xhigh", "max"}
}

// SmallModel is the smallest Claude model the app offers. Naming a session and
// summarising a finished one are one-shot requests, so neither needs the model
// chosen for its real turns.
func (p *Provider) SmallModel() (model, effort string) {
	return "haiku", "low"
}

func (p *Provider) Available() error {
	if _, err := exec.LookPath(Binary); err != nil {
		return fmt.Errorf("%s not found on PATH: %w", Binary, err)
	}
	return nil
}

// permissionFlag maps our posture onto the CLI's --permission-mode.
//
// Workspace uses `auto`, not `acceptEdits`. Both auto-approve file edits, but
// acceptEdits still asks before running every command, which would put each
// build and test to the user. `auto` is the mode the IDE extensions use for
// their Auto setting: it approves ordinary work and asks only about the
// genuinely destructive things, as approval events (082-tool-approvals.md).
//
// A guarded project uses `default`, which asks before edits and before any
// command the CLI does not class as read-only. A manual one adds an `ask`
// rule that extends that to every command, `ls` and `find` included. In both,
// Read, Grep and Glob run without asking.
func permissionFlag(p agent.Permission, runMode string) []string {
	if p.Valid() != agent.PermissionPlan {
		switch runMode {
		case agent.RunGuarded:
			return []string{"--permission-mode", "default"}
		case agent.RunManual:
			return []string{"--permission-mode", "default", "--settings", `{"permissions":{"ask":["Bash"]}}`}
		}
	}
	switch p.Valid() {
	case agent.PermissionPlan:
		return []string{"--permission-mode", "plan"}
	case agent.PermissionFull:
		return []string{"--dangerously-skip-permissions"}
	default:
		return []string{"--permission-mode", "auto"}
	}
}

// buildArgs is separated from Run so the flag mapping can be unit tested.
// agentsPath is the file the modes were written to, empty when the turn offers
// none or the file could not be written.
func buildArgs(req agent.TurnRequest, agentsPath string) []string {
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--verbose",
	}
	if !req.Isolated {
		// Task turns take their prompt and approval answers as JSON lines, and
		// the CLI asks over stdout about any tool call the permission mode
		// does not settle. See 082-tool-approvals.md.
		args = append(args, "--input-format", "stream-json", "--permission-prompt-tool", "stdio",
			"--replay-user-messages")
	}
	if req.Isolated {
		args = append(args, "--no-session-persistence", "--safe-mode", "--setting-sources", "user")
		// Metadata requests cannot use tools. Conflict resolution explicitly
		// allows workspace edits while still avoiding session persistence.
		if req.Permission != agent.PermissionWorkspace && req.Permission != agent.PermissionFull {
			args = append(args, "--tools", "")
		}
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	args = append(args, permissionFlag(req.Permission, req.RunMode)...)
	if agentsPath != "" && !req.Isolated {
		// Given on every turn: the definitions live in the process, not in
		// the conversation it resumes. Under `-p` the flag takes the path to
		// the JSON, which keeps a library of long modes off a command line
		// that Windows caps at 32,767 characters, escaping included.
		args = append(args, "--agents", agentsPath)
	}
	if req.ProviderSessionID != "" {
		args = append(args, "--resume", req.ProviderSessionID)
	} else if req.ForkFrom != "" {
		// A copy of that conversation under a new id, which the CLI picks
		// and reports when the turn starts.
		args = append(args, "--resume", req.ForkFrom, "--fork-session")
	} else if req.SessionID != "" {
		// First turn: we pick the id so ours and the CLI's agree.
		args = append(args, "--session-id", req.SessionID)
	}
	return args
}

// buildEnv picks the subscription that answers the turn and makes MCP servers
// ready before it starts. Under `-p` the CLI connects them in the background by
// default, so a claude.ai connector still connecting when the first request
// goes out looks disconnected to the model for the whole turn. Waiting is
// capped by the CLI's MCP_CONNECT_TIMEOUT_MS (5s by default). Metadata requests
// use no tools and skip the wait; a value the user set wins.
func buildEnv(req agent.TurnRequest) []string {
	// Nil for the machine's own login, which is exec's "inherit mine".
	env := agent.HomeEnv(HomeVar, req.AccountHome)
	if req.Isolated {
		return env
	}
	if _, set := os.LookupEnv("MCP_CONNECTION_NONBLOCKING"); set {
		return env
	}
	if env == nil {
		env = os.Environ()
	}
	return append(env, "MCP_CONNECTION_NONBLOCKING=0")
}

// writeAgents puts the modes a turn offers as subagents in a file for the CLI
// to read at startup, and answers with its path. The caller removes it once
// the turn is over: the CLI reads it some time after the process starts.
func writeAgents(subagents []agent.Subagent) (string, error) {
	agents := make(map[string]agent.Subagent, len(subagents))
	for _, a := range subagents {
		agents[a.Name] = a
	}
	data, err := json.Marshal(agents)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "agenttik-agents-*.json")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (p *Provider) Run(ctx context.Context, req agent.TurnRequest) (<-chan agent.Event, error) {
	if err := p.Available(); err != nil {
		return nil, err
	}
	if err := req.CheckWorkDir(); err != nil {
		return nil, err
	}
	// A file that cannot be written costs the turn its subagents, not the turn.
	var agentsPath string
	if len(req.Subagents) > 0 && !req.Isolated {
		if path, err := writeAgents(req.Subagents); err == nil {
			agentsPath = path
		}
	}
	cmd, stdin, stdout, stderr, err := start(req, agentsPath)
	if err != nil {
		if agentsPath != "" {
			os.Remove(agentsPath)
		}
		return nil, err
	}
	var h *host
	if stdin != nil {
		h = &host{w: stdin}
		// Written beside the stdout reader: a long prompt can fill the pipe
		// before the CLI starts reading, and stdout must keep draining.
		go h.sendPrompt(req.Prompt)
	}

	events := make(chan agent.Event, 64)
	go func() {
		defer close(events)
		if agentsPath != "" {
			defer os.Remove(agentsPath)
		}

		// Kill the whole process group when the caller cancels.
		done := make(chan struct{})
		var once sync.Once
		stop := func() { once.Do(func() { close(done) }) }
		go func() {
			select {
			case <-ctx.Done():
				process.Terminate(cmd.Process)
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					process.Kill(cmd.Process)
				}
			case <-done:
			}
		}()
		defer stop()

		parse(stdout, req.Model, h, events)
		if h != nil {
			h.close()
		}

		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			events <- agent.Event{Type: agent.EventError, Text: msg}
		}
	}()
	return events, nil
}

// start recreates the command once when the CLI disappears between LookPath
// and exec. Claude Code replaces its versioned executable while updating, so a
// short ENOENT window should not fail an otherwise valid turn.
//
// stdin is nil for an isolated request, whose prompt is the whole of its
// input; a task turn's caller writes the prompt and answers through it.
func start(req agent.TurnRequest, agentsPath string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, *strings.Builder, error) {
	for attempt := 0; attempt < 2; attempt++ {
		cmd := exec.Command(Binary, buildArgs(req, agentsPath)...)
		cmd.Dir = req.WorkDir
		cmd.Env = buildEnv(req)
		// The prompt goes in on stdin, never as an argv element.
		var stdin io.WriteCloser
		if req.Isolated {
			cmd.Stdin = strings.NewReader(req.Prompt)
		} else {
			var err error
			if stdin, err = cmd.StdinPipe(); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("stdin pipe: %w", err)
			}
		}
		// Own process group so cancelling kills the CLI's children too.
		process.Configure(cmd)

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("stdout pipe: %w", err)
		}
		var stderr strings.Builder
		cmd.Stderr = &stderr

		err = cmd.Start()
		if err == nil {
			return cmd, stdin, stdout, &stderr, nil
		}
		stdout.Close()
		if stdin != nil {
			stdin.Close()
		}
		if attempt == 0 && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return nil, nil, nil, nil, fmt.Errorf("start %s: %w", Binary, err)
	}
	panic("unreachable")
}

// parse turns the CLI's JSONL stream into provider-neutral events. model is
// the alias the turn asked for, which the result line's per-model breakdown is
// read against. h is nil for an isolated request, which is never asked
// anything.
func parse(r io.Reader, model string, h *host, out chan<- agent.Event) {
	br := bufio.NewReaderSize(r, 64*1024)
	p := streamParser{model: model, host: h, subagents: make(map[string]struct{})}
	for {
		line, err := readLine(br)
		if len(line) > 0 {
			p.handleLine(line, out)
		}
		if err != nil {
			return
		}
	}
}

type streamParser struct {
	model string
	host  *host
	// tasks are the background tasks this turn started, by task id, as last
	// reported to the runner.
	tasks         map[string]*agent.BackgroundTask
	total         usage
	main          usage
	subagentsUsed usage
	subagents     map[string]struct{}
	contextTokens int64
	hasBreakdown  bool
	// followUp is offered as a background task starts, and on every reply
	// that leaves the turn open.
	followUp *agent.FollowUp
	// endedBefore is how many tasks had ended as the reply started (init),
	// so its result can tell whether one ended during it.
	endedBefore int
}

// readLine reads one line of any length, which matters because tool results
// arrive as single very long JSON lines.
func readLine(br *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		buf = append(buf, chunk...)
		if err != nil {
			return buf, err
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

func (p *streamParser) handleLine(line []byte, out chan<- agent.Event) {
	var env envelope
	if err := json.Unmarshal(line, &env); err != nil {
		// Non-JSON noise on stdout is not fatal; skip it.
		return
	}
	switch env.Type {
	case "system":
		switch env.Subtype {
		case "init":
			// Every reply starts here, one answering a held-back task
			// notification included: its result decides about stdin. A task
			// that ended before it is what woke the agent, not held back.
			if p.host != nil {
				p.host.disarm()
			}
			_, p.endedBefore = p.taskCounts()
			if env.SessionID != "" {
				out <- agent.Event{Type: agent.EventSessionStarted, ProviderSessionID: env.SessionID}
			}
		case "background_tasks_changed":
			p.backgroundChanged(env.Tasks, out)
		case "task_started":
			if env.IsBackgrounded {
				p.startTask(backgroundTask{env.TaskID, env.TaskType, env.Description}, out)
			}
		case "task_updated":
			if t := p.tasks[env.TaskID]; t != nil && env.Patch != nil {
				if env.Patch.Status != "" {
					t.Status = taskStatus(env.Patch.Status)
				}
				if env.Patch.EndTime > 0 {
					t.EndedAt = env.Patch.EndTime
				}
				out <- agent.BackgroundEvent(*t)
			}
		case "task_notification":
			if t := p.tasks[env.TaskID]; t != nil {
				if env.Status != "" {
					t.Status = taskStatus(env.Status)
				}
				if t.EndedAt == 0 && t.Status != "running" {
					t.EndedAt = time.Now().UnixMilli()
				}
				t.Summary, t.OutputFile = env.Summary, env.OutputFile
				out <- agent.BackgroundEvent(*t)
			}
		}
	case "stream_event":
		handleStreamEvent(env.Event, out)
	case "control_request":
		p.handleControl(env, out)
	case "control_cancel_request":
		// The CLI stopped waiting, so nobody should still be asked.
		if env.RequestID != "" {
			out <- agent.Event{Type: agent.EventApprovalResolved, Approval: &agent.Approval{ID: env.RequestID}}
		}
	case "rate_limit_event":
		// The CLI volunteers its own subscription allowance here. The reading
		// is stored and shown with its age, and stands in when /usage fails.
		if env.RateLimitInfo != nil {
			if limits := env.RateLimitInfo.limits(); len(limits) > 0 {
				out <- agent.Event{Type: agent.EventLimits, Limits: limits}
			}
		}
	case "assistant":
		// Every assistant message names the prompt that produced it. Only a
		// root message moves the main context gauge; child-agent prompts have
		// independent windows and used to make this ring jump to a false 100%.
		if n := env.Message.Usage.contextTokens(); n > 0 && env.ParentToolUseID == "" {
			p.contextTokens = n
			out <- agent.Event{Type: agent.EventUsage, Usage: &agent.Usage{ContextTokens: n}}
		}
		p.addUsage(env.ParentToolUseID, env.Message.Usage)
		// Text already arrived as deltas; take only tool calls from here.
		for _, b := range env.Message.Content {
			if b.Type == "tool_use" {
				out <- agent.Event{Type: agent.EventToolUse, Tool: &agent.ToolEvent{
					ID: b.ID, Name: b.Name, Input: string(b.Input), Subagent: env.ParentToolUseID != ""}}
			}
		}
	case "user":
		if env.IsReplay {
			if p.host != nil {
				for _, taken := range p.host.took(env.Message.Content.text()) {
					out <- agent.Event{Type: taken}
				}
			}
			return
		}
		for _, b := range env.Message.Content {
			if b.Type == "tool_result" {
				out <- agent.Event{Type: agent.EventToolResult, Tool: &agent.ToolEvent{
					ID: b.ToolUseID, Output: flatten(b.Content), IsError: b.IsError}}
			}
		}
	case "result":
		if env.IsError {
			msg := env.Result
			if msg == "" {
				msg = env.Subtype
			}
			out <- agent.Event{Type: agent.EventError, Text: msg}
		}
		// Each reply's result counts only its own tokens, while its cost is
		// the whole process's so far. The last done carries the turn's totals.
		p.total.add(env.Usage)
		usage := agent.Usage{
			InputTokens:              p.total.InputTokens,
			OutputTokens:             p.total.OutputTokens,
			CacheReadTokens:          p.total.CacheReadInputTokens,
			CacheWriteTokens:         p.total.CacheCreationInputTokens,
			CostUSD:                  env.TotalCostUSD,
			ContextTokens:            p.contextTokens,
			ContextWindow:            env.contextWindow(p.model),
			MainInputTokens:          p.main.InputTokens,
			MainOutputTokens:         p.main.OutputTokens,
			MainCacheReadTokens:      p.main.CacheReadInputTokens,
			MainCacheWriteTokens:     p.main.CacheCreationInputTokens,
			SubagentInputTokens:      p.subagentsUsed.InputTokens,
			SubagentOutputTokens:     p.subagentsUsed.OutputTokens,
			SubagentCacheReadTokens:  p.subagentsUsed.CacheReadInputTokens,
			SubagentCacheWriteTokens: p.subagentsUsed.CacheCreationInputTokens,
			SubagentCount:            int64(len(p.subagents)),
			UsageBreakdown:           p.hasBreakdown,
		}
		done := agent.Event{Type: agent.EventDone, Usage: &usage}
		// Closing stdin is what lets a stream-json CLI exit instead of
		// waiting for another prompt. It also kills the background tasks the
		// agent said it would wait for, so stdin stays open until a reply
		// ends with none running and no prompt waiting (keepOpen says for how
		// long one is waited for). Meanwhile the turn
		// takes the user's prompts.
		running, ended := p.taskCounts()
		held := ended > p.endedBefore
		if p.host != nil && p.host.keepOpen(running > 0, held) {
			done.FollowUp = p.takesPrompts()
		}
		out <- done
	}
}

// taskCounts counts the tasks still running and those that ended. A task
// list and individual status updates describe the same tasks; their latest
// states are used so a missing list refresh cannot leave a stale count.
// Unknown states count as running rather than risk interrupting active work.
func (p *streamParser) taskCounts() (running, ended int) {
	for _, t := range p.tasks {
		switch t.Status {
		case "completed", "failed", "stopped":
			ended++
		default:
			running++
		}
	}
	return running, ended
}

// backgroundChanged reconciles the CLI's list of running background tasks
// with ours: a new one has started, and one that left the list has ended. How
// it ended follows in task_notification.
func (p *streamParser) backgroundChanged(running []backgroundTask, out chan<- agent.Event) {
	listed := make(map[string]bool, len(running))
	for _, bt := range running {
		listed[bt.TaskID] = true
		p.startTask(bt, out)
		if t := p.tasks[bt.TaskID]; t != nil && t.Status != "running" {
			t.Status, t.EndedAt, t.Summary = "running", 0, ""
			out <- agent.BackgroundEvent(*t)
		}
	}
	for id, t := range p.tasks {
		if !listed[id] && t.Status != "completed" && t.Status != "failed" && t.Status != "stopped" {
			t.Status, t.EndedAt = "completed", time.Now().UnixMilli()
			out <- agent.BackgroundEvent(*t)
		}
	}
}

// startTask reports a background task the first time it is seen.
func (p *streamParser) startTask(bt backgroundTask, out chan<- agent.Event) {
	if bt.TaskID == "" || p.tasks[bt.TaskID] != nil {
		return
	}
	if p.tasks == nil {
		p.tasks = make(map[string]*agent.BackgroundTask)
	}
	kind := "agent"
	if bt.TaskType == "local_bash" {
		kind = "shell"
	}
	t := &agent.BackgroundTask{ID: bt.TaskID, Kind: kind, Description: bt.Description,
		Status: "running", StartedAt: time.Now().UnixMilli()}
	p.tasks[bt.TaskID] = t
	ev := agent.BackgroundEvent(*t)
	// The CLI takes a prompt written while it replies between two tool calls,
	// or once the reply ends, and interrupts nothing.
	ev.FollowUp = p.takesPrompts()
	out <- ev
}

// takesPrompts is how the turn is handed more prompts, nil once its input is
// closed.
func (p *streamParser) takesPrompts() *agent.FollowUp {
	if p.host == nil || p.host.isClosed() {
		return nil
	}
	if p.followUp == nil {
		p.followUp = agent.NewFollowUp(p.host.sendUser)
	}
	return p.followUp
}

// taskStatus maps the CLI's task states onto agenttik's. Unknown ones pass
// through.
func taskStatus(s string) string {
	switch s {
	case "pending":
		return "running"
	case "killed":
		return "stopped"
	}
	return s
}

func (p *streamParser) addUsage(parentToolUseID string, u usage) {
	if !u.hasTokens() {
		return
	}
	p.hasBreakdown = true
	dst := &p.main
	if parentToolUseID != "" {
		dst = &p.subagentsUsed
		p.subagents[parentToolUseID] = struct{}{}
	}
	dst.add(u)
}

func handleStreamEvent(ev *streamEvent, out chan<- agent.Event) {
	if ev == nil || ev.Type != "content_block_delta" || ev.Delta == nil {
		return
	}
	switch ev.Delta.Type {
	case "text_delta":
		if ev.Delta.Text != "" {
			out <- agent.Event{Type: agent.EventText, Text: ev.Delta.Text}
		}
	case "thinking_delta":
		if ev.Delta.Thinking != "" {
			out <- agent.Event{Type: agent.EventThinking, Text: ev.Delta.Thinking}
		}
	}
}

// flatten renders a tool_result body, which is either a plain string or an
// array of content blocks.
func flatten(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var b strings.Builder
		for _, blk := range blocks {
			b.WriteString(blk.Text)
		}
		return b.String()
	}
	return string(raw)
}
