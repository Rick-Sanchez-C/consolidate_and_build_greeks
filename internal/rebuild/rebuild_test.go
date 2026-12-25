package rebuild

import (
	"testing"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/fill"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

func f(v float64) *float64   { return &v }
func f32(v float32) *float32 { return &v }
func i32(v int32) *int32     { return &v }
func s(v string) *string     { return &v }

// mustContract runs Contract and fails the test on the sort-order error it
// now returns, so the fixtures below read as they did before.
func mustContract(t *testing.T, in []model.GreeksRow, c fill.Carry) []model.V2Row {
	t.Helper()
	out, err := Contract(in, c, greeks.Steps, greeks.VegaBump)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A row whose EOD mid is untouched by the fill keeps its vendor greeks and is
// marked copied, which is the decision of spec section 3.2.
func TestUntouchedRowIsCopiedNotRecomputed(t *testing.T) {
	in := []model.GreeksRow{{
		Ticker: "O:A250117C00055000", Date: 20090, ExpiryDate: i32(20105),
		OptionType: s("C"), Underlying: s("A"), Strike: f(55),
		UnderlyingClose: f(133.43), EodBid: f(76.4), EodAsk: f(80.6),
		SodBid: f(70.6), SodAsk: f(75.0), Sod15Bid: f(71.0), Sod15Ask: f(75.5),
		RiskFreeRate: f32(0.044), DividendYield: f32(0.00893),
		IV: f32(1.5695), Delta: f32(0.9982), Gamma: f32(0.000113),
		Theta: f32(-0.0101), Vega: f32(0.00169),
	}}
	out := mustContract(t, in, fill.Carry{})
	if len(out) != 1 {
		t.Fatalf("rows %d want 1", len(out))
	}
	r := out[0]
	if r.GreeksStatus != uint8(greeks.StatusCopied) {
		t.Errorf("status %d want %d", r.GreeksStatus, greeks.StatusCopied)
	}
	if r.IV == nil || *r.IV != 1.5695 {
		t.Errorf("iv %v want the vendor value unchanged", r.IV)
	}
	if r.EodBidFill != fill.CodeObserved {
		t.Errorf("eod_bid_fill %d want %d", r.EodBidFill, fill.CodeObserved)
	}
	if r.DTE != 15 {
		t.Errorf("dte %d want 15", r.DTE)
	}
	if r.MoneyClass == nil || *r.MoneyClass != "ITM" {
		t.Errorf("money_class %v want ITM", r.MoneyClass)
	}
}

// A zero bid is the defect this project fixes: the fill replaces it and the
// greeks must be recomputed from the corrected mid.
func TestZeroBidTriggersRecompute(t *testing.T) {
	in := []model.GreeksRow{
		{Ticker: "O:A250117C00055000", Date: 20090, ExpiryDate: i32(20180),
			OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
			EodBid: f(9.0), EodAsk: f(9.2), RiskFreeRate: f32(0.04),
			DividendYield: f32(0.01), IV: f32(0.2), Delta: f32(0.5),
			Gamma: f32(0.02), Theta: f32(-0.01), Vega: f32(0.2)},
		{Ticker: "O:A250117C00055000", Date: 20091, ExpiryDate: i32(20180),
			OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
			EodBid: f(0), EodAsk: f(9.4), RiskFreeRate: f32(0.04),
			DividendYield: f32(0.01), IV: f32(0.1), Delta: f32(0.3),
			Gamma: f32(0.01), Theta: f32(-0.02), Vega: f32(0.1)},
	}
	out := mustContract(t, in, fill.Carry{})
	second := out[1]
	if second.EodBid == nil || *second.EodBid != 9.0 {
		t.Fatalf("eod_bid %v want 9.0 carried from the previous day", second.EodBid)
	}
	if second.EodBidFill != fill.CodeEarlierDay|fill.CodeZeroFlag {
		t.Errorf("eod_bid_fill %d want %d", second.EodBidFill,
			fill.CodeEarlierDay|fill.CodeZeroFlag)
	}
	if second.GreeksStatus == uint8(greeks.StatusCopied) {
		t.Error("status is copied, but the mid changed and it must be recomputed")
	}
	if second.IV == nil || *second.IV == 0.1 {
		t.Errorf("iv %v is still the vendor value", second.IV)
	}
}

// A row the vendor left without greeks is always re-attempted so its status
// comes from a real solve.
func TestNullIVIsAlwaysReattempted(t *testing.T) {
	in := []model.GreeksRow{{
		Ticker: "O:A250117C00055000", Date: 20090, ExpiryDate: i32(20180),
		OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
		EodBid: f(9.0), EodAsk: f(9.2), RiskFreeRate: f32(0.04),
		DividendYield: f32(0.01),
	}}
	out := mustContract(t, in, fill.Carry{})
	if out[0].GreeksStatus != uint8(greeks.StatusInterior) {
		t.Errorf("status %d want %d: the inputs are sound", out[0].GreeksStatus,
			greeks.StatusInterior)
	}
	if out[0].IV == nil {
		t.Error("iv still null after a successful solve")
	}
}

func TestExpiryDayGetsNullGreeksAndStatusFive(t *testing.T) {
	in := []model.GreeksRow{{
		Ticker: "O:A250117C00055000", Date: 20090, ExpiryDate: i32(20090),
		OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
		EodBid: f(9.0), EodAsk: f(9.2), RiskFreeRate: f32(0.04),
		DividendYield: f32(0.01),
	}}
	out := mustContract(t, in, fill.Carry{})
	if out[0].GreeksStatus != uint8(greeks.StatusExpiresToday) {
		t.Errorf("status %d want %d", out[0].GreeksStatus, greeks.StatusExpiresToday)
	}
	for name, v := range map[string]*float32{"iv": out[0].IV, "delta": out[0].Delta,
		"gamma": out[0].Gamma, "theta": out[0].Theta, "vega": out[0].Vega} {
		if v != nil {
			t.Errorf("%s is %v, want null at expiry", name, *v)
		}
	}
	if out[0].DTE != 0 {
		t.Errorf("dte %d want 0", out[0].DTE)
	}
}

func TestGroupSplitsByTickerPreservingOrder(t *testing.T) {
	rows := []model.GreeksRow{
		{Ticker: "A", Date: 1}, {Ticker: "A", Date: 2},
		{Ticker: "B", Date: 1},
		{Ticker: "C", Date: 1}, {Ticker: "C", Date: 2}, {Ticker: "C", Date: 3},
	}
	got := Group(rows)
	if len(got) != 3 {
		t.Fatalf("groups %d want 3", len(got))
	}
	if len(got[0]) != 2 || len(got[1]) != 1 || len(got[2]) != 3 {
		t.Errorf("group sizes %d %d %d want 2 1 3", len(got[0]), len(got[1]), len(got[2]))
	}
}

// The output of the parallel path must equal the output of the serial path.
func TestRowGroupMatchesSerialResult(t *testing.T) {
	var rows []model.GreeksRow
	for c := 0; c < 20; c++ {
		tk := string(rune('A'+c)) + ":X"
		for d := 0; d < 5; d++ {
			rows = append(rows, model.GreeksRow{
				Ticker: tk, Date: int32(20090 + d), ExpiryDate: i32(20180),
				OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
				EodBid: f(9.0), EodAsk: f(9.2), RiskFreeRate: f32(0.04),
				DividendYield: f32(0.01),
			})
		}
	}
	one, s1, err := RowGroup(rows, nil, greeks.Steps, greeks.VegaBump, 1)
	if err != nil {
		t.Fatal(err)
	}
	many, s2, err := RowGroup(rows, nil, greeks.Steps, greeks.VegaBump, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != len(many) {
		t.Fatalf("serial %d rows, parallel %d", len(one), len(many))
	}
	for i := range one {
		if one[i].Ticker != many[i].Ticker || one[i].Date != many[i].Date {
			t.Fatalf("row %d order differs: %s/%d vs %s/%d", i,
				one[i].Ticker, one[i].Date, many[i].Ticker, many[i].Date)
		}
		if (one[i].IV == nil) != (many[i].IV == nil) {
			t.Fatalf("row %d iv nullness differs", i)
		}
	}
	if s1 != s2 {
		t.Errorf("stats differ: %+v vs %+v", s1, s2)
	}
}

// The whole design walks a contract's days forward: the fill cascade of spec
// section 2.3 carries a value from one day to the next, and the batching in
// Year cuts at ticker boundaries on the same assumption. Unsorted dates would
// carry values backward and the output would look perfectly valid, so the
// order is checked rather than assumed.
func TestContractRejectsUnsortedDates(t *testing.T) {
	row := func(d int32) model.GreeksRow {
		return model.GreeksRow{Ticker: "O:A250117C00100000", Date: d,
			ExpiryDate: i32(20180), OptionType: s("C"), Strike: f(100),
			UnderlyingClose: f(100), EodBid: f(9.0), EodAsk: f(9.2),
			RiskFreeRate: f32(0.04), DividendYield: f32(0.01)}
	}
	for _, tc := range []struct {
		name string
		days []int32
	}{
		{"descending", []int32{20091, 20090}},
		{"repeated", []int32{20090, 20090}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := []model.GreeksRow{row(tc.days[0]), row(tc.days[1])}
			if _, err := Contract(in, fill.Carry{}, greeks.Steps, greeks.VegaBump); err == nil {
				t.Error("accepted rows that are not strictly ascending by date")
			}
		})
	}
}

// RowGroup runs contracts on a worker pool; a sort-order failure inside one
// of them must reach the caller rather than be swallowed by the goroutine.
func TestRowGroupPropagatesContractError(t *testing.T) {
	rows := []model.GreeksRow{
		{Ticker: "A", Date: 20091, ExpiryDate: i32(20180), OptionType: s("C"),
			Strike: f(100), UnderlyingClose: f(100), EodBid: f(9.0), EodAsk: f(9.2),
			RiskFreeRate: f32(0.04), DividendYield: f32(0.01)},
		{Ticker: "A", Date: 20090, ExpiryDate: i32(20180), OptionType: s("C"),
			Strike: f(100), UnderlyingClose: f(100), EodBid: f(9.0), EodAsk: f(9.2),
			RiskFreeRate: f32(0.04), DividendYield: f32(0.01)},
	}
	if _, _, err := RowGroup(rows, nil, greeks.Steps, greeks.VegaBump, 4); err == nil {
		t.Error("RowGroup hid a contract-level sort-order failure")
	}
}
