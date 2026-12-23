// Package fake is a scriptable Provider used only by the end-to-end test
// suite. A turn spawns no process and reaches no account: it is driven
// entirely by directive lines in the prompt, so a browser test can make an
// agent stream text, call a tool, error out, or hang until stopped, without a
// CLI on PATH or a subscription to spend.
//
// It is registered only when Enabled reports true — see AGENTTIK_FAKE_PROVIDER
// — which the end-to-end harness sets and nothing else does, so it never
// appears in a normal build or a release.
package fake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
)

// Enabled reports whether this process should register the fake provider.
func Enabled() bool {
	return os.Getenv("AGENTTIK_FAKE_PROVIDER") != ""
}

type Provider struct{}

func New() *Provider { return &Provider{} }

func (p *Provider) Name() string        { return "fake" }
func (p *Provider) DisplayName() string { return "Fake" }

// Models offers two, so a test can exercise switching between them the same
// way it would Claude Code's or Codex's.
func (p *Provider) Models() []agent.Model {
	return []agent.Model{
		{ID: "fake-quick", Label: "Fake Quick", ContextWindow: 128_000, Efforts: []string{"low", "high"}},
		{ID: "fake-careful", Label: "Fake Careful", ContextWindow: 128_000},
	}
}

func (p *Provider) Efforts() []string { return []string{"low", "medium", "high"} }

// SmallModel makes the fake provider also stand in for the isolated requests
// agenttik makes beside a turn: the refined title of 020-task-titles.md and
// the outcome summary of 051-task-outcomes.md.
func (p *Provider) SmallModel() (model, effort string) { return "fake-quick", "low" }

// Available never fails: the fake provider has no CLI to be missing.
func (p *Provider) Available() error { return nil }

// SubscriptionLimits answers a fixed, made-up allowance, so the prompt bar's
// bars and the reset copy under them have something deterministic to show.
//
// A named subscription reads differently from the machine's own login, so a
// browser test can see that swapping subscription re-read the allowance
// rather than relabelled the same one.
func (p *Provider) SubscriptionLimits(ctx context.Context, home string) ([]agent.RateLimit, error) {
	now := time.Now()
	used := 42.0
	if home != "" {
		used = 77
	}
	return []agent.RateLimit{{
		LimitID:   "fake",
		LimitName: "Fake",
		PlanType:  "Fake plan",
		Primary: &agent.RateLimitWindow{
			UsedPercent:        used,
			WindowDurationMins: 5 * 60,
			ResetsAt:           now.Add(2 * time.Hour).Unix(),
		},
		Secondary: &agent.RateLimitWindow{
			Label:       "Weekly",
			UsedPercent: 7,
			ResetsAt:    now.Add(5 * 24 * time.Hour).Unix(),
		},
	}}, nil
}

func (p *Provider) Run(ctx context.Context, req agent.TurnRequest) (<-chan agent.Event, error) {
	events := make(chan agent.Event, 64)
	go func() {
		defer close(events)
		if req.Isolated {
			runIsolated(ctx, req, events)
			return
		}
		runScript(ctx, req, events)
	}()
	return events, nil
}

// runIsolated answers one of the short requests agenttik makes about a task
// rather than for it: the refined title of 020-task-titles.md, and the outcome
// summary of 051-task-outcomes.md. Both answer almost instantly, and both echo
// the subject they were actually given — "Refined: " or "Outcome: " plus its
// first line — so two tasks started from different prompts, or ending on
// different replies, keep two different answers instead of converging on one
// constant.
//
// Which is which is read off the wrapper the runner puts the subject in, so
// the fake never has to be told.
func runIsolated(ctx context.Context, req agent.TurnRequest, events chan<- agent.Event) {
	if !sleepCtx(ctx, 30*time.Millisecond) {
		return
	}
	prefix, subject := "Refined: ", wrapped(req.Prompt, "user-request")
	if reply := wrapped(req.Prompt, "agent-reply"); reply != "" {
		prefix, subject = "Outcome: ", reply
	}
	events <- agent.Event{Type: agent.EventText, Text: prefix + subject}
}

// wrapped reads the subject back out of the tag the runner wrapped it in, and
// returns "" for a request that carries no such tag. The title request is the
// fallback rather than a tag of its own: a wrapper this does not recognise —
// the contract changed, or this runs against some other caller entirely — is
// not fatal, and the whole prompt stands in, still visibly different from the
// placeholder it replaces.
func wrapped(prompt, tag string) string {
	open, close := "<"+tag+">\n", "\n</"+tag+">"
	start := strings.Index(prompt, open)
	end := strings.LastIndex(prompt, close)
	if start < 0 || end < 0 || end < start {
		if tag == "user-request" {
			return strings.TrimSpace(prompt)
		}
		return ""
	}
	inner := prompt[start+len(open) : end]
	return strings.TrimSpace(strings.SplitN(inner, "\n", 2)[0])
}

var sessionCounter, approvalCounter int64

