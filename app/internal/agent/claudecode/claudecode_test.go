package claudecode

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
)

func TestBuildArgsFirstTurnPicksSessionID(t *testing.T) {
	args := buildArgs(agent.TurnRequest{
		SessionID: "abc", Model: "opus", Effort: "high",
		Permission: agent.PermissionWorkspace}, "")
	got := strings.Join(args, " ")
	for _, want := range []string{
		"--output-format stream-json", "--include-partial-messages",
		"--model opus", "--effort high",
		"--permission-mode auto", "--session-id abc",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("args %q missing %q", got, want)
		}
	}
	if strings.Contains(got, "--resume") {
		t.Errorf("first turn must not resume: %q", got)
	}
}

func TestBuildArgsResumesWithProviderSessionID(t *testing.T) {
	args := buildArgs(agent.TurnRequest{SessionID: "abc", ProviderSessionID: "xyz"}, "")
	got := strings.Join(args, " ")
	if !strings.Contains(got, "--resume xyz") {
		t.Errorf("args %q should resume xyz", got)
	}
	if strings.Contains(got, "--session-id") {
		t.Errorf("resume must not also set --session-id: %q", got)
	}
}

// A thread's first turn copies its conversation; later turns resume the copy.
func TestBuildArgsForksOnFirstTurn(t *testing.T) {
	got := strings.Join(buildArgs(agent.TurnRequest{SessionID: "abc", ForkFrom: "parent"}, ""), " ")
	if !strings.Contains(got, "--resume parent --fork-session") || strings.Contains(got, "--session-id") {
		t.Errorf("first turn should fork parent without picking an id: %q", got)
	}
	got = strings.Join(buildArgs(agent.TurnRequest{SessionID: "abc", ProviderSessionID: "copy", ForkFrom: "parent"}, ""), " ")
	if !strings.Contains(got, "--resume copy") || strings.Contains(got, "--fork-session") {
		t.Errorf("later turn should resume the copy: %q", got)
	}
}

func TestBuildEnvWaitsForMCPServers(t *testing.T) {
	t.Setenv("MCP_CONNECTION_NONBLOCKING", "")
	os.Unsetenv("MCP_CONNECTION_NONBLOCKING")
	if !slices.Contains(buildEnv(agent.TurnRequest{}), "MCP_CONNECTION_NONBLOCKING=0") {
		t.Error("turns should wait for MCP servers")
	}
	if env := buildEnv(agent.TurnRequest{AccountHome: "/x"}); !slices.Contains(env, "MCP_CONNECTION_NONBLOCKING=0") ||
		!slices.Contains(env, HomeVar+"=/x") {
		t.Errorf("account turn env missing home or MCP wait: %v", env)
	}
	if env := buildEnv(agent.TurnRequest{Isolated: true}); env != nil {
		t.Errorf("metadata requests should inherit the env untouched: %v", env)
	}
	t.Setenv("MCP_CONNECTION_NONBLOCKING", "1")
	if env := buildEnv(agent.TurnRequest{}); env != nil {
		t.Errorf("a user-set value should win: %v", env)
	}
}

func TestPermissionMapping(t *testing.T) {
	cases := map[agent.Permission]string{
		agent.PermissionPlan:      "--permission-mode plan",
		agent.PermissionWorkspace: "--permission-mode auto",
		agent.PermissionFull:      "--dangerously-skip-permissions",
		agent.Permission("junk"):  "--permission-mode auto",
	}
	for perm, want := range cases {
		got := strings.Join(permissionFlag(perm, agent.RunAuto), " ")
		if got != want {
			t.Errorf("permission %q -> %q, want %q", perm, got, want)
		}
	}
	// Guarded asks before changes, manual before every command; plan stays plan.
	for mode, asking := range map[string]string{
		agent.RunGuarded: "--permission-mode default",
		agent.RunManual:  `--permission-mode default --settings {"permissions":{"ask":["Bash"]}}`,
	} {
		for perm, want := range map[agent.Permission]string{
			agent.PermissionPlan: "--permission-mode plan", agent.PermissionWorkspace: asking, agent.PermissionFull: asking,
		} {
			if got := strings.Join(permissionFlag(perm, mode), " "); got != want {
				t.Errorf("%s %q -> %q, want %q", mode, perm, got, want)
			}
		}
	}
}

// A representative stream, in the order the CLI emits it.
const sampleStream = `{"type":"system","subtype":"init","session_id":"sess-1","model":"opus"}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hmm"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":" world"}}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/x"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"file body"}]}}
not json at all
{"type":"result","subtype":"success","total_cost_usd":0.25,"usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":7,"cache_creation_input_tokens":2}}
`

func collect(t *testing.T, stream string) []agent.Event {
	t.Helper()
	out := make(chan agent.Event, 64)
	parse(strings.NewReader(stream), "opus", nil, out)
	close(out)
	var got []agent.Event
	for ev := range out {
		got = append(got, ev)
	}
	return got
}

func TestParseStream(t *testing.T) {
	got := collect(t, sampleStream)
	want := []agent.EventType{
		agent.EventSessionStarted, agent.EventThinking,
		agent.EventText, agent.EventText,
		agent.EventToolUse, agent.EventToolResult, agent.EventDone,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Type != w {
			t.Errorf("event %d: got %q, want %q", i, got[i].Type, w)
		}
	}
	if got[0].ProviderSessionID != "sess-1" {
		t.Errorf("session id = %q", got[0].ProviderSessionID)
	}
	if got[2].Text+got[3].Text != "Hello world" {
		t.Errorf("text = %q", got[2].Text+got[3].Text)
	}
	if got[4].Tool.Name != "Read" {
		t.Errorf("tool name = %q", got[4].Tool.Name)
	}
	if got[5].Tool.Output != "file body" {
		t.Errorf("tool output = %q", got[5].Tool.Output)
	}
	u := got[6].Usage
	if u == nil || u.InputTokens != 10 || u.OutputTokens != 3 ||
		u.CacheReadTokens != 7 || u.CacheWriteTokens != 2 || u.CostUSD != 0.25 {
		t.Errorf("usage = %+v", u)
	}
}

