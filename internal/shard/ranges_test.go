package shard

import "testing"

func TestIndexMonotonicAndBalanced(t *testing.T) {
	var samples []string
	for _, u := range []string{"AAPL", "AMD", "GME", "MSFT", "NVDA", "SPY", "TSLA", "ZM"} {
		for i := 0; i < 10; i++ {
			samples = append(samples, u)
		}
	}
	r := Compute(samples, 4)
	if r.N() != 4 {
		t.Fatalf("N = %d", r.N())
	}
	prev := -1
	counts := make([]int, 4)
	for _, u := range []string{"A", "AAPL", "AMD", "GME", "MSFT", "NVDA", "SPY", "TSLA", "ZM", "ZZZZ"} {
		i := r.Index(u)
		if i < prev || i < 0 || i >= 4 {
			t.Fatalf("Index(%q) = %d after %d", u, i, prev)
		}
		prev = i
		counts[i]++
	}
	for i, c := range counts {
		if c == 0 {
			t.Fatalf("shard %d empty: %v", i, counts)
		}
	}
}

func TestComputeFewSamples(t *testing.T) {
	r := Compute([]string{"SPY"}, 8) // fewer distinct samples than shards
	if got := r.Index("SPY"); got < 0 || got >= r.N() {
		t.Fatalf("Index = %d", got)
	}
	if r.N() < 1 {
		t.Fatal("must have at least one shard")
	}
}