// streamWord is a word and the spacing after it.
var streamWord = regexp.MustCompile(`\S+\s*`)

func nextSessionID() string {
	return fmt.Sprintf("fake-%d", atomic.AddInt64(&sessionCounter, 1))
}

// runScript drives one real turn. The prompt is read line by line: a line
// whose first non-blank character is "@" is a directive, and everything else
// is the reply. Seven directives exist:
//
//	@wait <ms>      pause, cut short the moment Stop cancels the turn
//	@tool <name> <input...>   a tool call and its canned result
//	@error <message>          end the turn in error; a message containing an
//	                          outage phrase ("rate limit", "connection
//	                          refused", ...) exercises the retry queue exactly
//	                          as a real provider's outage would. In a turn
//	                          @open keeps open only the reply fails
//	@account                  reply with the login directory this turn was
//	                          given, which is the only way a browser test can
//	                          see which subscription actually ran it
//	@runmode                  reply "run_mode=<auto|guarded|manual>", as
//	                          the turn was asked to run tools
//	@approve <name> <input...> ask the user to approve a tool call and wait
//	                          for the answer; the reply gains "allowed" or
//	                          "denied"
//	@ask <question> | <a>, <b>  ask a question with those options (typing is
//	                          allowed too) and wait; the reply gains
//	                          "answer=<what was picked>" or "declined"
//	@background start <id> <description...>  a shell left running behind the
//	                          turn, until
//	@background end <id> <status> <summary...>  it ends with that status
//	@open                     take prompts from the first background task
//	                          on, as Claude Code does, and keep the turn open
//	                          after each reply while one runs; each prompt is
//	                          run as a script once the reply before it ends
//
// Any line whose leading word is not one of these is treated as reply text,
// not a directive — so a prompt can still contain a literal "@" without being
// swallowed. The reply, if any, streams back word by word.
func runScript(ctx context.Context, req agent.TurnRequest, events chan<- agent.Event) {
	id := req.ProviderSessionID
	if id == "" {
		id = nextSessionID()
	}
	events <- agent.Event{Type: agent.EventSessionStarted, ProviderSessionID: id}

	prompts := make(chan string, 8)
	var mu sync.Mutex
	closed := false
	followUp := agent.NewFollowUp(func(prompt string) error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return errors.New("turn has ended")
		}
		// Refused when full rather than waited on: the turn needs mu to go
		// on, and would never get it from a sender blocked here.
		select {
		case prompts <- prompt:
			return nil
		default:
			return errors.New("too many prompts waiting")
		}
	})
	defer func() {
		mu.Lock()
		closed = true
		mu.Unlock()
	}()
	s := &script{req: req, events: events, background: map[string]agent.BackgroundTask{}, followUp: followUp}
	prompt := req.Prompt
	for {
		if !s.reply(ctx, prompt) {
			return
		}
		done := agent.Event{Type: agent.EventDone, Usage: &agent.Usage{
			InputTokens: 42, OutputTokens: 17, CacheReadTokens: 5, CacheWriteTokens: 3,
			CostUSD: 0.0042, ContextTokens: int64(len(req.Prompt)), ContextWindow: 128_000,
			MainInputTokens: 42, MainOutputTokens: 17, MainCacheReadTokens: 5,
			MainCacheWriteTokens: 3, UsageBreakdown: true,
		}}
		// Closed before the done goes out, so a prompt sent after the last
		// reply is refused rather than lost.
		mu.Lock()
		open := (s.open && s.running()) || len(prompts) > 0
		closed = !open
		mu.Unlock()
		if open {
			done.FollowUp = followUp
		}
		events <- done
		if !open {
			return
		}
		select {
		case prompt = <-prompts:
			events <- agent.Event{Type: agent.EventFollowUp}
		case <-ctx.Done():
			return
		}
	}
}

// script is one turn's state across the replies it holds.
type script struct {
	req        agent.TurnRequest
	events     chan<- agent.Event
	toolSeq    int
	background map[string]agent.BackgroundTask
	open       bool
	followUp   *agent.FollowUp
}

func (s *script) running() bool {
	for _, t := range s.background {
		if t.Status == "running" {
			return true
		}
	}
	return false
}

