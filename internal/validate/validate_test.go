package validate

import (
	"math"
	"strings"
	"testing"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/fill"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

func f(v float64) *float64   { return &v }
func f32(v float32) *float32 { return &v }
func i32(v int32) *int32     { return &v }
func s(v string) *string     { return &v }

func good() model.V2Row {
	return model.V2Row{
		Ticker: "O:A250117C00055000", Date: 20090, ExpiryDate: i32(20180),
		OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
		EodBid: f(9.0), EodAsk: f(9.2), SodBid: f(9.0), SodAsk: f(9.1),
		Sod15Bid: f(9.0), Sod15Ask: f(9.1),
		RiskFreeRate: f32(0.04), DividendYield: f32(0.01),
		IV: f32(0.2), Delta: f32(0.5), Gamma: f32(0.02), Theta: f32(-0.01),
		Vega: f32(0.2), GreeksStatus: 0, DTE: 90,
	}
}

func TestInvariantsAcceptCleanRows(t *testing.T) {
	if err := Invariants([]model.V2Row{good()}); err != nil {
		t.Fatalf("clean row rejected: %v", err)
	}
}

func TestInvariantsRejectSurvivingZero(t *testing.T) {
	r := good()
	r.EodBid = f(0)
	err := Invariants([]model.V2Row{r})
	if err == nil || !strings.Contains(err.Error(), "zero") {
		t.Errorf("got %v, want an error naming the surviving zero", err)
	}
}

func TestInvariantsRejectCodeValueDisagreement(t *testing.T) {
	r := good()
	r.EodBidFill = fill.CodeNone // says nothing available, but a value is present
	if err := Invariants([]model.V2Row{r}); err == nil {
		t.Error("accepted fill code 4 alongside a non-null value")
	}
	r2 := good()
	r2.SodBid = nil
	r2.SodBidFill = fill.CodeObserved // says observed, but the value is null
	if err := Invariants([]model.V2Row{r2}); err == nil {
		t.Error("accepted a null value with fill code 0")
	}
}

func TestInvariantsRejectStatusGreekDisagreement(t *testing.T) {
	r := good()
	r.GreeksStatus = uint8(greeks.StatusNoQuote) // says null, but greeks present
	if err := Invariants([]model.V2Row{r}); err == nil {
		t.Error("accepted a failing status with non-null greeks")
	}
	r2 := good()
	r2.Gamma = nil // status 0 requires all five
	if err := Invariants([]model.V2Row{r2}); err == nil {
		t.Error("accepted status 0 with a null gamma")
	}
}

func TestInvariantsRejectDuplicateKey(t *testing.T) {
	r := good()
	if err := Invariants([]model.V2Row{r, r}); err == nil {
		t.Error("accepted a duplicated ticker and date")
	}
}

// Authorised addition: a NaN or Inf value slips past every "<= 0" guard
// because such a value compares false against everything. It must abort.
func TestInvariantsRejectNaN(t *testing.T) {
	r := good()
	r.Gamma = f32(float32(nan()))
	err := Invariants([]model.V2Row{r})
	if err == nil || !strings.Contains(err.Error(), "gamma") {
		t.Errorf("got %v, want an error naming the NaN gamma", err)
	}
}

func nan() float64 {
	var zero float64
	return zero / zero
}

// The reprice check is the only proof that Brent converged to the right root.
func TestRepriceAcceptsConsistentRows(t *testing.T) {
	in := greeks.Input{S: 100, K: 100, T: 90.0 / 365, R: 0.04, Q: 0.01,
		Sigma: 0.2, Call: true, Style: greeks.American}
	mid := greeks.Price(in, greeks.Steps)
	r := good()
	r.EodBid, r.EodAsk = f(mid-0.01), f(mid+0.01)
	// The stored volatility is a float32, so 0.2 comes back as 0.20000000298
	// and reprices a little away from the mid. That drift is the floor on any
	// achievable tolerance here; the production default is 1e-5 over rows
	// whose volatility was solved rather than hand-written.
	checked, worst, err := Reprice([]model.V2Row{r}, greeks.Steps, 1, 1e-3)
	if err != nil {
		t.Fatalf("consistent row rejected: %v (worst %g)", err, worst)
	}
	if checked != 1 {
		t.Errorf("checked %d want 1", checked)
	}
}

func TestRepriceRejectsWrongIV(t *testing.T) {
	r := good()
	r.IV = f32(3.5) // nowhere near the volatility implied by a 9.1 mid
	if _, _, err := Reprice([]model.V2Row{r}, greeks.Steps, 1, 1e-3); err == nil {
		t.Error("accepted a row whose iv does not reprice to its mid")
	}
}

func TestDiagnosticsCountSignsWithoutFailing(t *testing.T) {
	rows := []model.V2Row{good(), good(), good()}
	rows[0].Gamma = f32(-0.001)
	rows[1].Delta = f32(-0.2) // a call with negative delta
	rows[2].Theta = f32(0.5)  // legitimate for deep-ITM American puts
	c := Diagnostics(rows)
	if c.GammaNegative != 1 {
		t.Errorf("gamma negative %d want 1", c.GammaNegative)
	}
	if c.CallDeltaNegative != 1 {
		t.Errorf("call delta negative %d want 1", c.CallDeltaNegative)
	}
	if c.ThetaPositive != 1 {
		t.Errorf("theta positive %d want 1", c.ThetaPositive)
	}
}

// A null expiry is not a benign absence: internal/rebuild leaves dte at zero
// when it cannot derive one, which is indistinguishable from a contract that
// really does expire today, and the greeks then report StatusExpiresToday
// about a contract whose expiry is simply unknown. The run must stop.
func TestInvariantsRejectNullExpiry(t *testing.T) {
	r := good()
	r.ExpiryDate = nil
	err := Invariants([]model.V2Row{r})
	if err == nil || !strings.Contains(err.Error(), "expiry_date") {
		t.Errorf("got %v, want an error naming the null expiry_date", err)
	}
}

// StatusNoReferenceData was appended after the statuses that were already a
// data contract, so the unknown-status guard has to admit it. It carries no
// greeks, like every status above StatusCopied.
func TestInvariantsAcceptNoReferenceDataStatus(t *testing.T) {
	r := good()
	r.GreeksStatus = uint8(greeks.StatusNoReferenceData)
	r.IV, r.Delta, r.Gamma, r.Theta, r.Vega = nil, nil, nil, nil, nil
	if err := Invariants([]model.V2Row{r}); err != nil {
		t.Errorf("status %d rejected: %v", greeks.StatusNoReferenceData, err)
	}
	r.GreeksStatus = uint8(greeks.StatusNoReferenceData) + 1
	if err := Invariants([]model.V2Row{r}); err == nil {
		t.Error("accepted a status above every defined one")
	}
}

// The reprice tolerance is relative to the mid, not absolute. The volatility
// it feeds back into the tree is the float32 stored in the row, so its
// rounding alone (about 1.5e-8) moves the price by roughly vega times that;
// on a high-priced underlying that residual is far above the production
// default of 1e-5 read as an absolute number, and a production run sampling
// one row in 200 across hundreds of millions would abort on a correct row.
func TestRepriceToleranceScalesWithPrice(t *testing.T) {
	// A high-priced contract: an at-the-money index option near 6,000
	// dollars, which is an ordinary row in this dataset.
	const spot, strike, dte, sigma = 6000.0, 6000.0, 90, 0.3
	in := greeks.Input{S: spot, K: strike, T: dte / 365.0, R: 0.04, Q: 0.01,
		Sigma: sigma, Call: true, Style: greeks.American}
	mid := greeks.Price(in, greeks.Steps)
	r := good()
	r.Strike, r.UnderlyingClose = f(strike), f(spot)
	r.DTE = dte
	r.EodBid, r.EodAsk = f(mid-0.01), f(mid+0.01)
	// The stored volatility is the float32 of the solved one, exactly as the
	// writer would leave it.
	r.IV = f32(float32(sigma))

	_, worst, err := Reprice([]model.V2Row{r}, greeks.Steps, 1, 1e-5)
	if err != nil {
		t.Fatalf("a correctly solved high-priced row was rejected: %v", err)
	}
	// The point of the fix: this residual is bigger than the flag's default
	// read as an absolute number, so the old comparison would have aborted
	// the run here.
	if worst <= 1e-5 {
		t.Fatalf("residual %g is not above 1e-5, so this row no longer "+
			"demonstrates the float32 artefact the relative tolerance exists for", worst)
	}
	if worst >= 1e-5*math.Max(1, mid) {
		t.Fatalf("residual %g exceeds even the relative allowance %g",
			worst, 1e-5*math.Max(1, mid))
	}
}
