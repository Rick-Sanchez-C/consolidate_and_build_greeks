package ticker

import (
	"testing"
	"time"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
)

func TestParseValid(t *testing.T) {
	p, ok := Parse("O:A220318C00125000")
	if !ok {
		t.Fatal("should parse")
	}
	if p.Underlying != "A" || p.OptionType != "C" || p.Strike != 125.0 {
		t.Fatalf("%+v", p)
	}
	if p.Expiry != dates.FromYMD(2022, time.March, 18) {
		t.Fatalf("expiry %s", dates.ToISO(p.Expiry))
	}
}

func TestParseDigitUnderlying(t *testing.T) {
	// underlying with trailing digit must not eat the date
	p, ok := Parse("O:AAPL1230616P00150500")
	if !ok || p.Underlying != "AAPL1" || p.OptionType != "P" || p.Strike != 150.5 {
		t.Fatalf("ok=%v %+v", ok, p)
	}
	if p.Expiry != dates.FromYMD(2023, time.June, 16) {
		t.Fatalf("expiry %s", dates.ToISO(p.Expiry))
	}
}

func TestParseInvalid(t *testing.T) {
	for _, s := range []string{
		"",
		"A220318C00125000",   // no O: prefix
		"O:A220318X00125000", // bad option type
		"O:A221318C00125000", // month 13
		"O:A220318C0012500",  // 7-digit strike
		"O:220318C00125000",  // empty underlying
		"O:A220318C0012500a", // non-digit strike
	} {
		if _, ok := Parse(s); ok {
			t.Fatalf("%q should not parse", s)
		}
	}
}
