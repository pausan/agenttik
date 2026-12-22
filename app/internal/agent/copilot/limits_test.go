package copilot

import (
	"testing"

	"github.com/pausan/agenttik/app/internal/agent"
)

// The shape is assistant.usage in the CLI's own session-events.schema.json.
func TestUsageMovesTheMainContextAndQuota(t *testing.T) {
	out := make(chan agent.Event, 16)
	p := &streamParser{}
	for _, line := range []string{
		`{"type":"assistant.usage","data":{"model":"m","inputTokens":5000,"outputTokens":10,"quotaSnapshots":{"premium_interactions":{"isUnlimitedEntitlement":false,"entitlementRequests":300,"usedRequests":75,"overage":0,"remainingPercentage":75,"resetDate":"2027-01-01T00:00:00Z"}}}}`,
		`{"type":"assistant.usage","data":{"model":"m","inputTokens":90000,"outputTokens":10,"parentToolCallId":"call_1"}}`,
	} {
		p.handleLine([]byte(line), out)
	}
	close(out)
	var contexts []int64
	var limits []agent.RateLimit
	for ev := range out {
		if ev.Type == agent.EventUsage {
			contexts = append(contexts, ev.Usage.ContextTokens)
		}
		limits = append(limits, ev.Limits...)
	}
	if len(contexts) != 1 || contexts[0] != 5000 {
		t.Errorf("main context readings = %v, want only the main agent's 5000", contexts)
	}
	if p.total.InputTokens != 95000 {
		t.Errorf("task input = %d, want both agents' 95000", p.total.InputTokens)
	}
	if len(limits) != 1 || limits[0].Primary.UsedPercent != 25 || limits[0].Primary.ResetsAt == 0 {
		t.Errorf("quota = %+v", limits)
	}
}
