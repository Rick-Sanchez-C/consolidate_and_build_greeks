package rebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/carry"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/fill"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/validate"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/writer"
)

// ErrInterrupted is returned by Year when its context is cancelled. It is
// returned only after a final checkpoint covering the work done so far has
// been taken, so it is a normal, resumable outcome for the caller to expect
// on interruptible capacity, not a failure.
var ErrInterrupted = errors.New("rebuild: interrupted")

// Checkpoint is the resumable unit for one year's rebuild: everything a later
// call to Year needs to continue without recomputing a row this one already
// wrote. Persisting it (and later reloading it into YearOptions.Checkpoint)
// is entirely the caller's job; Year only produces and consumes it.
type Checkpoint struct {
	Year int
	// InputRowsDone is the count of leading input rows, out of the same
	// input file passed again on resume, that are already durably written.
	// A resumed run discards exactly this many rows before any fill or
	// pricing runs.
	InputRowsDone int64
	// NextPart is the next free part index per month, i.e. writer.Config's
	// Resume shape directly.
	NextPart map[int]int
	// Parts is the accumulated manifest parts as of this checkpoint: every
	// part closed by this run and every run before it.
	Parts []writer.Part
	// Rows is the accumulated output row count as of this checkpoint. By
	// the fill's one-row-in-one-row-out property this always equals
	// InputRowsDone; a divergence would mean the fill had stopped being
	// one-to-one, a defect elsewhere entirely.
	Rows int64
}

type YearOptions struct {
	Year         int
	In           source.Opener
	InKey        string
	CarryOpener  source.Opener
	CarryKey     string
	OutRoot      string
	Steps        int
	VegaBump     float64
	Workers      int
	TargetBytes  int64
	RowGroupRows int
	RepriceEvery int
	RepriceTol   float64
	// Checkpoint is what an interrupted run left behind. On a resumed run,
	// Year discards its InputRowsDone leading rows of the (re-supplied, full)
	// input before any fill or pricing happens, seeds the writer's next-part
	// state from NextPart, and seeds the accumulated manifest from Parts and
	// Rows. The final manifest is the union of the checkpoint's parts and
	// this run's.
	Checkpoint *Checkpoint
	// CheckpointRows is how many input rows Year consumes between
	// checkpoints. Zero uses the production default (defaultCheckpointRows).
	CheckpointRows int64
	// OnPartClosed is forwarded to writer.Config.OnPartClosed, after Year's
	// own bookkeeping of that part has run. An error from it aborts the
	// write that triggered it.
	OnPartClosed func(writer.Part, string) error
	// OnCheckpoint is called every time Year takes a checkpoint: after
	// CheckpointRows input rows have been consumed since the last one, and
	// once more, finally, if Ctx is cancelled. Persisting the value handed
	// to it is the caller's responsibility, not Year's.
	OnCheckpoint func(Checkpoint) error
	OnRows       func(int64)
	// CarryMissing records that the caller's carry pre-pass found no
	// prior-year input for this year, even though the year is after 2022 and
	// so is expected to have a predecessor. Year does not compute this
	// itself — it only has CarryOpener/CarryKey, and a missing carry file
	// there is indistinguishable from "no data yet written" versus "the
	// predecessor never existed" — so the caller (the CLI's pre-pass) sets
	// it and Year copies it straight into the report, unmodified.
	CarryMissing bool
	// BatchTarget is the number of rows accumulated before Year looks for a
	// contract boundary to cut a flush at. Zero uses the production default
	// (defaultBatchTarget); tests set it small so both the ordinary-cut and
	// no-boundary-found branches of that logic are reachable without a
	// half-million-row fixture.
	BatchTarget int
}

// defaultBatchTarget is the production row count Year accumulates before
// cutting a batch at a contract boundary.
const defaultBatchTarget = 500_000

// defaultCheckpointRows is the production number of input rows Year consumes
// between checkpoints (spec section 5).
const defaultCheckpointRows = 40_000_000

