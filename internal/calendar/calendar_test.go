package calendar

import (
	"slices"
	"testing"
)

func mk(days ...int32) *Calendar {
	set := map[int32]struct{}{}
	for _, d := range days {
		set[d] = struct{}{}
	}
	return New(set)
}

func TestBetween(t *testing.T) {
	c := mk(100, 101, 104, 105, 108) // gaps = weekends/holidays
	got := c.Between(101, 105)
	if !slices.Equal(got, []int32{101, 104, 105}) {
		t.Fatalf("got %v", got)
	}
}

func TestBetweenBounds(t *testing.T) {
	c := mk(100, 101)
	if got := c.Between(102, 200); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := c.Between(105, 101); len(got) != 0 { // last < first
		t.Fatalf("got %v", got)
	}
	if c.Last() != 101 || c.Len() != 2 {
		t.Fatalf("Last=%d Len=%d", c.Last(), c.Len())
	}
}
