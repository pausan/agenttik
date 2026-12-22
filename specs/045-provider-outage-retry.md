# Going on by itself after a provider outage

A task that stops because its provider is away goes on by itself once the
provider is back. What continues it waits in the queue with a clock on it, and
the task shows as **waiting**. It continues in one of two ways:

- The agent had done nothing yet for the prompt: the same prompt runs again.
- It had already worked on it: sending it again would do the work twice, so
  agenttik sends **go on** (`store.ResumePrompt`) as the user, in the same
  conversation.

## What counts as an outage

`agent.Outage` reads the failure a provider ends a reply with:

| Kind | Examples | Next try |
|------|----------|----------|
| Unreachable | no internet, DNS, connection refused or reset | every minute |
| Unavailable | 5xx, overloaded, rate limit (429) | after 1 minute, doubling up to 15 |
| At capacity | "Selected model is at capacity" | every 30 seconds |
| Session limit | "You've hit your 5-hour limit · resets 1pm (Europe/Madrid)" | a minute after the reset |

Everything else stops the task with its error, as does **Stop**. That includes
a spent weekly or per-model allowance, spend limits, credits and quotas, a
rejected login, a certificate error and an unknown model.

Codex says "You've hit your usage limit … try again at 10:55 PM" for either
allowance. The runner then asks the subscription for its windows
(`SubscriptionLimits`) and `agent.NameLimit` decides: any spent window longer
than five hours stops the task, and a spent 5-hour one waits for its own reset.
When no window reads as spent, or the provider does not answer, a reset within
five hours is taken for the 5-hour one.

A CLI also exits with an error code after a reply that failed. A bare
`exit status 1` after a known failure is dropped, and other text on stderr is
shown without replacing an outage as the reason.

## What the queue holds

A held prompt is an ordinary queued prompt with three extra fields, so
everything the queue already does keeps working: it is drawn in the transcript,
counted in the sidebar's clock badge, editable, forceable and stoppable.

- `retry_at` — when to try again. 0 means the prompt is only waiting its turn.
- `retry_count` — how many attempts it has already cost, which sets the wait.
- `retry_error` — the failure that put it back, which is what the bubble says.

The wait lives on the row rather than in the process. A restart mid-outage
therefore honours the wait it was already serving instead of retrying on the
way up, and a prompt that came due while the app was down is picked up on the
first tick.

Requeueing keeps the prompt's original acceptance time, which is what returns
it to the place in the queue it left rather than behind whatever was queued
while it ran. Queue order is `created_at`, with retries first within the same
millisecond so reinsertion cannot move one behind a follow-up. The waiting
timer keeps counting from that moment too: the wait the user is being told
about started when they sent the prompt, not when the retry was booked. When
prompts go back together, one accepted later than a prompt sent after it takes
that prompt's time, so they run in the order they were sent.

## What continues the task

A turn that waits on background tasks answers several inputs: its own prompt,
the follow-ups it takes ([083](083-background-tasks.md)), and the tasks'
notifications. The runner tracks what is being answered and whether the agent
has done anything for it since. That can be several inputs: prompts written
during a reply are answered together.

- **The failure ends the turn.** Inputs nothing was done for go back as they
  were, for the same retry, in the order they were sent; a follow-up leaves the
  transcript in the same transaction. Otherwise "go on" is queued, once for all
  the agent was answering, also when that was a notification. Follow-ups
  accepted and not started on wait behind it. An error that comes after the
  turn's last reply is out leaves nothing to go on with, and is reported.
- **The turn stays open**, because background tasks still run. "Go on" is
  queued straight away. When it is due, the open turn gets it as a follow-up;
  if the turn has ended by then, or refuses it, it starts the next one. A later
  reply that works removes it, since the agent is going again. An attempt that
  got nowhere leaves the transcript, and so does its error row unless a prompt
  of the user's failed with it. Follow-ups the outage interrupted stay in the
  turn: the CLI has them in its conversation.
- **Any other failure** in a turn that stays open is the reply's: its error row
  stays, the follow-ups it interrupted are left unprocessed for the user to
  send again, and a waiting "go on" is removed.

A resumed conversation can answer an earlier process's notifications before
the turn's own prompt. `prompt_taken` says when it gets to it, and work done
until then is not work for the prompt: the prompt still goes back as it was,
and the turn is kept for what those replies did.

"Go on" runs on the model, subscription and effort of the turn it continues,
ahead of the prompts queued meanwhile. A task holds one at most. It is dropped
when the user sends another prompt, and on Stop, which keeps prompts the user
wrote but not this one. Quitting the app keeps it.

## The wait

The request is the probe. A failed one costs no tokens, so trying for real is
both cheaper and more truthful than a separate health check that could disagree
with the thing it stands for. An attempt without a connection reaches nobody,
so those never slow down.

A reset the provider names beats the backoff: a five-hour wait is one attempt.
It is read from the message, in the time zone it names, plus a minute. A
session limit without a readable reset backs off like an unavailable service.

Nothing gives up. Both escapes are one click: **Send now** on the bubble tries
immediately, **Stop** drops the wait and returns the task to idle.

A clock ticks every fifteen seconds and asks which projects hold a prompt whose
wait is over. An open turn that takes prompts gets it directly. Otherwise the
ordinary scheduler starts it once the project has no active turns. A paused
project queue holds both.

## Keeping the current task first

The oldest prompt must be ready before its task can run. A held retry blocks
all automatic queue dispatch in its project, including tasks using other
models, providers or subscriptions. The saved retry keeps priority across
restarts and after another task finishes a parallel turn. If several tasks
hold retries, the oldest accepted retry goes first. After recovery, the task
drains its own queue before the scheduler moves to another task.

Already running turns finish normally. Explicit Send, Send now and Force send
still start work on request; finishing that work does not release the hold.
Other projects keep running. Stopping the held task or deleting its retry
releases the project queue immediately.

## What the transcript keeps

An attempt that produced nothing — no prose, no tool call, no tokens — is
erased: the turn and its messages go, so an afternoon of retries leaves one
waiting bubble rather than a prompt and an error per attempt, and the turns the
task is said to have spent count only work that happened.

An attempt that did get somewhere first is kept and closed as the failure it
was, and "go on" follows it as a message of the user's.

## Where it shows

- The status dot and the header badge say **waiting**, in amber: work accepted
  that a provider is holding back, which is neither running nor idle.
- The dashed bubble's heading names the provider it is waiting for, and a line
  under it gives the failure and a countdown to the next attempt — the whole
  answer to "is this stuck?".
- The waiting bubble disappears when its prompt starts again. Empty failed
  attempts leave no permanent error message; attempts that produced work keep
  their transcript as described above.
- A schedule whose run hit an outage keeps its run open, so it reads as busy
  and passes over its next slot instead of piling up a run an hour for the
  length of the outage. The retry closes it. See
  [028](028-scheduled-jobs.md).
