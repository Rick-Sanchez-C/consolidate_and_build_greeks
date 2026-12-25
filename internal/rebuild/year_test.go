package rebuild

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/writer"
)

func writeGreeks(t *testing.T, path string, rows []model.GreeksRow) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	fh, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := parquet.NewGenericWriter[model.GreeksRow](fh)
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	fh.Close()
}

// End to end for one year: read, fill, recompute, derive, partition, validate.
func TestYearEndToEnd(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	// 2025-01-02 and 2025-02-03, one contract, second day with a zero bid.
	d1, d2 := int32(20090), int32(20122)
	exp := int32(20180)
	rows := []model.GreeksRow{
		{Ticker: "O:A250117C00100000", Date: d1, ExpiryDate: &exp,
			OptionType: s("C"), Underlying: s("A"), Strike: f(100),
			UnderlyingClose: f(100), EodBid: f(9.0), EodAsk: f(9.2),
			SodBid: f(8.9), SodAsk: f(9.1), Sod15Bid: f(8.95), Sod15Ask: f(9.15),
			RiskFreeRate: f32(0.04), DividendYield: f32(0.01),
			IV: f32(0.2), Delta: f32(0.5), Gamma: f32(0.02),
			Theta: f32(-0.01), Vega: f32(0.2)},
		{Ticker: "O:A250117C00100000", Date: d2, ExpiryDate: &exp,
			OptionType: s("C"), Underlying: s("A"), Strike: f(100),
			UnderlyingClose: f(101), EodBid: f(0), EodAsk: f(9.4),
			SodBid: f(0), SodAsk: f(0), Sod15Bid: nil, Sod15Ask: nil,
			RiskFreeRate: f32(0.04), DividendYield: f32(0.01)},
	}
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), rows)

	rep, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 2, TargetBytes: 1 << 30, RowGroupRows: 1000,
		RepriceEvery: 1, RepriceTol: 1e-6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.InputRows != 2 || rep.Manifest.Rows != 2 {
		t.Errorf("rows in %d out %d, want 2 and 2", rep.InputRows, rep.Manifest.Rows)
	}
	if rep.Stats.Copied != 1 || rep.Stats.Recomputed != 1 {
		t.Errorf("copied %d recomputed %d, want 1 and 1", rep.Stats.Copied, rep.Stats.Recomputed)
	}
	for _, p := range []string{"year=2025/month=01", "year=2025/month=02"} {
		if m, _ := filepath.Glob(filepath.Join(out, p, "part-*.parquet")); len(m) != 1 {
			t.Errorf("%s: %d parts want 1", p, len(m))
		}
	}
}

// The row count is an aborting invariant, so a mismatch must surface as an
// error rather than a silent short write.
func TestYearFailsWhenRowCountsDisagree(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	exp := int32(20180)
	// A row dated 2024 inside the 2025 file: the writer must reject it and the
	// year must fail loudly.
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), []model.GreeksRow{
		{Ticker: "O:A250117C00100000", Date: 19800, ExpiryDate: &exp,
			OptionType: s("C"), Strike: f(100), UnderlyingClose: f(100),
			EodBid: f(9.0), EodAsk: f(9.2), RiskFreeRate: f32(0.04),
			DividendYield: f32(0.01)},
	})
	if _, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
	}); err == nil {
		t.Error("accepted a row from another year")
	}
}

