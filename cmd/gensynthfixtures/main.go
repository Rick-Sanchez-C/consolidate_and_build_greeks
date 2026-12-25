// Command gensynthfixtures deterministically generates two 100% synthetic
// Parquet test fixtures under testdata/ using fictional option tickers
// (O:SYNA..O:SYNJ) and the CRR American binomial tree:
//
//   - testdata/vendor_sample.parquet: 2,000 filtered rows (strictly positive
//     EOD bid/ask and pre-populated reference IV/greeks) for TestVendorParity
//     and TestVegaBumpFit.
//   - testdata/vendor_sample_pipeline.parquet: 2,000 unfiltered rows sorted by
//     (ticker, date) across 100 synthetic contracts x 20 trading days, mixing
//     observed quotes (~66.9%) with 0.0 bid sentinels, null ask gaps, and null
//     IV rows (~33.1%) for TestPipelineFixtureRecomputeShare.
//
// Contains zero real OPRA or third-party market data.
package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

type splitMix64 struct{ state uint64 }

func (s *splitMix64) next() uint64 {
	s.state += 0x9e3779b97f4a7c15
	z := s.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (s *splitMix64) float64() float64 {
	return float64(s.next()>>11) / (1 << 53)
}

func f64p(v float64) *float64 { return &v }
func f32p(v float64) *float32 { f := float32(v); return &f }
func i64p(v int64) *int64     { return &v }
func i32p(v int32) *int32     { return &v }
func strp(v string) *string   { return &v }

func epochDay(y int, m time.Month, d int) int32 {
	return int32(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func occTicker(sym string, expiryDays int32, call bool, strike float64) string {
	t := time.Unix(int64(expiryDays)*86400, 0).UTC()
	cp := "P"
	if call {
		cp = "C"
	}
	strikeMillis := int64(math.Round(strike * 1000))
	return fmt.Sprintf("O:%s%s%s%08d", sym, t.Format("060102"), cp, strikeMillis)
}

func writeParquet(path string, rows []model.GreeksRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := parquet.NewGenericWriter[model.GreeksRow](f)
	if _, err := w.Write(rows); err != nil {
		_ = f.Close()
		return err
	}
	if err := w.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

type synthContract struct {
	ticker     string
	underlying string
	optType    string
	call       bool
	strike     float64
	expiry     int32
	baseSpot   float64
	baseSigma  float64
}

func buildContracts(rng *splitMix64) []synthContract {
	underlyings := []string{"SYNA", "SYNB", "SYNC", "SYND", "SYNE", "SYNF", "SYNG", "SYNH", "SYNI", "SYNJ"}
	baseExpiry := epochDay(2025, time.June, 20)
	var list []synthContract
	for uIdx, sym := range underlyings {
		baseSpot := 55.0 + float64(uIdx)*32.5
		for c := 0; c < 10; c++ {
			call := c%2 == 0
			optType := "P"
			if call {
				optType = "C"
			}
			mult := 0.85 + 0.035*float64(c)
			strike := math.Round(baseSpot * mult)
			exp := baseExpiry + int32((c%4)*28)
			sigma := 0.20 + 0.45*rng.float64()
			list = append(list, synthContract{
				ticker:     occTicker(sym, exp, call, strike),
				underlying: sym,
				optType:    optType,
				call:       call,
				strike:     strike,
				expiry:     exp,
				baseSpot:   baseSpot,
				baseSigma:  sigma,
			})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ticker < list[j].ticker })
	return list
}

func generateValidRow(c synthContract, tradeDay int32, rng *splitMix64) model.GreeksRow {
	rate := 0.0435
	div := 0.0085
	spot := math.Round((c.baseSpot*(0.96+0.08*rng.float64()))*100) / 100
	sigma := math.Min(1.20, math.Max(0.15, c.baseSigma*(0.92+0.16*rng.float64())))
	dte := int16(c.expiry - tradeDay)

	in := greeks.Input{
		S: spot, K: c.strike, T: float64(dte) / 365.0,
		R: rate, Q: div, Sigma: sigma, Call: c.call, Style: greeks.American,
	}
	theo := greeks.Price(in, greeks.Steps)
	if theo < 0.12 {
		// Shift spot slightly toward strike so option carries clear time value.
		spot = c.strike * (0.98 + 0.04*rng.float64())
		spot = math.Round(spot*100) / 100
		in.S = spot
		theo = greeks.Price(in, greeks.Steps)
	}
	halfSpread := math.Max(0.01, math.Round(theo*0.015*100)/100)
	bid := math.Max(0.02, math.Round((theo-halfSpread)*100)/100)
	ask := math.Round((theo+halfSpread)*100) / 100
	if ask <= bid {
		ask = math.Round((bid+0.02)*100) / 100
	}

	res := greeks.Compute(greeks.Quote{
		Spot: &spot, Strike: &c.strike,
		EodBid: &bid, EodAsk: &ask,
		Rate: &rate, Dividend: &div,
		DTE: dte, Call: c.call,
	}, greeks.Steps, greeks.VegaBump)
	if res.Status != greeks.StatusInterior {
		// Fall back to exact tree mid so Brent solves cleanly inside bounds.
		bid = math.Max(0.01, theo*0.99)
		ask = theo * 1.01
		res = greeks.Compute(greeks.Quote{
			Spot: &spot, Strike: &c.strike,
			EodBid: &bid, EodAsk: &ask,
			Rate: &rate, Dividend: &div,
			DTE: dte, Call: c.call,
		}, greeks.Steps, greeks.VegaBump)
	}

	mid := (bid + ask) / 2
	vol := int64(10 + rng.next()%500)
	tx := int64(1 + rng.next()%40)
	return model.GreeksRow{
		Ticker:                  c.ticker,
		Underlying:              strp(c.underlying),
		OptionType:              strp(c.optType),
		Date:                    tradeDay,
		Volume:                  i64p(vol),
		Open:                    f64p(mid),
		High:                    f64p(ask),
		Low:                     f64p(bid),
		Close:                   f64p(mid),
		Transactions:            i64p(tx),
		SodBid:                  f64p(bid),
		SodAsk:                  f64p(ask),
		Sod15Bid:                f64p(bid),
		Sod15Ask:                f64p(ask),
		EodBid:                  f64p(bid),
		EodAsk:                  f64p(ask),
		UnderlyingClose:         f64p(spot),
		UnderlyingAdjustedClose: f64p(spot),
		Strike:                  f64p(c.strike),
		ExpiryDate:              i32p(c.expiry),
		IV:                      f32p(res.IV),
		Delta:                   f32p(res.Delta),
		Gamma:                   f32p(res.Gamma),
		Theta:                   f32p(res.Theta),
		Vega:                    f32p(res.Vega),
		RiskFreeRate:            f32p(rate),
		DividendYield:           f32p(div),
	}
}

func main() {
	outDir := flag.String("out-dir", "testdata", "directory for synthetic parquet fixtures")
	flag.Parse()

	rng := &splitMix64{state: 0x20260912c0ffee01}
	contracts := buildContracts(rng) // 100 sorted synthetic contracts
	startDay := epochDay(2025, time.February, 3)

	// Trading calendar: 20 weekdays starting 2025-02-03.
	var days []int32
	cur := startDay
	for len(days) < 20 {
		wd := time.Unix(int64(cur)*86400, 0).UTC().Weekday()
		if wd != time.Saturday && wd != time.Sunday {
			days = append(days, cur)
		}
		cur++
	}

	var parityRows []model.GreeksRow
	var pipelineRows []model.GreeksRow

	// Target recompute share in pipeline fixture: 662 / 2000 = 33.10%.
	// Day 0 of every contract stays observed so forward-fill has valid prior state.
	// Across the remaining 1,900 slots (100 contracts * 19 days), deterministically
	// pick 662 slots for recompute (zero bid sentinel, missing ask, or null IV).
	const targetRecompute = 662
	recomputeSlots := make([]bool, len(contracts)*len(days))
	var candidateIdx []int
	for cIdx := range contracts {
		for dIdx := 1; dIdx < len(days); dIdx++ {
			candidateIdx = append(candidateIdx, cIdx*len(days)+dIdx)
		}
	}
	// Deterministic Fisher-Yates shuffle on candidateIdx.
	for i := len(candidateIdx) - 1; i > 0; i-- {
		j := int(rng.next() % uint64(i+1))
		candidateIdx[i], candidateIdx[j] = candidateIdx[j], candidateIdx[i]
	}
	for k := 0; k < targetRecompute; k++ {
		recomputeSlots[candidateIdx[k]] = true
	}

	for cIdx, c := range contracts {
		for dIdx, d := range days {
			valid := generateValidRow(c, d, rng)
			parityRows = append(parityRows, valid)

			pipe := valid
			idx := cIdx*len(days) + dIdx
			if recomputeSlots[idx] {
				switch idx % 3 {
				case 0:
					// 0.0 EOD bid sentinel (repaired by forward-fill from sod15_bid).
					pipe.EodBid = f64p(0.0)
				case 1:
					// Missing EOD ask (repaired by forward-fill from sod15_ask).
					pipe.EodAsk = nil
				default:
					// Observed positive EOD quotes but null stored IV/greeks.
					pipe.IV, pipe.Delta, pipe.Gamma, pipe.Theta, pipe.Vega = nil, nil, nil, nil, nil
				}
			}
			pipelineRows = append(pipelineRows, pipe)
		}
	}

	parityPath := filepath.Join(*outDir, "vendor_sample.parquet")
	pipelinePath := filepath.Join(*outDir, "vendor_sample_pipeline.parquet")
	if err := writeParquet(parityPath, parityRows); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
	if err := writeParquet(pipelinePath, pipelineRows); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
	fmt.Printf("generated %d synthetic parity rows -> %s\n", len(parityRows), parityPath)
	fmt.Printf("generated %d synthetic pipeline rows -> %s\n", len(pipelineRows), pipelinePath)
}
