package derive

import "testing"

func f(v float64) *float64 { return &v }

func TestDTE(t *testing.T) {
	if got := DTE(20090, 20105); got != 15 {
		t.Errorf("got %d want 15", got)
	}
	if got := DTE(20090, 20090); got != 0 {
		t.Errorf("same day: got %d want 0", got)
	}
	if got := DTE(20090, 20089); got != -1 {
		t.Errorf("past expiry: got %d want -1", got)
	}
}

func TestMoneynessBP(t *testing.T) {
	// ln(110/100) = 0.0953102, times 10000, rounded.
	if got := MoneynessBP(f(110), f(100)); got == nil || *got != 953 {
		t.Errorf("got %v want 953", got)
	}
	// ln(100/110) is the exact negative, so the scale is symmetric.
	if got := MoneynessBP(f(100), f(110)); got == nil || *got != -953 {
		t.Errorf("got %v want -953", got)
	}
	if got := MoneynessBP(f(100), f(100)); got == nil || *got != 0 {
		t.Errorf("at the money: got %v want 0", got)
	}
	// Rounding, not truncation: ln(100.006/100)*10000 is 0.59998, which must
	// become 1 rather than 0, and its negative must become -1.
	if got := MoneynessBP(f(100.006), f(100)); got == nil || *got != 1 {
		t.Errorf("rounding up: got %v want 1", got)
	}
	if got := MoneynessBP(f(100), f(100.006)); got == nil || *got != -1 {
		t.Errorf("rounding down: got %v want -1", got)
	}
	if got := MoneynessBP(nil, f(100)); got != nil {
		t.Errorf("nil spot must give nil, got %v", *got)
	}
	if got := MoneynessBP(f(0), f(100)); got != nil {
		t.Errorf("zero spot must give nil, got %v", *got)
	}
	if got := MoneynessBP(f(100), nil); got != nil {
		t.Errorf("nil strike must give nil, got %v", *got)
	}
	// The widest real case measured: strike 0.5 against spot 1725 needs int32.
	// ln(3450)*10000 is 81461.295, verified numerically.
	if got := MoneynessBP(f(1725), f(0.5)); got == nil || *got != 81461 {
		t.Errorf("wide case: got %v want 81461", got)
	}
}

func TestMoneyClass(t *testing.T) {
	i32 := func(v int32) *int32 { return &v }
	cases := []struct {
		bp   *int32
		call bool
		want string
	}{
		{i32(0), true, "ATM"},
		{i32(100), true, "ATM"},
		{i32(-100), false, "ATM"},
		{i32(101), true, "ITM"},
		{i32(101), false, "OTM"},
		{i32(-101), true, "OTM"},
		{i32(-101), false, "ITM"},
	}
	for _, c := range cases {
		got := MoneyClass(c.bp, c.call)
		if got == nil || *got != c.want {
			t.Errorf("bp=%d call=%v: got %v want %s", *c.bp, c.call, got, c.want)
		}
	}
	if got := MoneyClass(nil, true); got != nil {
		t.Errorf("nil moneyness must give nil class, got %v", *got)
	}
}