func TestParseToolResultBlocks(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}]}}`
	got := collect(t, line+"\n")
	if len(got) != 1 || got[0].Tool.Output != "ab" {
		t.Errorf("got %+v", got)
	}
}

func TestParseResultError(t *testing.T) {
	line := `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"boom"}`
	got := collect(t, line+"\n")
	if len(got) != 2 || got[0].Type != agent.EventError || got[0].Text != "boom" {
		t.Fatalf("got %+v", got)
	}
	if got[1].Type != agent.EventDone {
		t.Errorf("error result must still finish the turn, got %q", got[1].Type)
	}
}

func TestParseHandlesVeryLongLine(t *testing.T) {
	big := strings.Repeat("x", 300_000)
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` + big + `"}]}}`
	got := collect(t, line+"\n")
	if len(got) != 1 || len(got[0].Tool.Output) != len(big) {
		t.Fatalf("long line truncated: got %d events", len(got))
	}
}

// The context gauge needs the size of one prompt, so an assistant message's
// own usage is reported separately from the turn's totals in the result.
func TestParseAssistantUsageIsContextOnly(t *testing.T) {
	line := `{"type":"assistant","message":{"usage":{"input_tokens":12,"output_tokens":40,` +
		`"cache_read_input_tokens":30000,"cache_creation_input_tokens":500},"content":[]}}`
	got := collect(t, line+"\n")
	if len(got) != 1 || got[0].Type != agent.EventUsage {
		t.Fatalf("got %+v", got)
	}
	if n := got[0].Usage.ContextTokens; n != 30512 {
		t.Errorf("context tokens = %d, want 30512", n)
	}
	if got[0].Usage.OutputTokens != 0 {
		t.Errorf("mid-turn usage must not carry turn totals: %+v", got[0].Usage)
	}
}

