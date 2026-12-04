package render

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dshills/realitycheck/internal/schema"
)

// UsageLine describes what a run's model calls consumed, e.g. "usage: 2
// calls (1 retried), 12,345 input tokens (8,192 from cache), 3,456 output
// tokens, $0.0123 reported cost". A run with no usage (a cache hit) says
// that no call was made.
func UsageLine(u *schema.Usage) string {
	if u == nil || u.Calls == 0 {
		return "usage: no model call made"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "usage: %s", plural(u.Calls, "call"))
	if u.Retries > 0 {
		fmt.Fprintf(&sb, " (%d retried)", u.Retries)
	}
	fmt.Fprintf(&sb, ", %s input tokens", thousands(u.InputTokens))
	switch {
	case u.CacheReadTokens > 0 && u.CacheWriteTokens > 0:
		fmt.Fprintf(&sb, " (%s from cache, %s written to it)", thousands(u.CacheReadTokens), thousands(u.CacheWriteTokens))
	case u.CacheReadTokens > 0:
		fmt.Fprintf(&sb, " (%s from cache)", thousands(u.CacheReadTokens))
	case u.CacheWriteTokens > 0:
		fmt.Fprintf(&sb, " (%s written to cache)", thousands(u.CacheWriteTokens))
	}
	fmt.Fprintf(&sb, ", %s output tokens", thousands(u.OutputTokens))
	if u.CostUSD != nil {
		fmt.Fprintf(&sb, ", $%.4f reported cost", *u.CostUSD)
	}
	return sb.String()
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// thousands formats n with comma separators: 12345 -> "12,345".
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}