// isoDay is a t.Fatal-on-error wrapper around dates.ParseISO for building
// fixture rows.
func isoDay(t *testing.T, s string) int32 {
	t.Helper()
	d, err := dates.ParseISO(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// dayRow builds a minimal, valid GreeksRow for one ticker and date, using the
// same shape as the other fixtures in this file (copy-path fields fully
// populated, so RowGroup and Invariants have nothing to complain about).
func dayRow(t *testing.T, tk, dateISO string, exp int32) model.GreeksRow {
	t.Helper()
	d := isoDay(t, dateISO)
	return model.GreeksRow{Ticker: tk, Date: d, ExpiryDate: &exp,
		OptionType: s("C"), Underlying: s("A"), Strike: f(100),
		UnderlyingClose: f(100), EodBid: f(9.0), EodAsk: f(9.2),
		SodBid: f(8.9), SodAsk: f(9.1), Sod15Bid: f(8.95), Sod15Ask: f(9.15),
		RiskFreeRate: f32(0.04), DividendYield: f32(0.01),
		IV: f32(0.2), Delta: f32(0.5), Gamma: f32(0.02),
		Theta: f32(-0.01), Vega: f32(0.2)}
}

// The batching in Year assumes the input is physically sorted by ticker and
// then by date within each ticker (measured on the real vendor file and
// recorded in the design spec), so these tests build exactly that shape:
// tickers in order, each one's own dates ascending.

// When the accumulated batch does contain a ticker change, Year must cut
// there rather than at some other point: the fill needs a contract's whole,
// contiguous run of days, so a batch of two contracts must flush as two
// pieces, each exactly one contract, not a mixed or uneven split.
func TestYearBatchCutsAtContractBoundary(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	exp := isoDay(t, "2025-06-20")
	rows := []model.GreeksRow{
		dayRow(t, "O:A250620C00100000", "2025-01-05", exp),
		dayRow(t, "O:A250620C00100000", "2025-01-06", exp),
		dayRow(t, "O:A250620C00100000", "2025-01-07", exp),
		dayRow(t, "O:B250620C00100000", "2025-01-08", exp),
		dayRow(t, "O:B250620C00100000", "2025-01-09", exp),
		dayRow(t, "O:B250620C00100000", "2025-01-10", exp),
	}
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), rows)

	var flushSizes []int
	rep, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget: 3, // less than the total, at least one contract's worth
		OnRows:      func(n int64) { flushSizes = append(flushSizes, int(n)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Manifest.Rows != 6 {
		t.Fatalf("rows %d want 6", rep.Manifest.Rows)
	}
	// Ticker A (3 rows) must flush on its own, at the boundary where ticker B
	// starts, then ticker B's 3 rows flush as the final piece. A wrong cut
	// (e.g. splitting mid-contract, or flushing all 6 together) would show up
	// here as anything other than exactly [3, 3].
	want := []int{3, 3}
	if !reflect.DeepEqual(flushSizes, want) {
		t.Errorf("flush sizes %v, want %v (one flush per contract)", flushSizes, want)
	}
}

// When the whole accumulated batch is a single contract, there is no ticker
// boundary to cut at. The code must recognise that (cut == 0) and keep
// accumulating rather than flush a partial contract, which would restart the
// quote fill mid-run and silently produce wrong fills.
func TestYearBatchKeepsAccumulatingWithNoBoundary(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	exp := isoDay(t, "2025-06-20")
	tk := "O:A250620C00100000"
	rows := []model.GreeksRow{
		dayRow(t, tk, "2025-01-05", exp),
		dayRow(t, tk, "2025-01-06", exp),
		dayRow(t, tk, "2025-01-07", exp),
		dayRow(t, tk, "2025-01-08", exp),
		dayRow(t, tk, "2025-01-09", exp),
	}
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), rows)

	var flushSizes []int
	rep, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		// Smaller than the contract's own row count, so the batch-size check
		// alone would want to cut, but every row shares one ticker.
		BatchTarget: 3,
		OnRows:      func(n int64) { flushSizes = append(flushSizes, int(n)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Manifest.Rows != 5 {
		t.Fatalf("rows %d want 5", rep.Manifest.Rows)
	}
	// The whole contract must arrive at the writer as one piece: no early,
	// partial flush of the single contract's rows.
	want := []int{5}
	if !reflect.DeepEqual(flushSizes, want) {
		t.Errorf("flush sizes %v, want %v (the whole contract, never split)", flushSizes, want)
	}
}

// The batch cut assumes the input is physically sorted by ticker: each
// batch's first ticker must be strictly greater than the previous batch's
// last. If that ever stopped holding, one contract's days would arrive split
// across two batches and the second half would be filled from an empty
// state, producing output that passes every other invariant and is wrong.
// Nothing enforced it before; this is the check.
func TestYearRejectsUnsortedTickers(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	exp := isoDay(t, "2025-06-20")
	// Ticker B's rows come first, then ticker A's: descending, not ascending.
	rows := []model.GreeksRow{
		dayRow(t, "O:B250620C00100000", "2025-01-05", exp),
		dayRow(t, "O:B250620C00100000", "2025-01-06", exp),
		dayRow(t, "O:B250620C00100000", "2025-01-07", exp),
		dayRow(t, "O:A250620C00100000", "2025-01-08", exp),
		dayRow(t, "O:A250620C00100000", "2025-01-09", exp),
		dayRow(t, "O:A250620C00100000", "2025-01-10", exp),
	}
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), rows)

	_, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget: 3,
	})
	if err == nil {
		t.Fatal("accepted an input whose tickers are not ascending across batches")
	}
	if !strings.Contains(err.Error(), "sorted by ticker") {
		t.Errorf("got %v, want an error naming the ticker sort order", err)
	}
}