func TestParseAssistantWithoutUsageEmitsNothing(t *testing.T) {
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`
	if got := collect(t, line+"\n"); len(got) != 0 {
		t.Errorf("got %+v, want no events", got)
	}
}

func TestParseSeparatesSubagentUsageFromMainContext(t *testing.T) {
	stream := `{"type":"assistant","message":{"usage":{"input_tokens":10,"output_tokens":2,` +
		`"cache_read_input_tokens":100,"cache_creation_input_tokens":5},"content":[]}}` + "\n" +
		`{"type":"assistant","parent_tool_use_id":"agent-1","message":{"usage":{` +
		`"input_tokens":20,"output_tokens":4,"cache_read_input_tokens":200,` +
		`"cache_creation_input_tokens":6},"content":[]}}` + "\n" +
		`{"type":"assistant","parent_tool_use_id":"agent-1","message":{"usage":{` +
		`"input_tokens":30,"output_tokens":5,"cache_read_input_tokens":300,` +
		`"cache_creation_input_tokens":7},"content":[]}}` + "\n" +
		`{"type":"result","usage":{"input_tokens":60,"output_tokens":11,` +
		`"cache_read_input_tokens":600,"cache_creation_input_tokens":18}}` + "\n"

	got := collect(t, stream)
	if len(got) != 2 || got[0].Type != agent.EventUsage || got[1].Type != agent.EventDone {
		t.Fatalf("got %+v", got)
	}
	if got[0].Usage.ContextTokens != 115 {
		t.Errorf("main context = %d, want 115", got[0].Usage.ContextTokens)
	}
	u := got[1].Usage
	if u.ContextTokens != 115 || u.MainInputTokens != 10 || u.MainOutputTokens != 2 ||
		u.MainCacheReadTokens != 100 || u.MainCacheWriteTokens != 5 ||
		u.SubagentInputTokens != 50 || u.SubagentOutputTokens != 9 ||
		u.SubagentCacheReadTokens != 500 || u.SubagentCacheWriteTokens != 13 ||
		u.SubagentCount != 1 || !u.UsageBreakdown {
		t.Errorf("usage = %+v", u)
	}
}

func TestIsolatedConflictResolutionAllowsTools(t *testing.T) {
	for _, permission := range []agent.Permission{agent.PermissionPlan, agent.PermissionWorkspace} {
		args := buildArgs(agent.TurnRequest{Isolated: true, Permission: permission}, "")
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "--no-session-persistence") {
			t.Fatal(args)
		}
		hasToolsFlag := false
		for _, arg := range args {
			if arg == "--tools" {
				hasToolsFlag = true
			}
		}
		if hasToolsFlag != (permission == agent.PermissionPlan) {
			t.Fatal(args)
		}
	}
}

// pipe is a stdin stand-in that records what the host writes.
type pipe struct {
	bytes.Buffer
	closed bool
}

func (p *pipe) Close() error { p.closed = true; return nil }

func (p *pipe) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(p.String()), "\n") {
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("host wrote %q: %v", line, err)
		}
		out = append(out, v)
	}
	return out
}

const approvalStream = `{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"mcp__claude_ai_Linear__create_issue","display_name":"Linear: create_issue","description":"Create an issue","input":{"title":"Bug"}}}
{"type":"control_request","request_id":"r2","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":"unreadable"}}}
{"type":"control_request","request_id":"r3","request":{"subtype":"hook_callback"}}
{"type":"control_cancel_request","request_id":"r4"}
{"type":"result","subtype":"success","usage":{}}
`

func TestParseTurnsToolRequestsIntoApprovals(t *testing.T) {
	stdin := &pipe{}
	h := &host{w: stdin}
	out := make(chan agent.Event, 16)
	parse(strings.NewReader(approvalStream), "opus", h, out)
	close(out)
	var approvals, resolved []*agent.Approval
	for ev := range out {
		switch ev.Type {
		case agent.EventApproval:
			approvals = append(approvals, ev.Approval)
		case agent.EventApprovalResolved:
			resolved = append(resolved, ev.Approval)
		}
	}
	if len(approvals) != 1 || approvals[0].ID != "r1" || approvals[0].Tool != "Linear: create_issue" ||
		approvals[0].Input != `{"title":"Bug"}` {
		t.Fatalf("approvals = %+v", approvals)
	}
	if len(resolved) != 1 || resolved[0].ID != "r4" {
		t.Fatalf("resolved = %+v", resolved)
	}
	// Unreadable questions and the unknown request are answered at once, and
	// the result closes stdin.
	lines := stdin.lines(t)
	if len(lines) != 2 || !stdin.closed {
		t.Fatalf("host wrote %v, closed=%v", lines, stdin.closed)
	}
	if r := lines[0]["response"].(map[string]any); r["request_id"] != "r2" ||
		r["response"].(map[string]any)["behavior"] != "deny" {
		t.Errorf("unreadable AskUserQuestion answer = %v", lines[0])
	}
	if r := lines[1]["response"].(map[string]any); r["request_id"] != "r3" || r["subtype"] != "error" {
		t.Errorf("unknown request answer = %v", lines[1])
	}
	// Answering after the turn ended reports it instead of writing.
	if err := approvals[0].Answer(agent.Reply{Allow: true}); err == nil {
		t.Error("answer after close should fail")
	}
}

// A reply that ends with background work running does not end the turn: the
// CLI wakes the agent when the work finishes, which needs stdin still open.
// Stdin closes at the first reply that leaves nothing running.
func TestParseWaitsForBackgroundTasks(t *testing.T) {
	stdin := &pipe{}
	p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 16)
	feed := func(lines ...string) {
		for _, l := range lines {
			p.handleLine([]byte(l), out)
		}
	}
	done := func() *agent.Usage {
		t.Helper()
		for {
			select {
			case ev := <-out:
				if ev.Type == agent.EventDone {
					return ev.Usage
				}
			default:
				t.Fatal("no done event")
			}
		}
	}

	// The build runs in the background; the agent says it will wait.
	feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.1,"usage":{"input_tokens":10,"output_tokens":1}}`)
	if u := done(); u.OutputTokens != 1 || stdin.closed {
		t.Fatalf("first reply: usage=%+v closed=%v", u, stdin.closed)
	}
	// The build finishes; the agent starts the emulator and waits again.
	feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b2"}]}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.2,"usage":{"input_tokens":20,"output_tokens":2}}`)
	if done(); stdin.closed {
		t.Fatal("stdin closed while the emulator still runs")
	}
	// The emulator is up; the last reply leaves nothing running.
	feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.3,"usage":{"input_tokens":30,"output_tokens":3}}`)
	u := done()
	if !stdin.closed {
		t.Fatal("stdin still open after the last reply")
	}
	if u.InputTokens != 60 || u.OutputTokens != 6 || u.CostUSD != 0.3 {
		t.Errorf("turn totals = %+v", u)
	}
}

// While background tasks keep the turn open, the user's prompts go into the
// same CLI. A prompt written but not yet taken holds stdin open even after
// the tasks end, so its reply is not cut off; the CLI's echo says it was
// taken.
func TestParseTakesFollowUpsWhileTasksRun(t *testing.T) {
	stdin := &pipe{}
	h := &host{w: stdin}
	if err := h.sendPrompt("build it"); err != nil {
		t.Fatal(err)
	}
	p := streamParser{host: h, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 16)
	feed := func(lines ...string) []agent.Event {
		for _, l := range lines {
			p.handleLine([]byte(l), out)
		}
		var got []agent.Event
		for len(out) > 0 {
			got = append(got, <-out)
		}
		return got
	}
	last := func(events []agent.Event) agent.Event {
		t.Helper()
		if len(events) == 0 {
			t.Fatal("no events")
		}
		return events[len(events)-1]
	}

	// A background subagent keeps calling tools after the main reply.
	if got := feed(`{"type":"assistant","parent_tool_use_id":"agent-1","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`); len(got) != 1 || !got[0].Tool.Subagent {
		t.Fatalf("subagent tool call = %+v", got)
	}
	if got := feed(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}}`); len(got) != 1 || got[0].Tool.Subagent {
		t.Fatalf("main agent tool call = %+v", got)
	}
	// The first prompt's echo is the turn starting, not a follow-up.
	if got := feed(firstEcho("build it")); len(got) != 1 || got[0].Type != agent.EventPromptTaken {
		t.Fatalf("first echo = %+v", got)
	}
	done := last(feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`,
		`{"type":"result","subtype":"success","usage":{}}`))
	if done.Type != agent.EventDone || done.FollowUp == nil || stdin.closed {
		t.Fatalf("reply with a task running: %+v closed=%v", done, stdin.closed)
	}
	if err := done.FollowUp.Send("status?"); err != nil {
		t.Fatal(err)
	}
	if line := stdin.lines(t)[1]; line["message"].(map[string]any)["content"] != "status?" {
		t.Fatalf("follow-up line = %v", line)
	}
	// The task ends and the agent answers its notification before taking
	// the prompt: stdin stays open for it.
	done = last(feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"system","subtype":"init","session_id":"s"}`, `{"type":"result","subtype":"success","usage":{}}`))
	if done.FollowUp == nil || stdin.closed {
		t.Fatalf("reply with a prompt waiting: %+v closed=%v", done, stdin.closed)
	}
	feed(`{"type":"system","subtype":"init","session_id":"s"}`)
	if got := feed(`{"type":"user","message":{"role":"user","content":"status?"},"isReplay":true}`); len(got) != 1 || got[0].Type != agent.EventFollowUp {
		t.Fatalf("follow-up echo = %+v", got)
	}
	done = last(feed(`{"type":"result","subtype":"success","usage":{}}`))
	if done.FollowUp != nil || !stdin.closed {
		t.Fatalf("last reply: %+v closed=%v", done, stdin.closed)
	}
	if err := p.followUp.Send("too late"); err == nil {
		t.Error("a follow-up after close should fail")
	}
}

func TestParseUsesLatestBackgroundTaskStates(t *testing.T) {
	for name, ending := range map[string]string{
		"completed patch":      `{"type":"system","subtype":"task_updated","task_id":"helper","patch":{"status":"completed","end_time":1791011226631}}`,
		"stopped notification": `{"type":"system","subtype":"task_notification","task_id":"helper","status":"killed"}`,
		"failed notification":  `{"type":"system","subtype":"task_notification","task_id":"helper","status":"failed"}`,
	} {
		t.Run(name, func(t *testing.T) {
			stdin := &pipe{}
			p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
			out := make(chan agent.Event, 16)
			feed := func(line string) { p.handleLine([]byte(line), out) }
			result := `{"type":"result","subtype":"success","usage":{}}`
			feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"helper","task_type":"local_bash"},{"task_id":"tests","task_type":"local_bash"}]}`)
			feed(ending)
			feed(ending) // Duplicate updates must not finish the other task.
			feed(result)
			if stdin.closed {
				t.Fatal("closed stdin while tests were still running")
			}
			// No new task list arrives before the closing reply.
			feed(`{"type":"system","subtype":"task_notification","task_id":"tests","status":"completed"}`)
			if stdin.closed {
				t.Fatal("closed stdin before the agent handled the completion")
			}
			feed(`{"type":"system","subtype":"init","session_id":"s"}`)
			feed(result)
			if !stdin.closed {
				t.Fatal("kept stdin open after all tasks ended")
			}
		})
	}
}