type YearReport struct {
	Manifest       writer.Manifest `json:"manifest"`
	Stats          Stats           `json:"stats"`
	Counts         validate.Counts `json:"counts"`
	RepriceChecked int             `json:"reprice_checked"`
	RepriceWorst   float64         `json:"reprice_worst"`
	InputRows      int64           `json:"input_rows"`
	// CarryMissing is true when the year's carry pre-pass found no
	// prior-year input even though this year is after 2022 and so is
	// expected to have a predecessor. It is not an error: the year still
	// runs, just with every contract unfilled at its first days, exactly as
	// if it had no history at all. A true value in a production run against
	// a prefix that should hold the previous year points at a real gap in
	// the source data, so this is surfaced in the manifest report rather
	// than only logged, and is not set (stays false) when the year
	// genuinely has no predecessor, i.e. 2022 itself.
	CarryMissing bool `json:"carry_missing"`
}

// cloneIntMap returns an independent copy of m, so a Checkpoint snapshot
// handed to a caller never aliases state Year goes on to mutate.
func cloneIntMap(m map[int]int) map[int]int {
	out := make(map[int]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// validateCheckpoint refuses a checkpoint that is internally incoherent,
// rather than silently seeding Year from it. A truncated, hand-edited, or
// wrongly-produced checkpoint would otherwise make Year skip InputRowsDone
// rows of real compute while seeding the manifest from a Rows or Parts field
// that does not actually describe them — and the row-count invariant at the
// end of Year would not catch it, because both sides of that check are
// inflated by the same bad number. The result would be a manifest that
// balances while naming parts that do not cover every row: a plausible
// looking wrong artefact, which is exactly what this codebase exists to stop
// producing. An unparseable or inconsistent checkpoint is an error to
// refuse, not something to patch over or skip.
func validateCheckpoint(cp *Checkpoint, year int) error {
	if cp.Year != year {
		return fmt.Errorf("checkpoint is for year %d, not %d", cp.Year, year)
	}
	var partRows int64
	for _, p := range cp.Parts {
		partRows += p.Rows
	}
	if partRows != cp.Rows {
		return fmt.Errorf("checkpoint parts sum to %d rows, but Rows is %d", partRows, cp.Rows)
	}
	if cp.Rows != cp.InputRowsDone {
		return fmt.Errorf("checkpoint Rows is %d, but InputRowsDone is %d", cp.Rows, cp.InputRowsDone)
	}
	// NextPart is where the resumed run starts writing each month again, so
	// it must be strictly past every part index the checkpoint already
	// claims. A checkpoint whose NextPart is at or below one of its own
	// parts' indices — truncated, hand-edited, or produced by something
	// other than snapshot — would make this run reopen that index and
	// overwrite an object the manifest is going to name, silently replacing
	// durable rows with different ones.
	highest := map[int]int{}
	for _, p := range cp.Parts {
		var y, m, idx int
		if _, err := fmt.Sscanf(p.Key, "year=%d/month=%02d/part-%03d.parquet", &y, &m, &idx); err != nil {
			return fmt.Errorf("checkpoint part key %q is not year=Y/month=MM/part-NNN.parquet: %w", p.Key, err)
		}
		if cur, ok := highest[m]; !ok || idx > cur {
			highest[m] = idx
		}
	}
	for m, idx := range highest {
		if cp.NextPart[m] <= idx {
			return fmt.Errorf("checkpoint month %02d has next part index %d, but already holds part %03d; resuming would overwrite it",
				m, cp.NextPart[m], idx)
		}
	}
	return nil
}

// Year streams one input file, rebuilds it and writes the partitioned output.
// Batches are cut at contract boundaries so no contract is split across two
// calls to RowGroup, which the fill requires.
//
// ctx is checked for cancellation after every flush. A cancelled ctx causes
// Year to take a final checkpoint, call OnCheckpoint with it, and return
// ErrInterrupted. Nil is not valid; pass context.Background() if there is
// nothing more specific. It is a parameter rather than a YearOptions field
// because YearOptions is a value callers may copy and reuse across runs,
// which a context must never be.
func Year(ctx context.Context, o YearOptions) (*YearReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	checkpointRows := o.CheckpointRows
	if checkpointRows <= 0 {
		checkpointRows = defaultCheckpointRows
	}

	carryMap := map[string]fill.Carry{}
	if o.CarryOpener != nil && o.CarryKey != "" {
		var err error
		if carryMap, err = carry.Load(o.CarryOpener, o.CarryKey); err != nil {
			return nil, fmt.Errorf("carry %s: %w", o.CarryKey, err)
		}
	}

	// skipTarget is how many leading input rows this run must discard before
	// the fill or any pricing ever sees a row: exactly the rows a prior run
	// already made durable. accParts/accRows/nextPart start from the
	// checkpoint (if any) and are kept current as this run's own parts
	// close, so at any point they describe the manifest as it would be
	// published right now.
	var skipTarget int64
	var accParts []writer.Part
	var accRows int64
	nextPart := map[int]int{}
	if o.Checkpoint != nil {
		if err := validateCheckpoint(o.Checkpoint, o.Year); err != nil {
			return nil, err
		}
		skipTarget = o.Checkpoint.InputRowsDone
		accRows = o.Checkpoint.Rows
		accParts = append([]writer.Part(nil), o.Checkpoint.Parts...)
		for m, idx := range o.Checkpoint.NextPart {
			nextPart[m] = idx
		}
	}

	// onPartClosed re-derives, by parsing each part's key, the same
	// next-free-part-index state the writer already maintains internally
	// (writer.W.nextIdx) but does not expose. This is a duplicated source of
	// truth, and the two can drift: the writer advances its own index past a
	// zero-row part it deletes without ever firing this callback (see
	// writer.finish), so nextPart here would not include that index. That is
	// safe rather than a live bug, because the skipped index names a file
	// that the writer already deleted; a later run reopening that same index
	// starts a fresh file and clobbers nothing. It would stop being safe only
	// if something else started relying on nextPart being exhaustive rather
	// than merely "at least high enough to avoid overwriting a real part".
	onPartClosed := func(p writer.Part, path string) error {
		var y, m, idx int
		if _, err := fmt.Sscanf(p.Key, "year=%d/month=%02d/part-%03d.parquet", &y, &m, &idx); err != nil {
			return fmt.Errorf("part key %q is not year=Y/month=MM/part-NNN.parquet: %w", p.Key, err)
		}
		if idx+1 > nextPart[m] {
			nextPart[m] = idx + 1
		}
		// The part joins the accumulated manifest state only once the
		// caller's hook has made it durable. Today any hook error aborts the
		// year outright, so the ordering is not observable; it starts
		// mattering the moment a caller retries and continues past a failed
		// upload, which would otherwise checkpoint — and eventually
		// publish — a part that never reached the destination.
		if o.OnPartClosed != nil {
			if err := o.OnPartClosed(p, path); err != nil {
				return err
			}
		}
		accParts = append(accParts, p)
		accRows += p.Rows
		return nil
	}

	w := writer.New(writer.Config{Root: o.OutRoot, Year: o.Year,
		TargetBytes: o.TargetBytes, RowGroupRows: o.RowGroupRows,
		Resume: nextPart, OnPartClosed: onPartClosed})

	// snapshot builds the Checkpoint Year would hand a caller right now,
	// given how many input rows are done as of the most recent flush.
	snapshot := func(inputRowsDone int64) (Checkpoint, error) {
		cp := Checkpoint{
			Year:          o.Year,
			InputRowsDone: inputRowsDone,
			NextPart:      cloneIntMap(nextPart),
			Parts:         append([]writer.Part(nil), accParts...),
			Rows:          accRows,
		}
		// This must hold by the fill's one-row-in-one-row-out property: every
		// input row that is not skipped produces exactly one output row, so
		// the rows made durable and the input rows they came from always
		// match. A mismatch here is not a checkpoint bug; it means the fill
		// stopped being one-to-one somewhere upstream, silently.
		if cp.Rows != cp.InputRowsDone {
			return Checkpoint{}, fmt.Errorf(
				"checkpoint invariant violated: %d output rows for %d input rows done (fill is not one-to-one)",
				cp.Rows, cp.InputRowsDone)
		}
		return cp, nil
	}

	takeCheckpoint := func(inputRowsDone int64) error {
		if err := w.Checkpoint(); err != nil {
			return err
		}
		// snapshot's one-to-one check must run every time a checkpoint is
		// taken, whether or not a caller registered OnCheckpoint, or the
		// detector would only ever fire for callers that happened to want
		// the checkpoint persisted -- silently disarming it for anyone who
		// did not.
		cp, err := snapshot(inputRowsDone)
		if err != nil {
			return err
		}
		if o.OnCheckpoint == nil {
			return nil
		}
		return o.OnCheckpoint(cp)
	}

	rep := &YearReport{CarryMissing: o.CarryMissing}
	var pending []model.GreeksRow
	// lastFlushedTicker is the last ticker of the previous flushed batch.
	// Every batch is cut at a contract boundary on the assumption that the
	// input is physically sorted by ticker, so the first ticker of a batch
	// must be strictly greater than it. If that ever stopped holding, a
	// contract's days would arrive split across two batches and the second
	// half would be filled from an empty state: valid-looking output, wrong
	// numbers, nothing downstream able to tell.
	var lastFlushedTicker string
	var flushed bool
	// rowsFlushedThisRun is how many post-skip input rows this run has
	// handed to flush so far (successfully). Added to skipTarget it gives
	// the input-rows-done figure a checkpoint records.
	var rowsFlushedThisRun int64
	// lastCheckpointDone is the input-rows-done value as of the last
	// checkpoint (or the run's start, i.e. skipTarget, if none yet).
	lastCheckpointDone := skipTarget

	flush := func(rows []model.GreeksRow) error {
		if len(rows) == 0 {
			return nil
		}
		if flushed && rows[0].Ticker <= lastFlushedTicker {
			return fmt.Errorf("input is not sorted by ticker: batch starts at %q, after a batch ending at %q",
				rows[0].Ticker, lastFlushedTicker)
		}
		lastFlushedTicker, flushed = rows[len(rows)-1].Ticker, true
		out, st, err := RowGroup(rows, carryMap, o.Steps, o.VegaBump, o.Workers)
		if err != nil {
			return err
		}
		if err := validate.Invariants(out); err != nil {
			return err
		}
		if o.RepriceEvery > 0 {
			n, worst, err := validate.Reprice(out, o.Steps, o.RepriceEvery, o.RepriceTol)
			if err != nil {
				return err
			}
			rep.RepriceChecked += n
			if worst > rep.RepriceWorst {
				rep.RepriceWorst = worst
			}
		}
		c := validate.Diagnostics(out)
		rep.Counts.DeltaOutOfRange += c.DeltaOutOfRange
		rep.Counts.CallDeltaNegative += c.CallDeltaNegative
		rep.Counts.PutDeltaPositive += c.PutDeltaPositive
		rep.Counts.GammaNegative += c.GammaNegative
		rep.Counts.VegaNegative += c.VegaNegative
		rep.Counts.ThetaPositive += c.ThetaPositive
		rep.Stats.add(st)
		// The writer's month entries are not removed once an error path has
		// closed them, so a Close after a failed Write would re-run the
		// finish logic on already-closed handles. Return here, before Close,
		// on the failure path and never add a deferred Close that would
		// reintroduce that ordering.
		if err := w.Write(out); err != nil {
			return err
		}
		rowsFlushedThisRun += int64(len(rows))
		if o.OnRows != nil {
			o.OnRows(int64(len(out)))
		}
		return nil
	}

	// afterFlush runs the two checks the design requires after every flush:
	// a periodic checkpoint once enough input rows have been consumed since
	// the last one, and cancellation, which forces a final checkpoint of its
	// own and ends the run. It must only ever be called right after a flush
	// succeeds, never mid-batch, or a checkpoint could land inside a
	// contract's rows.
	afterFlush := func() error {
		done := skipTarget + rowsFlushedThisRun
		if done-lastCheckpointDone >= checkpointRows {
			if err := takeCheckpoint(done); err != nil {
				return err
			}
			lastCheckpointDone = done
		}
		if ctx.Err() != nil {
			// The run was interrupted: that is a fact about the world, not
			// about whether this final checkpoint lands. The prior periodic
			// checkpoint is already durable and still resumes correctly, so
			// a failure here loses nothing but does need to reach a human —
			// it is wrapped into the returned error rather than swallowed,
			// while ErrInterrupted itself is always what errors.Is sees, so
			// the caller's exit-code decision never flips to "real failure"
			// because a trailing upload was slow.
			if err := takeCheckpoint(done); err != nil {
				return fmt.Errorf("%w: final checkpoint failed: %w", ErrInterrupted, err)
			}
			return ErrInterrupted
		}
		return nil
	}

	batchTarget := o.BatchTarget
	if batchTarget <= 0 {
		batchTarget = defaultBatchTarget
	}
	var skipped int64
	n, err := source.ScanGreeks(o.In, o.InKey, 8192, func(rows []model.GreeksRow) error {
		// Discard rows while the skip counter is below the target,
		// incrementing it, and never append them to pending: nothing
		// downstream (the fill, the pricing) is ever run for them, which is
		// the entire point of resuming from a checkpoint rather than at the
		// writer. This is safe to do at whole-row granularity, rather than
		// tracking anything more granular, only because batches are always
		// cut at contract boundaries (below): a checkpoint's InputRowsDone
		// is therefore always exactly the count of input rows up to some
		// contract boundary, so skipping that many rows here never lands
		// mid-contract and never restarts a cascade halfway through.
		if skipped < skipTarget {
			remain := skipTarget - skipped
			if remain > int64(len(rows)) {
				remain = int64(len(rows))
			}
			skipped += remain
			rows = rows[remain:]
			if len(rows) == 0 {
				return nil
			}
		}
		pending = append(pending, rows...)
		if len(pending) < batchTarget {
			return nil
		}
		// Cut at the last contract boundary so a contract is never split
		// across two flushes: the fill needs a contract's whole run of days
		// together. This assumes the input is physically sorted by ticker and
		// then by date within each ticker — measured directly on the real
		// vendor file and recorded in the design spec — so scanning
		// backward from the end of pending for a change of ticker finds a
		// true contract boundary rather than a coincidental repeat. If a
		// single contract's rows span the whole accumulated batch, no
		// boundary exists in it; keep accumulating rather than flush a
		// partial contract, which would restart the fill mid-run.
		cut := len(pending)
		last := pending[cut-1].Ticker
		for cut > 0 && pending[cut-1].Ticker == last {
			cut--
		}
		if cut == 0 {
			return nil // one contract spans the whole batch; keep accumulating
		}
		if err := flush(pending[:cut]); err != nil {
			return err
		}
		pending = append([]model.GreeksRow(nil), pending[cut:]...)
		return afterFlush()
	})
	if err != nil {
		return nil, err
	}
	if err := flush(pending); err != nil {
		return nil, err
	}
	if err := afterFlush(); err != nil {
		return nil, err
	}
	rep.InputRows = n

	if _, err := w.Close(); err != nil {
		return nil, err
	}
	// This run's own parts are already folded into accParts/accRows above,
	// via onPartClosed, as each one closed — whether at a mid-run
	// Checkpoint or here at the final Close. w.Close's own Manifest return
	// describes only this run's writer instance, so it is not used directly;
	// accParts/accRows already hold the full union of every prior checkpoint
	// and this run.
	rep.Manifest = writer.Manifest{Year: o.Year, Rows: accRows, Parts: accParts}
	if rep.Manifest.Rows != n {
		return nil, fmt.Errorf("row count mismatch: read %d, wrote %d", n, rep.Manifest.Rows)
	}
	if o.OutRoot != "" {
		dir := filepath.Join(o.OutRoot, "_manifest")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", o.Year)), b, 0o644); err != nil {
			return nil, err
		}
	}
	return rep, nil
}