// checkpointCollector records every Checkpoint Year hands back through
// OnCheckpoint, in the order they arrive.
type checkpointCollector struct {
	cps []Checkpoint
}

func (c *checkpointCollector) onCheckpoint(cp Checkpoint) error {
	c.cps = append(c.cps, cp)
	return nil
}

// threeContractCheckpointFixture builds three single-month-spanning
// contracts, sorted by ticker, so a small BatchTarget cuts the input into
// exactly two flushes: A and B's 6 rows together (they share January), then
// C's 3 rows (February) at the final flush after the scan loop ends.
func threeContractCheckpointFixture(t *testing.T) []model.GreeksRow {
	t.Helper()
	expJan, expFeb := isoDay(t, "2025-01-20"), isoDay(t, "2025-02-20")
	return []model.GreeksRow{
		dayRow(t, "O:A250120C00100000", "2025-01-05", expJan),
		dayRow(t, "O:A250120C00100000", "2025-01-06", expJan),
		dayRow(t, "O:A250120C00100000", "2025-01-07", expJan),
		dayRow(t, "O:B250120C00100000", "2025-01-10", expJan),
		dayRow(t, "O:B250120C00100000", "2025-01-11", expJan),
		dayRow(t, "O:B250120C00100000", "2025-01-12", expJan),
		dayRow(t, "O:C250220C00100000", "2025-02-01", expFeb),
		dayRow(t, "O:C250220C00100000", "2025-02-02", expFeb),
		dayRow(t, "O:C250220C00100000", "2025-02-03", expFeb),
	}
}