// heldTurn is a parser with a host, fed lines one by one, for the tests of a
// task notification the CLI holds back until a reply is out.
type heldTurn struct {
	h   *host
	p   streamParser
	out chan agent.Event
}

func newHeldTurn() *heldTurn {
	h := &host{w: &pipe{}}
	return &heldTurn{h: h, p: streamParser{host: h, subagents: map[string]struct{}{}},
		out: make(chan agent.Event, 32)}
}

// feed hands it lines and answers with the last event they produced.
func (s *heldTurn) feed(lines ...string) agent.Event {
	var ev agent.Event
	for _, line := range lines {
		s.p.handleLine([]byte(line), s.out)
	}
	for len(s.out) > 0 {
		ev = <-s.out
	}
	return ev
}

func (s *heldTurn) closed() bool {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	return s.h.closed
}

const (
	heldInit   = `{"type":"system","subtype":"init","session_id":"s"}`
	heldResult = `{"type":"result","subtype":"success","usage":{}}`
)

func heldStart(id string) string {
	return `{"type":"system","subtype":"task_started","task_id":"` + id + `","task_type":"local_bash","is_backgrounded":true}`
}

func heldEnd(id string) string {
	return `{"type":"system","subtype":"task_notification","task_id":"` + id + `","status":"completed"}`
}

// A task that ends while the agent replies has its notification held back by
// the CLI until the reply is out, and the CLI then answers it as a new reply,
// which can start more tasks (seen with 2.1.333). Stdin stays open for it, so
// that reply's tasks still take the user's prompts.
func TestParseKeepsStdinOpenForAHeldBackNotification(t *testing.T) {
	defer func(old time.Duration) { heldGrace = old }(heldGrace)
	heldGrace = 20 * time.Millisecond
	s := newHeldTurn()
	done := s.feed(heldInit, heldStart("b1"), `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`,
		heldEnd("b1"), heldResult)
	if done.FollowUp == nil || s.closed() {
		t.Fatalf("reply a task ended during: %+v closed=%v", done, s.closed())
	}
	s.feed(heldInit) // the CLI starts on the notification at once
	time.Sleep(5 * heldGrace)
	if s.closed() {
		t.Fatal("closed stdin while the CLI answered the held notification")
	}
	if done := s.feed(heldStart("b2"), heldResult); done.FollowUp == nil || s.closed() {
		t.Fatalf("reply leaving a task running: %+v closed=%v", done, s.closed())
	}
	// A task ending between replies is what wakes the agent: not held back,
	// so the reply that answers it closes stdin at once.
	if done := s.feed(heldEnd("b2"), heldInit, heldResult); done.FollowUp != nil || !s.closed() {
		t.Fatalf("last reply: %+v closed=%v", done, s.closed())
	}
}

// When no reply follows, stdin closes once heldGrace runs out. A CLI that
// starts more work after that has no input any more, and its replies offer no
// follow-up, since a prompt written to it would be refused.
func TestParseClosesStdinWhenNoHeldNotificationCame(t *testing.T) {
	defer func(old time.Duration) { heldGrace = old }(heldGrace)
	heldGrace = 20 * time.Millisecond
	s := newHeldTurn()
	if done := s.feed(heldInit, heldStart("b1"), heldEnd("b1"), heldResult); done.FollowUp == nil || s.closed() {
		t.Fatalf("reply a task ended during: %+v closed=%v", done, s.closed())
	}
	deadline := time.Now().Add(2 * time.Second)
	for !s.closed() {
		if time.Now().After(deadline) {
			t.Fatal("stdin still open after the grace")
		}
		time.Sleep(time.Millisecond)
	}
	if done := s.feed(heldInit, heldStart("b2"), heldResult); done.Type != agent.EventDone || done.FollowUp != nil {
		t.Fatalf("reply after stdin closed offered a follow-up: %+v", done)
	}
}

func TestParseWaitsForTaskStartedWithoutTaskList(t *testing.T) {
	stdin := &pipe{}
	p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 4)
	p.handleLine([]byte(`{"type":"system","subtype":"task_started","task_id":"tests","task_type":"local_bash","description":"Run tests","is_backgrounded":true}`), out)
	p.handleLine([]byte(`{"type":"result","subtype":"success","usage":{}}`), out)
	if stdin.closed {
		t.Fatal("closed stdin before the background tests completed")
	}
}

