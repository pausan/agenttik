package claudecode

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
)

// askUserQuestion is the CLI's tool for putting multiple-choice questions to
// the user. It arrives as a can_use_tool request like any other; allowing it
// with the answers added to its input is how they reach the model.
const askUserQuestion = "AskUserQuestion"

// host is agenttik's end of the CLI's stdin during a task turn. Prompts and
// every approval answer are written through it, from different goroutines, so
// writes are serialized and a write after close is an error, not a panic.
type host struct {
	mu     sync.Mutex
	w      io.WriteCloser
	closed bool
	// waiting are the prompts written and not taken yet, oldest first, as
	// written. The CLI echoes a prompt back (--replay-user-messages) as it
	// starts on it. A prompt not taken yet keeps stdin open, for echoGrace
	// at most once the CLI is idle, so its reply can still leave background
	// work running. The turn's own prompt waits here too: see sendPrompt for
	// why a result is not proof it was taken.
	waiting []string
	// first says the turn's own prompt is still the oldest waiting. Its echo
	// is the turn starting, not a follow-up being taken.
	first bool
	// armed counts the delayed closes keepOpen arms; one still current when
	// it fires closes the input. A new reply (disarm) or a new prompt makes
	// any pending one stale.
	armed uint64
}

// heldGrace is how long a reply's end waits for the CLI to start on a task
// notification it held back. It starts at once (about 20 ms, with 2.1.333).
var heldGrace = 2 * time.Second

// echoGrace is how long a reply's end waits for the CLI to start on a prompt
// it has not echoed. The first sign is the next reply's init, about 20 ms
// later, but UserPromptSubmit hooks run before it, for up to 30 seconds by
// default (both checked with 2.1.355). Closing early would leave the turn
// deaf, so this errs on the long side.
var echoGrace = 45 * time.Second

func (h *host) send(v any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.write(v)
}

// write is send's body, with h.mu held.
func (h *host) write(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if h.closed {
		return errors.New("turn has ended")
	}
	_, err = h.w.Write(append(line, '\n'))
	return err
}

// close ends the input. The CLI exits once the turn's result is out and its
// stdin is closed.
func (h *host) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeLocked()
}

func (h *host) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func (h *host) closeLocked() {
	if !h.closed {
		h.closed = true
		h.w.Close()
	}
}

// keepOpen reports whether the input stays open for follow-ups after a
// reply: it does while tasks run, and for a grace period when the CLI may
// have more to answer. Otherwise it is closed. Checked under the same lock as
// writes, so a prompt is either written before the close or refused.
//
// The CLI may have more to answer in two cases. A prompt written to it has not
// been taken yet: it is next, unless the CLI is done with it and never echoed
// it, as with a prompt a hook blocked or a slash command. Or held says a task
// ended during the reply: the CLI may be holding its notification back until
// the reply is out, and then answers it as a new reply, which can start more
// tasks. Closing now would leave that work running with no way to reach it, so
// the input closes only after echoGrace or heldGrace, unless a new reply has
// started (disarm) or a prompt was written by then.
// An input closed already stays closed: a prompt written to it is refused.
func (h *host) keepOpen(tasksRunning, held bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.armed++
	if h.closed {
		return false
	}
	if tasksRunning {
		return true
	}
	var grace time.Duration
	switch {
	case len(h.waiting) > 0:
		grace = echoGrace
	case held:
		grace = heldGrace
	default:
		h.closeLocked()
		return false
	}
	armed := h.armed
	time.AfterFunc(grace, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.armed != armed {
			return
		}
		if len(h.waiting) > 0 {
			log.Printf("claudecode: closing the input with %d prompts never echoed", len(h.waiting))
		}
		h.closeLocked()
	})
	return true
}

// disarm cancels a delayed close: the CLI has started another reply, and the
// result that ends it decides again.
func (h *host) disarm() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.armed++
}