// The number that separates a real fix from a fake one: Stats.Rows counts
// rows that actually went through RowGroup (the fill and the pricing tree).
// A resumed run must show that number equal to only the rows it did not
// skip. If an implementation skipped at the writer instead of at the input,
// Stats.Rows would come out as the full 9 while the manifest still looked
// perfect and every other assertion passed — this is the assertion that
// would catch that.
//
// Tabled over several skip targets against the same fixture -- zero, a
// mid-run boundary, and the full row count -- rather than a single value,
// so one lucky boundary cannot stand in for the general case.
func TestYearCheckpointSkipsCompute(t *testing.T) {
	rows := threeContractCheckpointFixture(t)

	in1, out1 := t.TempDir(), t.TempDir()
	writeGreeks(t, filepath.Join(in1, "2025_final.parquet"), rows)

	var cc checkpointCollector
	rep1, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in1), InKey: "2025_final.parquet",
		OutRoot: out1, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget: 3, CheckpointRows: 1,
		OnCheckpoint: cc.onCheckpoint,
	})
	if err != nil {
		t.Fatalf("full run: %v", err)
	}
	if rep1.Manifest.Rows != 9 || rep1.Stats.Rows != 9 {
		t.Fatalf("full run manifest rows %d, stats rows %d, want 9 and 9", rep1.Manifest.Rows, rep1.Stats.Rows)
	}
	if len(cc.cps) != 2 {
		t.Fatalf("expected exactly 2 checkpoints during the full run, got %d", len(cc.cps))
	}
	// The first checkpoint lands right after A and B's 6 rows flush together
	// (they share January); the second, after C's remaining 3 (February).
	mid, full := cc.cps[0], cc.cps[1]
	if mid.InputRowsDone != 6 || mid.Rows != 6 {
		t.Fatalf("mid checkpoint = %+v, want InputRowsDone=6 Rows=6", mid)
	}
	if full.InputRowsDone != 9 || full.Rows != 9 {
		t.Fatalf("full checkpoint = %+v, want InputRowsDone=9 Rows=9", full)
	}

	byKey1 := map[string]int64{}
	for _, p := range rep1.Manifest.Parts {
		byKey1[p.Key] = p.Rows
	}

	cases := []struct {
		name      string
		cp        Checkpoint
		wantStats int64
	}{
		{"zero: nothing skipped", Checkpoint{Year: 2025}, 9},
		{"mid: A and B skipped", mid, 3},
		{"full: everything skipped", full, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Resume against a fresh output root, re-supplying the same full
			// 9-row input (as a real resume would: the same file, reread
			// from the start).
			in2, out2 := t.TempDir(), t.TempDir()
			writeGreeks(t, filepath.Join(in2, "2025_final.parquet"), rows)
			cp := c.cp
			rep2, err := Year(context.Background(), YearOptions{
				Year: 2025, In: source.NewLocalDir(in2), InKey: "2025_final.parquet",
				OutRoot: out2, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
				Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
				BatchTarget: 3,
				Checkpoint:  &cp,
			})
			if err != nil {
				t.Fatalf("resumed run: %v", err)
			}

			if rep2.InputRows != 9 {
				t.Errorf("resumed run InputRows = %d, want 9 (the scan still reads the whole file)", rep2.InputRows)
			}
			if rep2.Stats.Rows != c.wantStats {
				t.Errorf("resumed run Stats.Rows = %d, want %d", rep2.Stats.Rows, c.wantStats)
			}

			// Two sequential runs over the same input must produce the same
			// manifest as one uninterrupted run: same total, same parts.
			if rep2.Manifest.Rows != rep1.Manifest.Rows {
				t.Errorf("resumed manifest rows %d, want %d (same as the uninterrupted run)", rep2.Manifest.Rows, rep1.Manifest.Rows)
			}
			byKey2 := map[string]int64{}
			for _, p := range rep2.Manifest.Parts {
				byKey2[p.Key] = p.Rows
			}
			if !reflect.DeepEqual(byKey1, byKey2) {
				t.Errorf("resumed parts %+v, want %+v (same as the uninterrupted run)", byKey2, byKey1)
			}
		})
	}
}

// A cancelled context must not be treated as a failure: Year takes one final
// checkpoint covering the work actually done, hands it to OnCheckpoint, and
// returns ErrInterrupted so the caller can tell this apart from a real
// error.
func TestYearCancelledContextReturnsErrInterrupted(t *testing.T) {
	rows := threeContractCheckpointFixture(t)
	in, out := t.TempDir(), t.TempDir()
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), rows)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancelled before Year ever checks it

	var cc checkpointCollector
	_, err := Year(ctx, YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget:  3,
		OnCheckpoint: cc.onCheckpoint,
	})
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("got %v, want ErrInterrupted", err)
	}
	if len(cc.cps) != 1 {
		t.Fatalf("expected exactly one checkpoint on interruption, got %d", len(cc.cps))
	}
	cp := cc.cps[0]
	if cp.InputRowsDone != 6 || cp.Rows != 6 {
		t.Errorf("interrupted checkpoint = %+v, want the 6 rows (A and B) done before cancellation was noticed", cp)
	}
}

