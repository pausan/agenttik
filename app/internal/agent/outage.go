package agent

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// OutageKind says why a provider could not answer when the request itself was
// fine. The same conversation goes on by itself once the cause has passed, so
// the caller waits and picks it up again. Anything else is NoOutage: the
// failure stands and the task stops.
//
// Only turn-level failures are read: the error a provider ends a turn with, or
// what a crashed CLI left on stderr. A tool result that happens to contain
// "connection refused" is the agent's own work and never reaches this.
type OutageKind int

const (
	NoOutage     OutageKind = iota
	Unreachable             // no connection between this machine and the service
	Unavailable             // the service answered with a 5xx, an overload or a rate limit
	AtCapacity              // the model has no room right now
	SessionLimit            // the subscription's 5-hour allowance is spent
	// UnnamedLimit is a spent allowance the provider did not name. It can be
	// the weekly one, which is not waited out: the caller has to find out.
	UnnamedLimit
)

// The signs are matched against the lowercased failure. Substrings rather than
// patterns: the CLIs wrap HTTP in their own wording and all of it moves
// between releases, so this reads for the vocabulary they share.
var (
	sessionLimitSigns = []string{"session limit", "5-hour limit", "five-hour limit"}
	unnamedLimitSigns = []string{"hit your usage limit", "usage limit reached", "hit your limit"}

	// finalSigns are read before the outages below: waiting does not refill a
	// balance or a weekly allowance, nor fix a certificate, whatever else the
	// message says.
	finalSigns = []string{
		"weekly limit", "spend limit", "spend cap", "quota", "credit balance", "out of credits",
		"certificate", "content_filter",
	}

	unreachableSigns = []string{
		"connection error", "connection refused", "connection reset", "connection closed", "connection lost",
		"econnrefused", "econnreset", "enotfound", "etimedout", "epipe", "eai_again",
		"socket hang up", "fetch failed", "network error", "getaddrinfo", "no such host",
		"temporary failure in name resolution", "failed to lookup address", "tls handshake",
		"unable to connect to api", "can't reach the api", "check your internet", "no internet",
		"stream disconnected", "error sending request",
	}

	unavailableSigns = []string{
		"overloaded", "server error", "bad gateway", "service unavailable",
		"gateway timeout", "upstream connect error", "high demand",
		"api error: 500", "api error: 502", "api error: 503", "api error: 504", "api error: 529",
		"rate limit", "rate_limit", "too many requests",
	}

	// Short enough to turn up inside an id or a longer word.
	unreachableWords = regexp.MustCompile(`\b(dns|offline)\b`)
	unavailableWords = regexp.MustCompile(`\b429\b`)
)

// Outage reads a failure: why the provider was away, and when it said it would
// be back. A zero time means it did not say. A time already past is returned
// as it is: the wait is over.
func Outage(failure string, now time.Time) (OutageKind, time.Time) {
	// CLIs differ in the apostrophe they print.
	text := strings.ReplaceAll(strings.ToLower(failure), "’", "'")
	has := func(signs []string) bool {
		for _, sign := range signs {
			if strings.Contains(text, sign) {
				return true
			}
		}
		return false
	}
	kind := NoOutage
	switch {
	case strings.Contains(text, "at capacity"):
		kind = AtCapacity
	// Before the spend limits: "You've hit your individual spend limit … your
	// session limit resets 9:50pm" goes on at 9:50pm.
	case has(sessionLimitSigns):
		kind = SessionLimit
	case has(unnamedLimitSigns):
		kind = UnnamedLimit
	case has(finalSigns):
	case has(unreachableSigns) || unreachableWords.MatchString(text):
		kind = Unreachable
	case has(unavailableSigns) || unavailableWords.MatchString(text):
		kind = Unavailable
	}
	if kind == NoOutage {
		return NoOutage, time.Time{}
	}
	return kind, resetAt(failure, now)
}