func TestParseKeepsUnresolvedBackgroundTasksOpen(t *testing.T) {
	for name, updates := range map[string][]string{
		"unknown state": {
			`{"type":"system","subtype":"task_updated","task_id":"tests","patch":{"status":"unrecognised"}}`,
		},
		"listed running after completion": {
			`{"type":"system","subtype":"task_notification","task_id":"tests","status":"completed"}`,
			`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"tests","task_type":"local_bash"}]}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			stdin := &pipe{}
			p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
			out := make(chan agent.Event, 8)
			p.handleLine([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"tests","task_type":"local_bash"}]}`), out)
			for _, line := range updates {
				p.handleLine([]byte(line), out)
			}
			p.handleLine([]byte(`{"type":"result","subtype":"success","usage":{}}`), out)
			if stdin.closed {
				t.Fatal("closed stdin while the background task was unresolved")
			}
			p.handleLine([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`), out)
			p.handleLine([]byte(`{"type":"system","subtype":"init","session_id":"s"}`), out)
			p.handleLine([]byte(`{"type":"result","subtype":"success","usage":{}}`), out)
			if !stdin.closed {
				t.Fatal("kept stdin open after the running list became empty")
			}
		})
	}
}

func TestApprovalAnswerWritesControlResponse(t *testing.T) {
	for _, allow := range []bool{true, false} {
		stdin := &pipe{}
		h := &host{w: stdin}
		out := make(chan agent.Event, 4)
		p := streamParser{host: h, subagents: map[string]struct{}{}}
		p.handleLine([]byte(`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`), out)
		ev := <-out
		if err := ev.Approval.Answer(agent.Reply{Allow: allow}); err != nil {
			t.Fatal(err)
		}
		resp := stdin.lines(t)[0]["response"].(map[string]any)
		result := resp["response"].(map[string]any)
		if resp["request_id"] != "r1" || resp["subtype"] != "success" {
			t.Errorf("response = %v", resp)
		}
		if allow && (result["behavior"] != "allow" || result["updatedInput"].(map[string]any)["command"] != "ls") {
			t.Errorf("allow result = %v", result)
		}
		if !allow && (result["behavior"] != "deny" || result["message"] == "") {
			t.Errorf("deny result = %v", result)
		}
	}
}

// The CLI names the subagent that asks, so its request does not end the main
// agent's reply.
func TestApprovalFromASubagentSaysSo(t *testing.T) {
	out := make(chan agent.Event, 4)
	p := streamParser{host: &host{w: &pipe{}}, subagents: map[string]struct{}{}}
	p.handleLine([]byte(`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{},"agent_id":"a1"}}`), out)
	p.handleLine([]byte(`{"type":"control_request","request_id":"r2","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{}}}`), out)
	if ev := <-out; !ev.Approval.Subagent {
		t.Error("a subagent's request reads as the main agent's")
	}
	if ev := <-out; ev.Approval.Subagent {
		t.Error("the main agent's request reads as a subagent's")
	}
}

func TestPromptIsAStreamJSONLine(t *testing.T) {
	stdin := &pipe{}
	if err := (&host{w: stdin}).sendPrompt("hi\nthere"); err != nil {
		t.Fatal(err)
	}
	line := stdin.lines(t)[0]
	content := line["message"].(map[string]any)["content"].(string)
	if line["type"] != "user" || !strings.HasSuffix(content, "\n\nhi\nthere") {
		t.Errorf("prompt line = %v", line)
	}
	for _, guidance := range []string{"keep writing to you", "stop disposable background helpers", "Keep waiting for tests", "only waits for one of those is not disposable", "so give it a timeout", "explicitly asked to keep running"} {
		if !strings.Contains(content, guidance) {
			t.Errorf("prompt missing guidance %q", guidance)
		}
	}
}

func TestBuildArgsAsksOnlyForTaskTurns(t *testing.T) {
	task := strings.Join(buildArgs(agent.TurnRequest{}, ""), " ")
	if !strings.Contains(task, "--input-format stream-json --permission-prompt-tool stdio --replay-user-messages") {
		t.Errorf("task turn args %q should prompt over stdio", task)
	}
	isolated := strings.Join(buildArgs(agent.TurnRequest{Isolated: true}, ""), " ")
	if strings.Contains(isolated, "--permission-prompt-tool") || strings.Contains(isolated, "--input-format") {
		t.Errorf("isolated args %q must not prompt", isolated)
	}
}

func TestAskUserQuestionBecomesQuestions(t *testing.T) {
	stdin := &pipe{}
	out := make(chan agent.Event, 4)
	p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
	p.handleLine([]byte(`{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which color?","header":"Color","options":[{"label":"Red","description":"warm"},{"label":"Blue"}],"multiSelect":false},{"question":"Which sizes?","header":"Size","options":[{"label":"S"},{"label":"M"}],"multiSelect":true}]}}}`), out)
	a := (<-out).Approval
	if len(a.Questions) != 2 || a.Questions[0].ID != "Which color?" || a.Questions[0].Options[0].Description != "warm" ||
		!a.Questions[1].Multi || !a.Questions[0].Other {
		t.Fatalf("questions = %+v", a.Questions)
	}
	reply := agent.Reply{Allow: true, Answers: map[string][]string{"Which color?": {"Blue"}, "Which sizes?": {"S", "M"}}}
	if err := a.CheckReply(reply); err != nil {
		t.Fatal(err)
	}
	if err := a.Answer(reply); err != nil {
		t.Fatal(err)
	}
	result := stdin.lines(t)[0]["response"].(map[string]any)["response"].(map[string]any)
	input := result["updatedInput"].(map[string]any)
	answers := input["answers"].(map[string]any)
	if result["behavior"] != "allow" || answers["Which color?"] != "Blue" || answers["Which sizes?"] != "S, M" ||
		len(input["questions"].([]any)) != 2 {
		t.Errorf("answered input = %v", result)
	}
}

func TestDeclinedQuestionDenies(t *testing.T) {
	stdin := &pipe{}
	out := make(chan agent.Event, 4)
	p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
	p.handleLine([]byte(`{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Go?","options":[{"label":"Yes"}]}]}}}`), out)
	if err := (<-out).Approval.Answer(agent.Reply{}); err != nil {
		t.Fatal(err)
	}
	if result := stdin.lines(t)[0]["response"].(map[string]any)["response"].(map[string]any); result["behavior"] != "deny" {
		t.Errorf("declined question = %v", result)
	}
}

// Background tasks are reported as the CLI announces them: once listed, again
// when they end, and with the summary and output file the notification
// brings. A subagent the agent waits on is not one.
func TestParseReportsBackgroundTasks(t *testing.T) {
	p := streamParser{subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 16)
	for _, l := range []string{
		`{"type":"system","subtype":"task_started","task_id":"a1","task_type":"local_agent","description":"explore","is_backgrounded":false}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"sleep 4; echo done"}]}`,
		`{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"toolu_1","description":"sleep 4; echo done","is_backgrounded":true,"task_type":"local_bash"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"system","subtype":"task_updated","task_id":"b1","patch":{"status":"completed","end_time":1791011226631}}`,
		`{"type":"system","subtype":"task_notification","task_id":"b1","tool_use_id":"toolu_1","status":"completed","output_file":"/tmp/b1.output","summary":"Background command \"sleep 4; echo done\" completed (exit code 0)"}`,
	} {
		p.handleLine([]byte(l), out)
	}
	close(out)
	var got []agent.BackgroundTask
	for ev := range out {
		if ev.Type == agent.EventBackground {
			got = append(got, *ev.Background)
		}
	}
	if len(got) != 4 {
		t.Fatalf("got %d background events, want 4: %+v", len(got), got)
	}
	first := got[0]
	if first.ID != "b1" || first.Kind != "shell" || first.Status != "running" ||
		first.Description != "sleep 4; echo done" || first.StartedAt == 0 || first.EndedAt != 0 {
		t.Errorf("started = %+v", first)
	}
	if got[1].Status != "completed" || got[1].EndedAt == 0 {
		t.Errorf("left the list = %+v", got[1])
	}
	last := got[3]
	if last.Status != "completed" || last.EndedAt != 1791011226631 || last.StartedAt != first.StartedAt ||
		last.OutputFile != "/tmp/b1.output" || !strings.Contains(last.Summary, "exit code 0") {
		t.Errorf("finished = %+v", last)
	}
}

// firstEcho is the CLI replaying the turn's own prompt, which is the whole
// line sendPrompt wrote: the guidance and the prompt.
func firstEcho(prompt string) string {
	line, err := json.Marshal(map[string]any{
		"type":     "user",
		"message":  map[string]any{"role": "user", "content": backgroundTaskGuidance + "\n\n" + prompt},
		"isReplay": true,
	})
	if err != nil {
		panic(err)
	}
	return string(line)
}

// A plain reply ends the turn, but only once the CLI has taken the turn's own
// prompt. On a resumed conversation the first replies are to the task
// notifications the previous process left behind -- each a result of its own,
// carrying a synthetic message -- and stdin must survive them: closing it
// there leaves the turn running, starting work, and unable to hear anything.
// Seen in the field on 2026-11-11, where a turn stayed deaf for 45 minutes.
func TestPlainReplyClosesOnlyOnceItsPromptIsTaken(t *testing.T) {
	stdin := &pipe{}
	h := &host{w: stdin}
	if err := h.sendPrompt("hi"); err != nil {
		t.Fatal(err)
	}
	p := streamParser{host: h, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 8)
	feed := func(line string) agent.Event {
		t.Helper()
		p.handleLine([]byte(line), out)
		var last agent.Event
		for len(out) > 0 {
			last = <-out
		}
		return last
	}

	// The notification's reply, before our prompt has been taken.
	if done := feed(`{"type":"result","subtype":"success","usage":{}}`); stdin.closed || done.FollowUp == nil {
		t.Fatalf("a reply that was not to this turn's prompt: closed=%v followUp=%v",
			stdin.closed, done.FollowUp != nil)
	}
	// The CLI takes our prompt, and its reply ends the turn.
	if got := feed(firstEcho("hi")); got.Type == agent.EventFollowUp {
		t.Fatal("the turn's own prompt was reported as a follow-up")
	}
	if done := feed(`{"type":"result","subtype":"success","usage":{}}`); !stdin.closed || done.FollowUp != nil {
		t.Fatalf("reply to our own prompt: closed=%v followUp=%v", stdin.closed, done.FollowUp != nil)
	}
}

// echoTurn is a turn whose own prompt is written, with a short echoGrace.
func echoTurn(t *testing.T, prompt string) *heldTurn {
	t.Helper()
	old := echoGrace
	echoGrace = 100 * time.Millisecond
	t.Cleanup(func() { echoGrace = old })
	s := newHeldTurn()
	if err := s.h.sendPrompt(prompt); err != nil {
		t.Fatal(err)
	}
	return s
}

func echoOf(content string) string {
	line, _ := json.Marshal(map[string]any{"type": "user", "isReplay": true,
		"message": map[string]any{"role": "user", "content": content}})
	return string(line)
}

// takes feeds an echo and checks which prompts it takes.
func (s *heldTurn) takes(t *testing.T, echo string, want ...agent.EventType) {
	t.Helper()
	s.p.handleLine([]byte(echoOf(echo)), s.out)
	var got []agent.EventType
	for len(s.out) > 0 {
		got = append(got, (<-s.out).Type)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("echo took %v, want %v", got, want)
	}
}

func (s *heldTurn) endsClosed(t *testing.T) {
	t.Helper()
	if done := s.feed(heldResult); done.FollowUp != nil || !s.closed() {
		t.Fatalf("last reply: %+v closed=%v", done, s.closed())
	}
}

// The CLI does not echo every prompt: one a UserPromptSubmit hook blocks gets
// a result and no echo (seen with 2.1.355). The turn still ends.
func TestNeverEchoedPromptClosesStdin(t *testing.T) {
	s := echoTurn(t, "hi")
	if done := s.feed(heldInit, heldResult); done.FollowUp == nil || s.closed() {
		t.Fatalf("reply before the echo: %+v closed=%v", done, s.closed())
	}
	for deadline := time.Now().Add(5 * time.Second); !s.closed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("stdin still open after the grace")
		}
	}
}

