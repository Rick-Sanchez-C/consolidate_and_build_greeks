// Package derive computes the columns that are a pure function of other
// columns: days to expiry, log moneyness in units of 1e-4, and the
// in/at/out-of-the-money class (spec section 4).
package derive

import "math"

// ATMBandBP is the half-width of the at-the-money band, in the same 1e-4 units
// as MoneynessBP: 100 is one percent of spot.
const ATMBandBP = 100

// DTE is calendar days from the trade date to expiry, the same measure the
// pricing model divides by 365.
func DTE(date, expiry int32) int16 { return int16(expiry - date) }

// MoneynessBP is ln(spot/strike) scaled by 10000 and rounded to the nearest
// integer, away from zero on ties. The log is symmetric about zero, so a rise
// and a fall of the same proportion give opposite values. Nil when spot or
// strike is missing or non-positive.
func MoneynessBP(spot, strike *float64) *int32 {
	if spot == nil || strike == nil || *spot <= 0 || *strike <= 0 {
		return nil
	}
	v := int32(math.Round(math.Log(*spot / *strike) * 10000))
	return &v
}

// MoneyClass labels a row ITM, ATM or OTM. Within ATMBandBP of the money the
// class is ATM regardless of type; outside it, a call with spot above strike
// is in the money and a put is out, and the reverse below.
func MoneyClass(bp *int32, call bool) *string {
	if bp == nil {
		return nil
	}
	atm, itm, otm := "ATM", "ITM", "OTM"
	switch {
	case *bp >= -ATMBandBP && *bp <= ATMBandBP:
		return &atm
	case (*bp > 0) == call:
		return &itm
	default:
		return &otm
	}
}