// took matches a prompt the CLI echoed back against those waiting, and takes
// it off the list. It answers with an event per prompt taken, oldest first:
// follow_up, or prompt_taken for the turn's own prompt.
//
// The CLI takes prompts in order, so those older than the one echoed are
// behind it: it was done with them without an echo. Prompts written while it
// replies are answered together, and echoed as one, a line break between
// them. The turn's own prompt is also known by the guidance it starts with,
// should the CLI change the rest. Any other echo, one the CLI adds for
// itself, changes nothing.
func (h *host) took(echo string) []agent.EventType {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.waiting) == 0 {
		return nil
	}
	taken := 0
	for i := range h.waiting {
		if n := echoed(h.waiting[i:], echo); n > 0 {
			taken = i + n
			break
		}
	}
	if taken == 0 && h.first && strings.HasPrefix(strings.TrimSpace(echo), backgroundTaskGuidance) {
		taken = 1
	}
	if taken == 0 {
		// Logged because a CLI that changed how it echoes prompts would leave
		// every prompt untaken. Sizes only: prompts are the user's.
		log.Printf("claudecode: an echo of %d bytes is not a prompt waiting (%d waiting, the oldest %d bytes)",
			len(echo), len(h.waiting), len(h.waiting[0]))
		return nil
	}
	h.waiting = h.waiting[taken:]
	events := make([]agent.EventType, taken)
	for i := range events {
		events[i] = agent.EventFollowUp
	}
	if h.first {
		// Taking the turn's own prompt is not a follow-up the agent is
		// starting on.
		h.first = false
		events[0] = agent.EventPromptTaken
	}
	return events
}

// echoed is how many of the prompts, from the first on, echo is made of: one,
// or several joined by line breaks. 0 when it is anything else.
func echoed(prompts []string, echo string) int {
	rest := strings.TrimSpace(echo)
	for i, prompt := range prompts {
		after, ok := strings.CutPrefix(rest, strings.TrimSpace(prompt))
		if !ok {
			return 0
		}
		if after == "" {
			return i + 1
		}
		// The spaces a prompt ends in are echoed too, before the line break.
		rest = strings.TrimSpace(after)
		if !strings.Contains(after[:len(after)-len(rest)], "\n") {
			return 0
		}
	}
	return 0
}

// Sent with each task prompt, including resumes. CLI system-prompt snapshots
// can otherwise keep new lifecycle guidance out of existing conversations.
const backgroundTaskGuidance = `Agenttik keeps this turn open while background tasks are running,
and the user can keep writing to you meanwhile. Do not wait idly for a
background task: end your reply, and a task notification or the user's next
message will wake you.
Once the user's requested work is complete, stop disposable background helpers
you started that are no longer needed, using TaskStop where available, before
your final reply. Keep waiting for tests, builds, or agents whose results are
still needed. A task that only waits for one of those is not disposable: it is
how you are woken when the work it watches finishes, so give it a timeout.
Do not stop work just to end the turn, or stop processes the user
explicitly asked to keep running.`

// sendPrompt writes the turn's first prompt, which waits to be taken like
// any other. A result is not proof that it was: on a resumed conversation the
// CLI first answers the task notifications the previous process left behind,
// and each of those replies is a result of its own, carrying a synthetic
// message agenttik never even shows. Closing stdin on one of them -- the new
// process knows of no background task yet, so nothing holds it open -- leaves
// the turn deaf for the rest of its life, still running, still starting work,
// with no way to write to it. This needs --replay-user-messages, which
// buildArgs passes; keepOpen bounds the wait for an echo that never comes.
func (h *host) sendPrompt(prompt string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := backgroundTaskGuidance + "\n\n" + prompt
	if err := h.write(userLine(line)); err != nil {
		return err
	}
	h.waiting = append(h.waiting, line)
	h.first = true
	return nil
}

// sendUser writes a follow-up, which waits until the CLI takes it. It cancels
// a delayed close: the result of the reply it gets decides again.
func (h *host) sendUser(prompt string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.write(userLine(prompt)); err != nil {
		return err
	}
	h.waiting = append(h.waiting, prompt)
	h.armed++
	return nil
}

