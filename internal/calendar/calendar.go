// Package calendar holds the observed trading days of a year — the union of
// dates seen in daily_agg and quotes_bid_ask (spec §1: no external market
// calendar) — and expands a contract's [first_seen, min(expiry, year end)]
// window into concrete trading days.
package calendar

import (
	"slices"
	"sort"
)

type Calendar struct {
	days []int32 // sorted ascending, unique
}

func New(set map[int32]struct{}) *Calendar {
	days := make([]int32, 0, len(set))
	for d := range set {
		days = append(days, d)
	}
	slices.Sort(days)
	return &Calendar{days: days}
}

// Between returns the trading days d with first <= d <= last.
// The returned slice aliases internal storage; callers must not mutate it.
func (c *Calendar) Between(first, last int32) []int32 {
	if last < first || len(c.days) == 0 {
		return nil
	}
	lo := sort.Search(len(c.days), func(i int) bool { return c.days[i] >= first })
	hi := sort.Search(len(c.days), func(i int) bool { return c.days[i] > last })
	return c.days[lo:hi]
}

func (c *Calendar) Last() int32 {
	if len(c.days) == 0 {
		return 0
	}
	return c.days[len(c.days)-1]
}

func (c *Calendar) Len() int { return len(c.days) }