// The run being interrupted is a fact about the world, not about whether the
// last checkpoint upload happened to land: the prior periodic checkpoint (or
// nothing, in this fixture, since none was due yet) is already durable and
// still resumes correctly, so a failed final checkpoint must not turn the
// year into a reported failure. It does have to reach a human, though, so
// the returned error must still name the checkpoint failure while
// errors.Is(err, ErrInterrupted) keeps holding -- that is exactly what
// cmd/buildgreeks's runYear tests to choose exit code 2 over exit code 1.
func TestYearCancelledContextReportsInterruptedEvenIfFinalCheckpointFails(t *testing.T) {
	rows := threeContractCheckpointFixture(t)
	in, out := t.TempDir(), t.TempDir()
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"), rows)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancelled before Year ever checks it

	checkpointStoreDown := errors.New("checkpoint store is unreachable")
	onCheckpoint := func(Checkpoint) error { return checkpointStoreDown }

	_, err := Year(ctx, YearOptions{
		Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget:  3,
		OnCheckpoint: onCheckpoint,
	})
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("got %v, want an error still matching ErrInterrupted even though the final checkpoint failed", err)
	}
	if !errors.Is(err, checkpointStoreDown) {
		t.Errorf("got %v, want the checkpoint failure (%v) still reachable in the error for an operator to see", err, checkpointStoreDown)
	}
}

// A resumed run must refuse an incoherent checkpoint rather than silently
// seeding from it: a truncated, hand-edited, or wrongly-produced checkpoint
// would otherwise make Year skip real compute while seeding the manifest
// from numbers that do not describe it, and the row-count invariant at the
// end would not catch it, because both sides are inflated by the same bad
// number. Each of the three comparisons validateCheckpoint makes gets its
// own case here.
func TestYearRejectsIncoherentCheckpoint(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	exp := isoDay(t, "2025-06-20")
	writeGreeks(t, filepath.Join(in, "2025_final.parquet"),
		[]model.GreeksRow{dayRow(t, "O:A250620C00100000", "2025-01-05", exp)})

	cases := []struct {
		name string
		cp   Checkpoint
		want string
	}{
		{
			name: "wrong year",
			cp:   Checkpoint{Year: 2024, InputRowsDone: 1, Rows: 1, Parts: []writer.Part{{Key: "k", Rows: 1}}},
			want: "year",
		},
		{
			name: "parts do not sum to Rows",
			cp:   Checkpoint{Year: 2025, InputRowsDone: 5, Rows: 5, Parts: []writer.Part{{Key: "k", Rows: 3}}},
			want: "sum",
		},
		{
			name: "Rows does not equal InputRowsDone",
			cp:   Checkpoint{Year: 2025, InputRowsDone: 5, Rows: 3, Parts: []writer.Part{{Key: "k", Rows: 3}}},
			want: "InputRowsDone",
		},
		{
			// A part key that cannot be parsed cannot be checked against
			// NextPart at all, so it is refused rather than waved through.
			name: "part key is not a part path",
			cp:   Checkpoint{Year: 2025, InputRowsDone: 3, Rows: 3, Parts: []writer.Part{{Key: "k", Rows: 3}}, NextPart: map[int]int{1: 1}},
			want: "part-NNN",
		},
		{
			// NextPart is where a resumed run starts writing each month
			// again. At or below an index the checkpoint already claims, the
			// resumed run reopens that index and overwrites an object the
			// manifest is going to name — durable rows silently replaced by
			// different ones, with every other number still balancing.
			name: "next part index would overwrite a part the checkpoint holds",
			cp: Checkpoint{Year: 2025, InputRowsDone: 3, Rows: 3,
				Parts:    []writer.Part{{Key: "year=2025/month=01/part-002.parquet", Rows: 3}},
				NextPart: map[int]int{1: 2}},
			want: "overwrite",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cp := c.cp
			_, err := Year(context.Background(), YearOptions{
				Year: 2025, In: source.NewLocalDir(in), InKey: "2025_final.parquet",
				OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
				Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
				Checkpoint: &cp,
			})
			if err == nil {
				t.Fatal("accepted an incoherent checkpoint")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want an error mentioning %q", err, c.want)
			}
		})
	}
}

// countPartRows opens a written output part directly from disk and counts
// its rows, independent of anything Year or the writer recorded about it, so
// a test can prove a file on disk was left alone rather than merely trusting
// the in-memory manifest's opinion of it.
func countPartRows(t *testing.T, path string) int64 {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		t.Fatal(err)
	}
	pf, err := parquet.OpenFile(fh, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	return pf.NumRows()
}

