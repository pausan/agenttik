package agent

import (
	"strconv"
	"testing"
	"time"
)

func TestOutageClassification(t *testing.T) {
	for _, tc := range []struct {
		failure string
		want    OutageKind
	}{
		{"Selected model is at capacity. Please try a different model.", AtCapacity},
		{"MODEL IS AT CAPACITY", AtCapacity},
		{"service unavailable", Unavailable},
		{"rate limit reached", Unavailable},
		{"exceeded retry limit, last status: 429 Too Many Requests", Unavailable},

		{"connection refused", Unreachable},
		{"API Error: Can't reach the API server — check your internet or DNS (ENOTFOUND)", Unreachable},
		{"API Error: Unable to connect to API (ENOTIMP)", Unreachable},
		{"stream disconnected before completion: error sending request for url (https://chatgpt.com/backend-api/codex/responses)", Unreachable},

		{"You've hit your 5-hour limit · resets 1pm (Europe/Madrid)", SessionLimit},
		{"You've hit your session limit · resets 11:20am (Europe/Madrid)", SessionLimit},
		{"You've hit your individual spend limit · run /usage-credits to raise it, or visit claude.ai/admin-settings/usage · your session limit resets 9:50pm (Europe/Madrid)", SessionLimit},
		{"You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 10:55 PM.", UnnamedLimit},

		{"You've hit your weekly limit · resets Sep 15, 4pm (Europe/Madrid)", NoOutage},
		{"You've hit your Opus limit · resets Sep 15, 4pm (Europe/Madrid)", NoOutage},
		{"You've hit your individual spend limit · run /usage-credits to raise it", NoOutage},
		{"Your workspace is out of credits. Add credits to continue.", NoOutage},
		{"429 You exceeded your current quota, please check your plan and billing details", NoOutage},
		{"Unable to connect to API: SSL certificate has expired", NoOutage},
		{"stream disconnected before completion: Incomplete response returned, reason: content_filter", NoOutage},
		{"Failed to authenticate: this login reached its time limit and cannot be renewed", NoOutage},
		{"No conversation found with session ID: c39d0429-b1a9-4c52-961e-ae9317f70eb0", NoOutage},
		{"exit status 1", NoOutage},
		{"unknown model", NoOutage},
		{"executable file not found", NoOutage},
		{"context capacity exceeded", NoOutage},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			if got, _ := Outage(tc.failure, time.Now()); got != tc.want {
				t.Fatalf("kind = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOutageReset(t *testing.T) {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip(err)
	}
	local := time.Local
	time.Local = madrid
	t.Cleanup(func() { time.Local = local })
	noon := time.Date(2026, 11, 7, 12, 0, 0, 0, madrid)
	for _, tc := range []struct {
		failure string
		now     time.Time
		want    time.Time
	}{
		{"5-hour limit · resets 1pm (Europe/Madrid)", noon, noon.Add(time.Hour)},
		{"5-hour limit · resets 2:10pm (Europe/Madrid)", noon.UTC(), noon.Add(130 * time.Minute)},
		{"5-hour limit · resets 12pm (America/New_York)", noon, noon.Add(6 * time.Hour)},
		// Past midnight, and a reset that has just gone by.
		{"5-hour limit · resets 12:30am (Europe/Madrid)", noon.Add(10 * time.Hour), noon.Add(12*time.Hour + 30*time.Minute)},
		{"5-hour limit · resets 11:59am (Europe/Madrid)", noon, noon.Add(-time.Minute)},
		{"hit your usage limit, or try again at 3:55 PM.", noon, noon.Add(3*time.Hour + 55*time.Minute)},
		{"hit your usage limit, or try again at Nov 8th, 2026 12:20 AM.", noon, noon.Add(12*time.Hour + 20*time.Minute)},
		{"session limit · resets Nov 9, 4pm (Europe/Madrid)", noon, noon.Add(52 * time.Hour)},
		{"session limit · resets Jan 1, 1am (Europe/Madrid)", time.Date(2026, 12, 31, 23, 0, 0, 0, madrid),
			time.Date(2027, 1, 1, 1, 0, 0, 0, madrid)},
		{"usage limit reached|" + strconv.FormatInt(noon.Unix(), 10), noon, noon},
		{"usage limit reached|" + strconv.FormatInt(noon.UnixMilli(), 10), noon, noon},
		{"connection refused", noon, time.Time{}},
		{"session limit · resets soon", noon, time.Time{}},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			if _, got := Outage(tc.failure, tc.now); !got.Equal(tc.want) {
				t.Fatalf("reset = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNameLimit(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	codex := func(session, weekly float64) []RateLimit {
		return []RateLimit{{LimitID: "codex",
			Primary:   &RateLimitWindow{UsedPercent: session, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour).Unix()},
			Secondary: &RateLimitWindow{UsedPercent: weekly, WindowDurationMins: 10080, ResetsAt: now.Add(3 * time.Hour).Unix()}}}
	}
	claude := []RateLimit{{LimitID: "five_hour", Primary: &RateLimitWindow{UsedPercent: 40}},
		{LimitID: "seven_day", Primary: &RateLimitWindow{UsedPercent: 100}}}
	for _, tc := range []struct {
		name   string
		limits []RateLimit
		reset  time.Time
		want   OutageKind
		at     time.Time
	}{
		{"session spent", codex(100, 60), time.Time{}, SessionLimit, now.Add(2 * time.Hour)},
		{"weekly spent, back soon", codex(20, 100), now.Add(3 * time.Hour), NoOutage, time.Time{}},
		{"both spent", codex(100, 100), now.Add(2 * time.Hour), NoOutage, time.Time{}},
		{"weekly named by bucket", claude, now.Add(time.Hour), NoOutage, time.Time{}},
		{"no reading, near reset", nil, now.Add(4 * time.Hour), SessionLimit, now.Add(4 * time.Hour)},
		{"no reading, far reset", nil, now.Add(50 * time.Hour), NoOutage, time.Time{}},
		{"nothing known", nil, time.Time{}, NoOutage, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, at := NameLimit(tc.limits, tc.reset, now); got != tc.want || !at.Equal(tc.at) {
				t.Fatalf("got %v at %v, want %v at %v", got, at, tc.want, tc.at)
			}
		})
	}
}