// Background tasks hold stdin open however long the echo is missing, and a
// follow-up written meanwhile is still matched: the CLI takes prompts in
// order, so it is past the one it never echoed.
func TestFollowUpAfterANeverEchoedPrompt(t *testing.T) {
	s := echoTurn(t, "build it")
	done := s.feed(heldInit, heldStart("b1"), heldResult)
	time.Sleep(2 * echoGrace)
	if done.FollowUp == nil || s.closed() {
		t.Fatalf("closed stdin under a running task: %+v", done)
	}
	if err := done.FollowUp.Send("status?"); err != nil {
		t.Fatal(err)
	}
	s.feed(heldEnd("b1"), heldInit)
	s.takes(t, "status?", agent.EventPromptTaken, agent.EventFollowUp)
	s.endsClosed(t)
}

// A follow-up written during the grace cancels the close: its own reply's
// result decides.
func TestFollowUpDuringTheEchoGraceKeepsStdinOpen(t *testing.T) {
	s := echoTurn(t, "hi")
	if err := s.feed(heldInit, heldResult).FollowUp.Send("status?"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * echoGrace)
	if s.closed() {
		t.Fatal("closed stdin under a prompt just written")
	}
	s.feed(heldInit)
	s.takes(t, "status?", agent.EventPromptTaken, agent.EventFollowUp)
	s.endsClosed(t)
}

