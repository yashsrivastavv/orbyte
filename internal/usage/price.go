package usage

import (
	"strings"
)

// Prices are USD per million tokens, from Anthropic's pricing page
// (platform.claude.com/docs/en/about-claude/pricing, December 2026). Cache
// writes use the 5-minute rate: transcripts do not say which was used.
type price struct{ in, cacheWrite, cacheRead, out float64 }

var prices = map[string]price{
	"fable-5.2": {8, 10, 0.20, 40}, "mythos-5.2": {8, 10, 0.20, 40},
	"fable-5.1": {10, 12.50, 0.25, 50}, "mythos-5.1": {10, 12.50, 0.25, 50},
	"fable-5": {10, 12.50, 1, 50}, "mythos-5": {10, 12.50, 1, 50},
	"opus-5.5": {4, 5, 0.20, 20}, "opus-5": {5, 6.25, 0.50, 25},
	"opus-4.8": {5, 6.25, 0.50, 25}, "opus-4.7": {5, 6.25, 0.50, 25}, "opus-4.6": {5, 6.25, 0.50, 25},
	"opus-4.5": {5, 6.25, 0.50, 25}, "opus-4.1": {15, 18.75, 1.50, 75}, "opus-4": {15, 18.75, 1.50, 75},
	"sonnet-5.5": {2, 2.50, 0.10, 10}, "sonnet-5": {2, 2.50, 0.20, 10},
	"sonnet-4.6": {3, 3.75, 0.30, 15}, "sonnet-4.5": {3, 3.75, 0.30, 15}, "sonnet-4": {3, 3.75, 0.30, 15},
	"haiku-4.5": {1, 1.25, 0.10, 5},
}

// Haiku 5.5 is priced by prompt size: up to 100k tokens, then more.
var haiku55 = [2]price{{0.10, 0.125, 0.01, 0.50}, {0.50, 0.625, 0.05, 2.50}}

// modelKey turns a model id such as "claude-opus-4-1-20250805" or
// "claude-sonnet-5-5" into "opus-4.1" / "sonnet-5.5".
func modelKey(model string) string {
	parts := strings.Split(strings.ToLower(model), "-")
	for i, p := range parts {
		switch p {
		case "fable", "mythos", "opus", "sonnet", "haiku":
			var ver []string
			for _, q := range parts[i+1:] {
				if len(q) > 2 || q == "" || strings.Trim(q, "0123456789") != "" {
					break // a date such as 20250805, or a suffix
				}
				ver = append(ver, q)
			}
			return p + "-" + strings.Join(ver, ".")
		}
	}
	return ""
}

// Cost prices one message's tokens; ok is false for a model with no price.
func Cost(model string, in, out, cacheWrite, cacheRead int64) (float64, bool) {
	k := modelKey(model)
	var p price
	switch {
	case k == "haiku-5.5":
		p = haiku55[0]
		if in+cacheWrite+cacheRead > 100_000 {
			p = haiku55[1]
		}
	default:
		var ok bool
		if p, ok = prices[k]; !ok {
			return 0, false
		}
	}
	return (float64(in)*p.in + float64(cacheWrite)*p.cacheWrite + float64(cacheRead)*p.cacheRead + float64(out)*p.out) / 1e6, true
}