func userLine(prompt string) userInput {
	return userInput{Type: "user", Message: userMessage{Role: "user", Content: prompt}}
}

func (h *host) answerTool(requestID string, input json.RawMessage, allow bool, message string) error {
	result := permissionResult{Behavior: "deny", Message: message}
	if allow {
		result = permissionResult{Behavior: "allow", UpdatedInput: input}
		if len(input) == 0 {
			result.UpdatedInput = json.RawMessage("{}")
		}
	}
	return h.send(controlResponse{Type: "control_response", Response: controlResponseRef{
		Subtype: "success", RequestID: requestID, Response: result}})
}

// refuse answers a control request this host does not handle, so the CLI
// does not wait on it forever.
func (h *host) refuse(requestID, subtype string) error {
	return h.send(controlResponse{Type: "control_response", Response: controlResponseRef{
		Subtype: "error", RequestID: requestID, Error: "unsupported control request: " + subtype}})
}

// handleControl turns a can_use_tool request into a request the user
// answers. Without a host (an isolated request) nothing is asked: the CLI was
// started without stdio prompts and never sends one.
func (p *streamParser) handleControl(env envelope, out chan<- agent.Event) {
	if p.host == nil || env.RequestID == "" || env.Request == nil {
		return
	}
	req := env.Request
	if req.Subtype != "can_use_tool" {
		p.host.refuse(env.RequestID, req.Subtype)
		return
	}
	h, id, input := p.host, env.RequestID, req.Input
	if req.ToolName == askUserQuestion {
		questions, err := askedQuestions(input)
		if err != nil || len(questions) == 0 {
			h.answerTool(id, nil, false, "agenttik could not read these questions. Ask in your reply instead.")
			return
		}
		a := agent.NewApproval(id, "Question", "", "", func(r agent.Reply) error {
			if !r.Allow {
				return h.answerTool(id, nil, false, "The user declined to answer.")
			}
			answered, err := withAnswers(input, r.Answers)
			if err != nil {
				return err
			}
			return h.answerTool(id, answered, true, "")
		})
		a.Questions = questions
		a.Subagent = req.AgentID != ""
		out <- agent.Event{Type: agent.EventApproval, Approval: a}
		return
	}
	name := req.DisplayName
	if name == "" {
		name = req.ToolName
	}
	a := agent.NewApproval(id, name, req.Description, string(input), func(r agent.Reply) error {
		return h.answerTool(id, input, r.Allow, "The user denied this tool call.")
	})
	a.Subagent = req.AgentID != ""
	out <- agent.Event{Type: agent.EventApproval, Approval: a}
}

// askInput is AskUserQuestion's input. Questions have no id; the CLI keys
// answers by the question text.
type askInput struct {
	Questions []struct {
		Question string `json:"question"`
		Header   string `json:"header"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
		MultiSelect bool `json:"multiSelect"`
	} `json:"questions"`
}

func askedQuestions(input json.RawMessage) ([]agent.Question, error) {
	var in askInput
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	var out []agent.Question
	for _, q := range in.Questions {
		// Typed answers are always allowed, as the CLI's own "Other" is.
		question := agent.Question{ID: q.Question, Header: q.Header, Question: q.Question,
			Multi: q.MultiSelect, Other: true}
		for _, o := range q.Options {
			question.Options = append(question.Options, agent.QuestionOption{Label: o.Label, Description: o.Description})
		}
		out = append(out, question)
	}
	return out, nil
}

// withAnswers adds the answers to the tool's input, which is the shape the CLI
// reads them back in: question text to answer, several joined by commas.
func withAnswers(input json.RawMessage, answers map[string][]string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return nil, err
	}
	joined := make(map[string]string, len(answers))
	for question, picked := range answers {
		joined[question] = strings.Join(picked, ", ")
	}
	encoded, err := json.Marshal(joined)
	if err != nil {
		return nil, err
	}
	fields["answers"] = encoded
	return json.Marshal(fields)
}