// The turn's own prompt is known by the guidance it starts with, whatever the
// CLI made of the rest.
func TestAlteredEchoOfTheFirstPromptIsTaken(t *testing.T) {
	s := echoTurn(t, "one\r\ntwo")
	s.feed(heldInit)
	s.takes(t, backgroundTaskGuidance+"\n\none\ntwo", agent.EventPromptTaken)
	s.endsClosed(t)
}

// Prompts written while the CLI replies are answered together and echoed as
// one, joined by a line break (seen with 2.1.355).
func TestMergedEchoTakesEveryPromptInIt(t *testing.T) {
	s := echoTurn(t, "build it")
	send := s.feed(heldInit, heldResult).FollowUp.Send // a notification's reply
	for _, prompt := range []string{"two", "three", "four"} {
		if err := send(prompt); err != nil {
			t.Fatal(err)
		}
	}
	s.feed(heldInit)
	s.takes(t, backgroundTaskGuidance+"\n\nbuild it\ntwo", agent.EventPromptTaken, agent.EventFollowUp)
	s.takes(t, "threefour")
	s.takes(t, "three\nfour", agent.EventFollowUp, agent.EventFollowUp)
	s.endsClosed(t)
}

// The CLI keeps the spaces and line breaks a prompt ends in.
func TestMergedEchoOfPromptsEndingInSpaceIsTaken(t *testing.T) {
	s := echoTurn(t, "build it")
	send := s.feed(heldInit, heldResult).FollowUp.Send
	s.takes(t, backgroundTaskGuidance+"\n\nbuild it", agent.EventPromptTaken)
	for _, prompt := range []string{"two  ", "three\n"} {
		if err := send(prompt); err != nil {
			t.Fatal(err)
		}
	}
	s.feed(heldInit)
	s.takes(t, "two  three") // no line break: not these two
	s.takes(t, "two  \nthree\n", agent.EventFollowUp, agent.EventFollowUp)
	s.endsClosed(t)
}

// A resumed conversation answers old notifications first. The next reply's
// init cancels the close the missing echo armed, however long that reply
// takes to show the prompt.
func TestNotificationRepliesKeepStdinOpenPastTheEchoGrace(t *testing.T) {
	s := echoTurn(t, "hi")
	for range 2 {
		if done := s.feed(heldInit, heldResult); done.FollowUp == nil || s.closed() {
			t.Fatalf("notification's reply: %+v closed=%v", done, s.closed())
		}
	}
	s.feed(heldInit)
	time.Sleep(2 * echoGrace)
	if s.closed() {
		t.Fatal("closed stdin before the CLI took the turn's prompt")
	}
	s.takes(t, backgroundTaskGuidance+"\n\nhi", agent.EventPromptTaken)
	s.endsClosed(t)
}