// resetClock matches the reset the CLIs print: "resets 1pm (Europe/Madrid)",
// "resets Sep 15, 4pm (Europe/Madrid)", "try again at 10:55 PM" and "try again
// at Nov 8th, 2026 12:20 AM".
var resetClock = regexp.MustCompile(`(?i)(?:resets|try again at)\s+` +
	`(?:([a-z]{3}) (\d{1,2})(?:st|nd|rd|th)?,?\s+(?:(\d{4}),?\s+)?)?` +
	`(\d{1,2})(?::(\d{2}))?\s*([ap]m)(?:\s*\(([^)]+)\))?`)

// resetAt reads the reset a provider volunteers with its allowance failure,
// zero when it gives none. Older versions of Claude Code append it as
// "…limit reached|<unix>".
func resetAt(failure string, now time.Time) time.Time {
	if pipe := strings.LastIndex(failure, "|"); pipe >= 0 {
		stamp, err := strconv.ParseInt(strings.TrimSpace(failure[pipe+1:]), 10, 64)
		switch {
		case err != nil || stamp <= 0:
		// Seconds or milliseconds: no plausible reset is 2286 or later, so
		// the magnitude says which unit was meant.
		case stamp > 1e11:
			return time.UnixMilli(stamp)
		default:
			return time.Unix(stamp, 0)
		}
	}
	m := resetClock.FindStringSubmatch(failure)
	if m == nil {
		return time.Time{}
	}
	loc := time.Local
	if m[7] != "" {
		if zone, err := time.LoadLocation(m[7]); err == nil {
			loc = zone
		}
	}
	now = now.In(loc)
	hour, _ := strconv.Atoi(m[4])
	minute, _ := strconv.Atoi(m[5])
	if hour < 1 || hour > 12 || minute > 59 {
		return time.Time{}
	}
	hour %= 12
	if strings.EqualFold(m[6], "pm") {
		hour += 12
	}
	if m[1] == "" {
		at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, loc)
		// The next time the clock reads that. One just gone by is a reset that
		// has happened, not tomorrow's.
		if at.Before(now.Add(-time.Hour)) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, hour, minute, 0, 0, loc)
		}
		return at
	}
	month, err := time.Parse("Jan", m[1])
	if err != nil {
		return time.Time{}
	}
	day, _ := strconv.Atoi(m[2])
	year, _ := strconv.Atoi(m[3])
	if year == 0 {
		year = now.Year()
		// A reset in January read in December.
		if month.Month() < now.Month()-6 {
			year++
		}
	}
	return time.Date(year, month.Month(), day, hour, minute, 0, 0, loc)
}

// sessionWindow is how long a session allowance lasts.
const sessionWindow = 5 * time.Hour

// NameLimit tells which allowance an UnnamedLimit was, from the provider's own
// reading of the subscription, empty when it gave none, and the reset its
// failure named. It is a SessionLimit when that window alone is spent; a spent
// weekly or per-model one is NoOutage. When no window reads as spent, a reset
// within five hours is taken for the session's.
func NameLimit(limits []RateLimit, resetAt, now time.Time) (OutageKind, time.Time) {
	var session *RateLimitWindow
	for _, limit := range limits {
		for _, window := range []*RateLimitWindow{limit.Primary, limit.Secondary} {
			if window == nil || window.UsedPercent < 100 {
				continue
			}
			// Codex sizes its windows; Claude Code names its buckets.
			minutes := window.WindowDurationMins
			if minutes > int64(sessionWindow/time.Minute) ||
				minutes == 0 && limit.LimitID != "five_hour" && limit.LimitID != "session" {
				return NoOutage, time.Time{}
			}
			session = window
		}
	}
	if session != nil {
		if session.ResetsAt > 0 {
			resetAt = time.Unix(session.ResetsAt, 0)
		}
		return SessionLimit, resetAt
	}
	// A little over: the two clocks can differ, and resets are printed to the
	// minute.
	if !resetAt.IsZero() && resetAt.Sub(now) <= sessionWindow+5*time.Minute {
		return SessionLimit, resetAt
	}
	return NoOutage, time.Time{}
}
