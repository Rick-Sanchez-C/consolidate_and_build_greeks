// Package fill carries quote values forward through time. A missing quote
// means the market printed no change, not that data is absent (spec section
// 2), so each absent side takes the most recent valid value in the sequence
// eod(d-1) -> sod(d) -> sod15(d) -> eod(d) -> sod(d+1).
//
// The package is deliberately free of parquet and of model types so the
// cascade can be tested on its own.
package fill

// Provenance codes. The code records where the value was last observed, not
// which slot it was copied from: a value that reaches today's EOD via today's
// SOD, having been printed yesterday, is CodeEarlierDay.
const (
	CodeObserved   uint8 = 0
	CodeSameDay    uint8 = 1
	CodeEarlierDay uint8 = 2
	CodeCarry      uint8 = 3
	CodeNone       uint8 = 4
	// CodeZeroFlag is added when the original entry was the 0.0 sentinel
	// rather than null. It combines with every code, including CodeNone.
	CodeZeroFlag uint8 = 8
)

type Snap struct {
	Bid, Ask *float64
}

type Day struct {
	Date            int32
	Sod, Sod15, Eod Snap
}

type Codes struct {
	SodBid, SodAsk, Sod15Bid, Sod15Ask, EodBid, EodAsk uint8
}

// Carry is the state entering the first day of a year: the last valid EOD of
// each side from the previous year.
type Carry struct {
	Bid, Ask *float64
}

// side is the running state of one side (bid or ask) of one contract.
type side struct {
	val       *float64
	originDay int32
	fromCarry bool
	held      bool
}

func (s *side) seed(c *float64) {
	if c != nil && *c > 0 {
		s.val, s.fromCarry, s.held = c, true, true
	}
}

// step folds one observation into the state and returns the provenance code
// for this slot on this day.
func (s *side) step(obs *float64, day int32) (*float64, uint8) {
	var flag uint8
	if obs != nil && *obs == 0 {
		flag = CodeZeroFlag
	}
	if obs != nil && *obs > 0 {
		s.val, s.originDay, s.fromCarry, s.held = obs, day, false, true
		return obs, CodeObserved
	}
	if !s.held {
		return nil, CodeNone | flag
	}
	switch {
	case s.fromCarry:
		return s.val, CodeCarry | flag
	case s.originDay == day:
		return s.val, CodeSameDay | flag
	default:
		return s.val, CodeEarlierDay | flag
	}
}

// Contract fills the six sides of every day of one contract, in place, and
// returns one Codes per day. days must be sorted ascending by Date and must
// all belong to the same ticker.
func Contract(days []Day, c Carry) []Codes {
	var bid, ask side
	bid.seed(c.Bid)
	ask.seed(c.Ask)
	out := make([]Codes, len(days))
	for i := range days {
		d := &days[i]
		var k Codes
		d.Sod.Bid, k.SodBid = bid.step(d.Sod.Bid, d.Date)
		d.Sod.Ask, k.SodAsk = ask.step(d.Sod.Ask, d.Date)
		d.Sod15.Bid, k.Sod15Bid = bid.step(d.Sod15.Bid, d.Date)
		d.Sod15.Ask, k.Sod15Ask = ask.step(d.Sod15.Ask, d.Date)
		d.Eod.Bid, k.EodBid = bid.step(d.Eod.Bid, d.Date)
		d.Eod.Ask, k.EodAsk = ask.step(d.Eod.Ask, d.Date)
		out[i] = k
	}
	return out
}