// Only the echo of a follow-up written is that follow-up being taken. Another
// echo neither becomes follow_up nor lets stdin close under
// a follow-up still waiting.
func TestOnlyAWrittenFollowUpsEchoIsTaken(t *testing.T) {
	stdin := &pipe{}
	h := &host{w: stdin}
	if err := h.sendPrompt("build it"); err != nil {
		t.Fatal(err)
	}
	p := streamParser{host: h, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 16)
	feed := func(line string) []agent.Event {
		p.handleLine([]byte(line), out)
		var got []agent.Event
		for len(out) > 0 {
			got = append(got, <-out)
		}
		return got
	}
	// The CLI takes the turn's own prompt first, as it always does.
	if got := feed(firstEcho("build it")); len(got) != 1 || got[0].Type != agent.EventPromptTaken {
		t.Fatalf("first echo = %+v", got)
	}
	feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`)
	done := feed(`{"type":"result","subtype":"success","usage":{}}`)
	if len(done) != 1 || done[0].FollowUp == nil {
		t.Fatalf("reply with a task running = %+v", done)
	}
	if err := done[0].FollowUp.Send("status?\n"); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	if got := feed(`{"type":"user","message":{"role":"user","content":"something else"},"isReplay":true}`); len(got) != 0 {
		t.Fatalf("unknown echo = %+v", got)
	}
	// Said in the log, without the prompt's text, for a CLI that changed
	// how it echoes.
	if line := logged.String(); !strings.Contains(line, "an echo of 14 bytes is not a prompt waiting (1 waiting, the oldest 8 bytes)") {
		t.Fatalf("log = %q", line)
	}
	feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	feed(`{"type":"system","subtype":"init","session_id":"s"}`)
	if done := feed(`{"type":"result","subtype":"success","usage":{}}`); len(done) != 1 || done[0].FollowUp == nil || stdin.closed {
		t.Fatalf("reply with a follow-up waiting = %+v closed=%v", done, stdin.closed)
	}
	feed(`{"type":"system","subtype":"init","session_id":"s"}`)
	if got := feed(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"status?"}]},"isReplay":true}`); len(got) != 1 || got[0].Type != agent.EventFollowUp {
		t.Fatalf("follow-up echo = %+v", got)
	}
	if done := feed(`{"type":"result","subtype":"success","usage":{}}`); len(done) != 1 || done[0].FollowUp != nil || !stdin.closed {
		t.Fatalf("last reply = %+v closed=%v", done, stdin.closed)
	}
}

func TestBuildArgsDefinesModesAsAgents(t *testing.T) {
	modes := []agent.Subagent{{Name: "review", Description: "d", Prompt: "Review only."}}
	args := buildArgs(agent.TurnRequest{SessionID: "abc", Subagents: modes}, "/tmp/agents.json")
	i := slices.Index(args, "--agents")
	if i < 0 || args[i+1] != "/tmp/agents.json" {
		t.Fatalf("args = %q", args)
	}
	if args := buildArgs(agent.TurnRequest{Isolated: true, Subagents: modes}, "/tmp/agents.json"); slices.Contains(args, "--agents") {
		t.Fatalf("isolated request got agents: %q", args)
	}
	if args := buildArgs(agent.TurnRequest{SessionID: "abc", Subagents: modes}, ""); slices.Contains(args, "--agents") {
		t.Fatalf("unwritten agents file still named: %q", args)
	}
}

// The file holds every mode however long the library is: a command line could
// not, which is why the CLI is given a path.
func TestWriteAgentsHoldsEveryMode(t *testing.T) {
	modes := []agent.Subagent{
		{Name: "huge", Description: "d", Prompt: strings.Repeat(`"x"`, 32<<10)},
		{Name: "review", Description: "d", Prompt: "Review only."},
	}
	path, err := writeAgents(modes)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]agent.Subagent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["huge"].Prompt != modes[0].Prompt || got["review"].Prompt != "Review only." {
		t.Fatalf("agents file = %d modes, %q", len(got), data[:min(len(data), 120)])
	}
}

// The turn takes prompts as soon as a background task starts, while the reply
// is still under way: the CLI takes one between two tool calls. Not once
// stdin is closed.
func TestParseTakesFollowUpsWhileReplying(t *testing.T) {
	stdin := &pipe{}
	h := &host{w: stdin}
	p := streamParser{host: h, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 16)
	start := func(id string) agent.Event {
		p.handleLine([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"`+id+`"}]}`), out)
		return <-out
	}
	ev := start("b1")
	if ev.Type != agent.EventBackground || ev.FollowUp == nil {
		t.Fatalf("task start = %+v", ev)
	}
	if err := ev.FollowUp.Send("skip the docs"); err != nil {
		t.Fatal(err)
	}
	p.handleLine([]byte(`{"type":"user","message":{"role":"user","content":"skip the docs"},"isReplay":true}`), out)
	if ev := <-out; ev.Type != agent.EventFollowUp {
		t.Fatalf("echo = %+v", ev)
	}
	h.close()
	if ev := start("b2"); ev.FollowUp != nil {
		t.Error("a turn whose stdin is closed offers to take prompts")
	}
}

// A reply that leaves nothing running closes stdin, but the CLI does not
// always exit on it: a task it started as that reply ended, or a late
// notification, wakes the agent again, and the turn runs on with background
// work and no way back in. The turn must not offer to take prompts then --
// every write to a closed stdin fails, and a prompt handed to it is lost.
// Observed on 2026-11-11: the bar read "you can keep writing" for 20 minutes
// while each prompt was rolled back.
func TestParseStopsTakingPromptsOnceStdinIsClosed(t *testing.T) {
	stdin := &pipe{}
	p := streamParser{host: &host{w: stdin}, subagents: map[string]struct{}{}}
	out := make(chan agent.Event, 32)
	feed := func(lines ...string) {
		for _, l := range lines {
			p.handleLine([]byte(l), out)
		}
	}
	done := func() agent.Event {
		t.Helper()
		for {
			select {
			case ev := <-out:
				if ev.Type == agent.EventDone {
					return ev
				}
			default:
				t.Fatal("no done event")
			}
		}
	}

	// A reply that leaves nothing running: stdin closes, as it must for the
	// CLI to exit, and the turn stops taking prompts.
	feed(`{"type":"result","subtype":"success","total_cost_usd":0.1,"usage":{"input_tokens":10,"output_tokens":1}}`)
	if ev := done(); ev.FollowUp != nil || !stdin.closed {
		t.Fatalf("first reply: follow-up=%v closed=%v", ev.FollowUp != nil, stdin.closed)
	}

	// The CLI keeps going all the same and starts more background work.
	feed(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.2,"usage":{"input_tokens":20,"output_tokens":2}}`)
	ev := done()
	if ev.FollowUp == nil {
		return // The turn knows it is deaf.
	}
	// It does not: the prompt it promises to take is dropped on the floor.
	err := ev.FollowUp.Send("status?")
	t.Fatalf("a turn with closed stdin offered to take a prompt; writing it returned %v", err)
}
