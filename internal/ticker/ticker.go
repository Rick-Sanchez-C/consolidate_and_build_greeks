// Package ticker parses OCC option tickers:
// O:{UNDERLYING}{YYMMDD}{C|P}{strike*1000, 8 digits}.
// Parsing is anchored on the RIGHT because underlyings may contain digits.
package ticker

import (
	"strconv"
	"strings"
	"time"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
)

type Parsed struct {
	Underlying string
	OptionType string // "C" or "P"
	Strike     float64
	Expiry     int32 // days since epoch
}

// tail = 6 (YYMMDD) + 1 (C/P) + 8 (strike); minimum underlying length 1.
const tail = 15

func Parse(t string) (Parsed, bool) {
	if !strings.HasPrefix(t, "O:") {
		return Parsed{}, false
	}
	s := t[2:]
	if len(s) < tail+1 {
		return Parsed{}, false
	}
	n := len(s)
	strikeStr := s[n-8:]
	cp := s[n-9]
	dateStr := s[n-15 : n-9]
	und := s[:n-15]
	if cp != 'C' && cp != 'P' {
		return Parsed{}, false
	}
	strikeMils, err := strconv.ParseUint(strikeStr, 10, 64)
	if err != nil {
		return Parsed{}, false
	}
	// Go maps 2-digit years 00-68 to 20xx; scope is post-2022 (spec §1).
	exp, err := time.Parse("060102", dateStr)
	if err != nil {
		return Parsed{}, false
	}
	return Parsed{
		Underlying: und,
		OptionType: string(cp),
		Strike:     float64(strikeMils) / 1000,
		Expiry:     dates.FromTime(exp),
	}, true
}