// reply runs one prompt's directives and streams its text. It reports false
// when the turn ends here: an error in a turn nothing keeps open, or Stop.
func (s *script) reply(ctx context.Context, prompt string) bool {
	req, events, background := s.req, s.events, s.background
	var reply []string
	for _, line := range strings.Split(prompt, "\n") {
		name, rest, ok := cutDirective(line)
		if !ok {
			reply = append(reply, line)
			continue
		}
		switch name {
		case "wait":
			ms, _ := strconv.Atoi(strings.TrimSpace(rest))
			if !sleepCtx(ctx, time.Duration(ms)*time.Millisecond) {
				return false
			}
		case "tool":
			s.toolSeq++
			id := fmt.Sprintf("tool-%d", s.toolSeq)
			toolName, input, _ := strings.Cut(strings.TrimSpace(rest), " ")
			events <- agent.Event{Type: agent.EventToolUse, Tool: &agent.ToolEvent{ID: id, Name: toolName, Input: input}}
			if !sleepCtx(ctx, 20*time.Millisecond) {
				return false
			}
			events <- agent.Event{Type: agent.EventToolResult, Tool: &agent.ToolEvent{ID: id, Output: toolName + " ok"}}
		case "background":
			fields := strings.Fields(rest)
			if len(fields) < 2 {
				continue
			}
			now, id := time.Now().UnixMilli(), fields[1]
			t := background[id]
			if fields[0] == "start" {
				t = agent.BackgroundTask{ID: id, Kind: "shell", Status: "running", StartedAt: now,
					Description: strings.Join(fields[2:], " ")}
			} else if len(fields) > 2 {
				t.Status, t.EndedAt, t.Summary = fields[2], now, strings.Join(fields[3:], " ")
			}
			background[id] = t
			ev := agent.BackgroundEvent(t)
			if s.open && t.Status == "running" {
				ev.FollowUp = s.followUp
			}
			events <- ev
		case "error":
			events <- agent.Event{Type: agent.EventError, Text: strings.TrimSpace(rest)}
			// Only the reply fails while a background task holds the turn open.
			return s.open && s.running()
		case "open":
			s.open = true
		case "account":
			// What the runner resolved the task's subscription to, which is
			// otherwise invisible from a browser. Empty is the machine's own
			// login, and says so rather than printing nothing.
			home := req.AccountHome
			if home == "" {
				home = "system"
			}
			reply = append(reply, "account="+home)
		case "runmode":
			mode := req.RunMode
			if mode == "" {
				mode = agent.RunAuto
			}
			reply = append(reply, "run_mode="+mode)
		case "approve", "approve-remember":
			// Unique across turns, as a real provider's request id is.
			id := fmt.Sprintf("approval-%d", atomic.AddInt64(&approvalCounter, 1))
			toolName, input, _ := strings.Cut(strings.TrimSpace(rest), " ")
			answer := make(chan agent.Reply, 1)
			a := agent.NewApproval(id, toolName, "", input, func(r agent.Reply) error { answer <- r; return nil })
			if name == "approve-remember" {
				a.Remember = []string{agent.RememberTurn, agent.RememberAlways}
			}
			events <- agent.Event{Type: agent.EventApproval, Approval: a}
			select {
			case r := <-answer:
				if r.Allow && r.Remember != "" {
					reply = append(reply, "allowed remember="+r.Remember)
				} else if r.Allow {
					reply = append(reply, "allowed")
				} else {
					reply = append(reply, "denied")
				}
			case <-ctx.Done():
				return false
			}
		case "ask":
			id := fmt.Sprintf("approval-%d", atomic.AddInt64(&approvalCounter, 1))
			text, choices, _ := strings.Cut(rest, "|")
			question := agent.Question{ID: "q", Question: strings.TrimSpace(text), Other: true}
			for _, choice := range strings.Split(choices, ",") {
				if choice = strings.TrimSpace(choice); choice != "" {
					question.Options = append(question.Options, agent.QuestionOption{Label: choice})
				}
			}
			answer := make(chan agent.Reply, 1)
			a := agent.NewApproval(id, "Question", "", "", func(r agent.Reply) error { answer <- r; return nil })
			a.Questions = []agent.Question{question}
			events <- agent.Event{Type: agent.EventApproval, Approval: a}
			select {
			case r := <-answer:
				if r.Allow {
					reply = append(reply, "answer="+strings.Join(r.Answers["q"], "+"))
				} else {
					reply = append(reply, "declined")
				}
			case <-ctx.Done():
				return false
			}
		default:
			reply = append(reply, line)
		}
	}

	text := strings.TrimSpace(strings.Join(reply, "\n"))
	if text != "" {
		// A word at a time, with the spacing after it, so line breaks and
		// so markdown blocks survive.
		for _, word := range streamWord.FindAllString(text, -1) {
			if !sleepCtx(ctx, 15*time.Millisecond) {
				return false
			}
			events <- agent.Event{Type: agent.EventText, Text: word}
		}
	}

	events <- agent.Event{Type: agent.EventUsage, Usage: &agent.Usage{ContextTokens: int64(len(req.Prompt))}}
	return true
}

// cutDirective reports whether line is one of the known directives and
// splits it into its name and the rest of the line. A line that only looks
// like a directive (an unrecognised word after "@") is not one: ok is false
// and the caller keeps it as reply text.
func cutDirective(line string) (name, rest string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "@") {
		return "", "", false
	}
	name, rest, _ = strings.Cut(trimmed[1:], " ")
	switch name {
	case "wait", "tool", "error", "account", "runmode", "approve", "approve-remember", "ask", "background", "open":
		return name, rest, true
	default:
		return "", "", false
	}
}

// sleepCtx waits for d and reports true, or stops early and reports false the
// moment ctx is cancelled — the same way Stop cuts short a real CLI process.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
