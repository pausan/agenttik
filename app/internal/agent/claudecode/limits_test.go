package claudecode

import (
	"testing"
	"time"

	"github.com/pausan/agenttik/app/internal/agent"
)

func TestParseUsage(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip(err)
	}
	year := time.Now().In(zone).Year()
	session := time.Date(year, 12, 22, 10, 0, 0, 0, zone).Unix()
	week := time.Date(year, 12, 25, 18, 30, 0, 0, zone).Unix()

	for name, report := range map[string]string{
		"2.1.354, with pacing": "You are currently using your subscription to power your Claude Code usage\n\n" +
			"Current session: 29% used · 1h 17m of 5h · resets Dec 22, 10am (Europe/Madrid)\n" +
			"Current week (all models): 9% used · day 4 of 7 · resets Dec 25, 6:30pm (Europe/Madrid)\n\n" +
			"What's contributing to your usage?\nLast 24h · 95 requests · 4 sessions\n" +
			"  38%  Start fresh when you switch tasks · run /clear\n  Top skills: /dataviz 4%",
		"older, reset only": "Current session: 29% used · resets Dec 22, 10am (Europe/Madrid)\n" +
			"Current week (all models): 9% used · resets Dec 25, 6:30pm (Europe/Madrid)",
		"details after the reset": "Current session: 29% used · resets Dec 22, 10am (Europe/Madrid) · on pace\n" +
			"Current week (all models): 9% used · resets Dec 25, 6:30pm (Europe/Madrid) · on pace",
	} {
		t.Run(name, func(t *testing.T) {
			limits := parseUsage(report)
			if len(limits) != 2 {
				t.Fatalf("got %d windows, want 2: %+v", len(limits), limits)
			}
			for i, want := range []struct {
				id      string
				percent float64
				reset   int64
			}{{"five_hour", 29, session}, {"seven_day", 9, week}} {
				got := limits[i]
				if got.LimitID != want.id || got.Primary.UsedPercent != want.percent || got.Primary.ResetsAt != want.reset {
					t.Errorf("window %d = %s %+v, want %+v", i, got.LimitID, *got.Primary, want)
				}
			}
		})
	}

	bare := parseUsage("Current week (Fable): 0% used")
	if len(bare) != 1 || bare[0].LimitID != "seven_day_fable" || bare[0].Primary.ResetsAt != 0 {
		t.Errorf("a window with no reset = %+v", bare)
	}
}

func TestRateLimitEvent(t *testing.T) {
	read := func(line string) []agent.RateLimit {
		out := make(chan agent.Event, 4)
		(&streamParser{}).handleLine([]byte(line), out)
		close(out)
		var limits []agent.RateLimit
		for ev := range out {
			limits = append(limits, ev.Limits...)
		}
		return limits
	}

	all := read(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":100,"rateLimitType":"five_hour","isUsingOverage":false,"unifiedWindows":{"seven_day":{"utilization":0.09,"resetsAt":200,"status":"allowed_warning"},"five_hour":{"utilization":0.32,"resetsAt":100,"status":"allowed"}}}}`)
	if len(all) != 2 || all[0].LimitID != "five_hour" || all[0].Primary.UsedPercent != 32 || all[0].ReachedType != "" ||
		all[1].LimitID != "seven_day" || all[1].Primary.UsedPercent != 9 || all[1].Primary.ResetsAt != 200 || all[1].ReachedType != "allowed_warning" {
		t.Errorf("every window should be read: %+v", all)
	}

	// Older versions: one bucket, and a figure only past a warning threshold.
	one := read(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":100,"rateLimitType":"five_hour","utilization":0.91}}`)
	if len(one) != 1 || one[0].Primary.UsedPercent != 91 || one[0].Primary.ResetsAt != 100 {
		t.Errorf("a single bucket = %+v", one)
	}
	if none := read(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":100,"rateLimitType":"five_hour"}}`); len(none) != 0 {
		t.Errorf("a missing figure was read as a percentage: %+v", none)
	}
}
