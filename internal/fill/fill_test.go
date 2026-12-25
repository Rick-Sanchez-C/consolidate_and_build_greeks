package fill

import "testing"

func f(v float64) *float64 { return &v }

func snap(b, a *float64) Snap { return Snap{Bid: b, Ask: a} }

// got reports the six filled values of one day as a comparable slice.
func vals(d Day) [6]*float64 {
	return [6]*float64{d.Sod.Bid, d.Sod.Ask, d.Sod15.Bid, d.Sod15.Ask, d.Eod.Bid, d.Eod.Ask}
}

func eq(t *testing.T, label string, got *float64, want *float64) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil || want == nil:
		t.Errorf("%s: got %v want %v", label, got, want)
	case *got != *want:
		t.Errorf("%s: got %v want %v", label, *got, *want)
	}
}

func TestIntradayCascade(t *testing.T) {
	// SOD ask is a zero sentinel, SOD15 and EOD are absent; all three asks
	// must end up at the only observed ask of the day, which is the SOD bid's
	// counterpart on SOD15.
	days := []Day{{
		Date:  100,
		Sod:   snap(f(1.0), f(0.0)),
		Sod15: snap(nil, f(1.2)),
		Eod:   snap(nil, nil),
	}}
	codes := Contract(days, Carry{})
	v := vals(days[0])
	eq(t, "sod_bid", v[0], f(1.0))
	eq(t, "sod_ask", v[1], nil) // nothing valid earlier in the sequence
	eq(t, "sod15_bid", v[2], f(1.0))
	eq(t, "sod15_ask", v[3], f(1.2))
	eq(t, "eod_bid", v[4], f(1.0))
	eq(t, "eod_ask", v[5], f(1.2))
	c := codes[0]
	if c.SodBid != CodeObserved {
		t.Errorf("sod_bid code %d want %d", c.SodBid, CodeObserved)
	}
	if c.SodAsk != CodeNone|CodeZeroFlag {
		t.Errorf("sod_ask code %d want %d", c.SodAsk, CodeNone|CodeZeroFlag)
	}
	if c.Sod15Bid != CodeSameDay {
		t.Errorf("sod15_bid code %d want %d", c.Sod15Bid, CodeSameDay)
	}
	if c.Sod15Ask != CodeObserved {
		t.Errorf("sod15_ask code %d want %d", c.Sod15Ask, CodeObserved)
	}
	if c.EodBid != CodeSameDay {
		t.Errorf("eod_bid code %d want %d", c.EodBid, CodeSameDay)
	}
	if c.EodAsk != CodeSameDay {
		t.Errorf("eod_ask code %d want %d", c.EodAsk, CodeSameDay)
	}
}

func TestCrossDayAndOriginRule(t *testing.T) {
	// Day 2 observes nothing. Its SOD takes day 1's EOD, so its code is
	// CodeEarlierDay. Its EOD then takes its own SOD, but the value was last
	// printed on day 1, so the code is still CodeEarlierDay, not CodeSameDay.
	days := []Day{
		{Date: 100, Sod: snap(f(2.0), f(2.5)), Sod15: snap(f(2.1), f(2.6)), Eod: snap(f(2.2), f(2.7))},
		{Date: 101, Sod: snap(nil, nil), Sod15: snap(nil, nil), Eod: snap(nil, nil)},
	}
	codes := Contract(days, Carry{})
	v := vals(days[1])
	for i, want := range [6]*float64{f(2.2), f(2.7), f(2.2), f(2.7), f(2.2), f(2.7)} {
		eq(t, "day2 value", v[i], want)
	}
	c := codes[1]
	for _, got := range []uint8{c.SodBid, c.SodAsk, c.Sod15Bid, c.Sod15Ask, c.EodBid, c.EodAsk} {
		if got != CodeEarlierDay {
			t.Errorf("code %d want %d (origin is day 1, not same day)", got, CodeEarlierDay)
		}
	}
}

func TestCarryFromPreviousYear(t *testing.T) {
	days := []Day{{Date: 100, Sod: snap(nil, f(0.0)), Sod15: snap(nil, nil), Eod: snap(nil, nil)}}
	codes := Contract(days, Carry{Bid: f(3.0), Ask: f(3.5)})
	v := vals(days[0])
	eq(t, "sod_bid", v[0], f(3.0))
	eq(t, "sod_ask", v[1], f(3.5))
	if codes[0].SodBid != CodeCarry {
		t.Errorf("sod_bid code %d want %d", codes[0].SodBid, CodeCarry)
	}
	if codes[0].SodAsk != CodeCarry|CodeZeroFlag {
		t.Errorf("sod_ask code %d want %d", codes[0].SodAsk, CodeCarry|CodeZeroFlag)
	}
}

func TestNothingAvailable(t *testing.T) {
	days := []Day{{Date: 100, Sod: snap(nil, nil), Sod15: snap(nil, nil), Eod: snap(nil, nil)}}
	codes := Contract(days, Carry{})
	for i, got := range vals(days[0]) {
		if got != nil {
			t.Errorf("side %d: got %v want nil", i, *got)
		}
	}
	c := codes[0]
	for _, got := range []uint8{c.SodBid, c.SodAsk, c.Sod15Bid, c.Sod15Ask, c.EodBid, c.EodAsk} {
		if got != CodeNone {
			t.Errorf("code %d want %d", got, CodeNone)
		}
	}
}

func TestZeroFlagOnObservedIsNeverSet(t *testing.T) {
	days := []Day{{Date: 100, Sod: snap(f(1.0), f(1.1)), Sod15: snap(f(1.0), f(1.1)), Eod: snap(f(1.0), f(1.1))}}
	codes := Contract(days, Carry{})
	c := codes[0]
	for _, got := range []uint8{c.SodBid, c.SodAsk, c.Sod15Bid, c.Sod15Ask, c.EodBid, c.EodAsk} {
		if got != CodeObserved {
			t.Errorf("code %d want %d", got, CodeObserved)
		}
	}
}