// A checkpoint that lands in the middle of a month, not on a month boundary,
// must still seed the writer's next-part index correctly. The end-to-end
// checkpoint fixture above happens to interrupt exactly between two months,
// so January is always complete before February is touched and the seeded
// index is never exercised (it would be zero either way). Reopening
// part-000 of a partially written month on resume would silently clobber
// the prior run's rows in production; this fixture forces that path by
// checkpointing after the first of two contracts sharing one month.
func TestYearResumeSeedsPartIndexMidMonth(t *testing.T) {
	exp := isoDay(t, "2025-06-20")
	// Two contracts, both January: D gets 2 days, E gets 1.
	rows := []model.GreeksRow{
		dayRow(t, "O:D250620C00100000", "2025-01-05", exp),
		dayRow(t, "O:D250620C00100000", "2025-01-06", exp),
		dayRow(t, "O:E250620C00100000", "2025-01-10", exp),
	}

	in1, out := t.TempDir(), t.TempDir()
	writeGreeks(t, filepath.Join(in1, "2025_final.parquet"), rows)

	// Run 1 is interrupted right after D's 2 rows checkpoint, before E is
	// ever seen: the checkpoint callback itself cancels the context, so by
	// the time afterFlush checks for cancellation (right after that same
	// flush) it is already set, and Year stops without ever flushing E.
	ctx, cancel := context.WithCancel(context.Background())
	var cc checkpointCollector
	onCheckpoint := func(cp Checkpoint) error {
		cc.onCheckpoint(cp)
		cancel()
		return nil
	}
	_, err := Year(ctx, YearOptions{
		Year: 2025, In: source.NewLocalDir(in1), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget: 2, CheckpointRows: 1,
		OnCheckpoint: onCheckpoint,
	})
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("run 1: got %v, want ErrInterrupted", err)
	}
	cp := cc.cps[0]
	if cp.InputRowsDone != 2 || cp.Rows != 2 {
		t.Fatalf("run 1 checkpoint = %+v, want InputRowsDone=2 Rows=2 (only D)", cp)
	}
	partZero := filepath.Join(out, "year=2025/month=01/part-000.parquet")
	if rows := countPartRows(t, partZero); rows != 2 {
		t.Fatalf("part-000 on disk after run 1 has %d rows, want 2", rows)
	}

	// Run 2 resumes into the SAME output root -- the live prefix a real
	// resume writes back into -- re-supplying the same 3-row input. If the
	// part index were not seeded from the checkpoint, January would reopen
	// at part-000 and silently overwrite D's already-durable rows with E's.
	in2 := t.TempDir()
	writeGreeks(t, filepath.Join(in2, "2025_final.parquet"), rows)
	rep2, err := Year(context.Background(), YearOptions{
		Year: 2025, In: source.NewLocalDir(in2), InKey: "2025_final.parquet",
		OutRoot: out, Steps: greeks.Steps, VegaBump: greeks.VegaBump,
		Workers: 1, TargetBytes: 1 << 30, RowGroupRows: 1000,
		BatchTarget: 2,
		Checkpoint:  &cp,
	})
	if err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if rep2.Stats.Rows != 1 {
		t.Errorf("run 2 Stats.Rows = %d, want 1 (only E)", rep2.Stats.Rows)
	}

	partOne := filepath.Join(out, "year=2025/month=01/part-001.parquet")
	if _, err := os.Stat(partOne); err != nil {
		t.Fatalf("expected run 2 to write part-001, got %v", err)
	}
	if rows := countPartRows(t, partZero); rows != 2 {
		t.Errorf("part-000 on disk after run 2 has %d rows, want 2 (unchanged)", rows)
	}
	if rows := countPartRows(t, partOne); rows != 1 {
		t.Errorf("part-001 on disk after run 2 has %d rows, want 1 (only E)", rows)
	}
	if m, _ := filepath.Glob(filepath.Join(out, "year=2025/month=01", "part-*.parquet")); len(m) != 2 {
		t.Errorf("january parts on disk: %v, want exactly part-000 and part-001", m)
	}
}
