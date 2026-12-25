// Package shard assigns underlyings to alphabetical range shards. Boundaries
// are quantiles of the underlyings sampled from daily_agg's ticker column in
// phase 1's pre-pass, so shards are roughly even by row count (spec §3).
package shard

import (
	"slices"
	"sort"
)

type Ranges struct {
	bounds []string // len = N-1; shard i is [bounds[i-1], bounds[i])
}

func Compute(samples []string, n int) Ranges {
	if n < 1 {
		n = 1
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	var bounds []string
	for i := 1; i < n; i++ {
		q := i * len(sorted) / n
		if q >= len(sorted) {
			break
		}
		b := sorted[q]
		if len(bounds) == 0 || bounds[len(bounds)-1] != b {
			bounds = append(bounds, b)
		}
	}
	return Ranges{bounds: bounds}
}

// Index returns the shard for an underlying: the number of boundaries <= u.
func (r Ranges) Index(u string) int {
	return sort.Search(len(r.bounds), func(i int) bool { return r.bounds[i] > u })
}

func (r Ranges) N() int { return len(r.bounds) + 1 }
