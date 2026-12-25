package writer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

func row(dateISO string, tk string) model.V2Row {
	d, err := dates.ParseISO(dateISO)
	if err != nil {
		panic(err)
	}
	return model.V2Row{Ticker: tk, Date: d, DTE: 10, GreeksStatus: 0}
}

func TestRoutesRowsToMonthPartitions(t *testing.T) {
	root := t.TempDir()
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100})
	if err := w.Write([]model.V2Row{
		row("2025-01-15", "O:A250117C00055000"),
		row("2025-01-31", "O:B250117C00055000"),
		row("2025-03-03", "O:C250117C00055000"),
		row("2025-12-31", "O:D250117C00055000"),
	}); err != nil {
		t.Fatal(err)
	}
	man, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if man.Rows != 4 {
		t.Errorf("manifest rows %d want 4", man.Rows)
	}
	for _, want := range []string{"year=2025/month=01", "year=2025/month=03", "year=2025/month=12"} {
		matches, _ := filepath.Glob(filepath.Join(root, want, "part-*.parquet"))
		if len(matches) == 0 {
			t.Errorf("no part written under %s", want)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(root, "year=2025/month=02", "*")); len(matches) != 0 {
		t.Errorf("february has no rows and must have no file")
	}
	// January's two rows must share one part.
	jan, _ := filepath.Glob(filepath.Join(root, "year=2025/month=01", "part-*.parquet"))
	if len(jan) != 1 {
		t.Fatalf("january parts: %d want 1", len(jan))
	}
	if n := countRows(t, jan[0]); n != 2 {
		t.Errorf("january rows %d want 2", n)
	}
}

func TestRotatesWhenTargetSizeExceeded(t *testing.T) {
	root := t.TempDir()
	// A tiny target forces a rotation on nearly every flush.
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1, RowGroupRows: 2})
	var rows []model.V2Row
	for i := 0; i < 10; i++ {
		rows = append(rows, row("2025-05-05", "O:A250117C00055000"))
	}
	if err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	man, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	parts, _ := filepath.Glob(filepath.Join(root, "year=2025/month=05", "part-*.parquet"))
	if len(parts) < 2 {
		t.Fatalf("parts %d, want rotation into at least 2", len(parts))
	}
	var total int64
	for _, p := range man.Parts {
		total += p.Rows
	}
	if total != 10 {
		t.Errorf("manifest counts %d rows want 10", total)
	}
	if man.Rows != 10 {
		t.Errorf("manifest total %d want 10", man.Rows)
	}
}

// Resume gives the writer the next free part index per month; it does not
// skip any rows itself (that is now the input's job, in a later task).
func TestResumeStartsAtRecordedIndex(t *testing.T) {
	root := t.TempDir()
	// An earlier run left month 07 having already written part-000.
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100,
		Resume: map[int]int{7: 1}})
	if err := w.Write([]model.V2Row{
		row("2025-07-09", "O:C250117C00055000"),
	}); err != nil {
		t.Fatal(err)
	}
	man, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if man.Rows != 1 {
		t.Fatalf("manifest rows %d want 1", man.Rows)
	}
	if len(man.Parts) != 1 || man.Parts[0].Key != "year=2025/month=07/part-001.parquet" {
		t.Fatalf("parts %+v want a single part-001", man.Parts)
	}
	if _, err := os.Stat(filepath.Join(root, "year=2025/month=07/part-000.parquet")); !os.IsNotExist(err) {
		t.Error("part-000 was rewritten; a resumed run must leave it alone")
	}
}

// A month with no resume entry starts from part-000.
func TestResumeDoesNotAffectOtherMonths(t *testing.T) {
	root := t.TempDir()
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100,
		Resume: map[int]int{7: 1}})
	if err := w.Write([]model.V2Row{row("2025-08-08", "O:A250117C00055000")}); err != nil {
		t.Fatal(err)
	}
	man, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if man.Rows != 1 || len(man.Parts) != 1 {
		t.Fatalf("manifest %+v want one row in one part", man)
	}
	if man.Parts[0].Key != "year=2025/month=08/part-000.parquet" {
		t.Errorf("key %s want part-000 of month 08", man.Parts[0].Key)
	}
}

// The callback fires exactly once per closed non-empty part, with the same
// key and row count the manifest records.
func TestOnPartClosedFiresWithManifestData(t *testing.T) {
	root := t.TempDir()
	var calls []Part
	var paths []string
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100,
		OnPartClosed: func(p Part, localPath string) error {
			calls = append(calls, p)
			paths = append(paths, localPath)
			return nil
		}})
	if err := w.Write([]model.V2Row{
		row("2025-01-15", "O:A250117C00055000"),
		row("2025-01-31", "O:B250117C00055000"),
		row("2025-03-03", "O:C250117C00055000"),
	}); err != nil {
		t.Fatal(err)
	}
	man, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != len(man.Parts) {
		t.Fatalf("callback fired %d times, manifest has %d parts", len(calls), len(man.Parts))
	}
	byKey := map[string]Part{}
	for _, p := range man.Parts {
		byKey[p.Key] = p
	}
	for i, c := range calls {
		want, ok := byKey[c.Key]
		if !ok {
			t.Fatalf("callback fired for key %s not in manifest", c.Key)
		}
		if c.Rows != want.Rows || c.Bytes != want.Bytes {
			t.Errorf("callback part %+v does not match manifest part %+v", c, want)
		}
		if paths[i] != filepath.Join(root, filepath.FromSlash(c.Key)) {
			t.Errorf("callback localPath %s want %s", paths[i], filepath.Join(root, filepath.FromSlash(c.Key)))
		}
	}
}

// A callback error aborts the write that triggered it (here, a rotation
// inside Write) and propagates out.
func TestOnPartClosedErrorPropagatesFromWrite(t *testing.T) {
	root := t.TempDir()
	boom := fmt.Errorf("upload failed")
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1, RowGroupRows: 2,
		OnPartClosed: func(p Part, localPath string) error {
			return boom
		}})
	var rows []model.V2Row
	for i := 0; i < 10; i++ {
		rows = append(rows, row("2025-05-05", "O:A250117C00055000"))
	}
	err := w.Write(rows)
	if err == nil {
		t.Fatal("want an error from the callback to propagate")
	}
	if !errors.Is(err, boom) {
		t.Errorf("got error %v, want it to wrap %v", err, boom)
	}
}

// An empty part (one opened by a rotation but never written to again) is
// still deleted, and must not fire the callback: there is nothing to upload.
func TestOnPartClosedNotFiredForEmptyPart(t *testing.T) {
	root := t.TempDir()
	var closedKeys []string
	// A tiny target forces a rotation after the single row, opening a
	// second part for May that never receives a row.
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1, RowGroupRows: 1,
		OnPartClosed: func(p Part, localPath string) error {
			closedKeys = append(closedKeys, p.Key)
			return nil
		}})
	if err := w.Write([]model.V2Row{row("2025-05-05", "O:A250117C00055000")}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if len(closedKeys) != 1 || closedKeys[0] != "year=2025/month=05/part-000.parquet" {
		t.Fatalf("closed keys %v, want exactly part-000 (part-001 is empty and must not fire)", closedKeys)
	}
	if _, err := os.Stat(filepath.Join(root, "year=2025/month=05/part-001.parquet")); !os.IsNotExist(err) {
		t.Error("empty part-001 must have been deleted")
	}
}

// Checkpoint closes every open month part, firing the callback for each, and
// leaves the writer able to continue: a month written to afterwards opens a
// fresh part at the next index rather than overwriting.
func TestCheckpointClosesOpenPartsAndContinuesAtNextIndex(t *testing.T) {
	root := t.TempDir()
	var closedKeys []string
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100,
		OnPartClosed: func(p Part, localPath string) error {
			closedKeys = append(closedKeys, p.Key)
			return nil
		}})
	if err := w.Write([]model.V2Row{
		row("2025-06-06", "O:A250117C00055000"),
		row("2025-07-07", "O:B250117C00055000"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	wantKeys := map[string]bool{
		"year=2025/month=06/part-000.parquet": true,
		"year=2025/month=07/part-000.parquet": true,
	}
	if len(closedKeys) != 2 {
		t.Fatalf("checkpoint fired callback %d times, want 2: %v", len(closedKeys), closedKeys)
	}
	for _, k := range closedKeys {
		if !wantKeys[k] {
			t.Errorf("unexpected key closed by checkpoint: %s", k)
		}
	}
	if n := countRows(t, filepath.Join(root, "year=2025/month=06/part-000.parquet")); n != 1 {
		t.Errorf("june part-000 rows %d want 1", n)
	}
	// Write more rows to month 06 after the checkpoint: must continue at
	// part-001, not overwrite part-000.
	if err := w.Write([]model.V2Row{row("2025-06-06", "O:C250117C00055000")}); err != nil {
		t.Fatal(err)
	}
	man, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	var junePartKeys []string
	for _, p := range man.Parts {
		if p.Key == "year=2025/month=06/part-000.parquet" || p.Key == "year=2025/month=06/part-001.parquet" {
			junePartKeys = append(junePartKeys, p.Key)
		}
	}
	sort.Strings(junePartKeys)
	if len(junePartKeys) != 2 || junePartKeys[0] != "year=2025/month=06/part-000.parquet" || junePartKeys[1] != "year=2025/month=06/part-001.parquet" {
		t.Fatalf("june parts after checkpoint+write: %v, want part-000 and part-001", junePartKeys)
	}
	// part-000 must be untouched (still 1 row) and part-001 must hold the
	// new row: no overwrite occurred.
	if n := countRows(t, filepath.Join(root, "year=2025/month=06/part-000.parquet")); n != 1 {
		t.Errorf("june part-000 rows after continuing %d want 1 (must not be overwritten)", n)
	}
	if n := countRows(t, filepath.Join(root, "year=2025/month=06/part-001.parquet")); n != 1 {
		t.Errorf("june part-001 rows %d want 1", n)
	}
}

// Checkpoint on a writer with nothing open is a no-op: it fires no callback
// and errors on nothing.
func TestCheckpointNoOpWhenNothingOpen(t *testing.T) {
	root := t.TempDir()
	fired := false
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100,
		OnPartClosed: func(p Part, localPath string) error {
			fired = true
			return nil
		}})
	if err := w.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if fired {
		t.Fatal("checkpoint on an empty writer must not fire the callback")
	}
}

// A Checkpoint that fails partway must not leave an already-closed month
// behind in the open set: the parquet writer and the file underneath it have
// been closed by then, so a later Checkpoint or Close finishing that same
// entry a second time operates on closed handles. Today the driver happens to
// abandon the year on a checkpoint error, which is the only reason this was
// never reachable; the writer must not depend on that.
func TestCheckpointRetiresAMonthEvenWhenFinishFails(t *testing.T) {
	root := t.TempDir()
	boom := errors.New("upload failed")
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100,
		OnPartClosed: func(p Part, localPath string) error { return boom }})
	if err := w.Write([]model.V2Row{row("2025-01-15", "O:A250117C00055000")}); err != nil {
		t.Fatal(err)
	}
	if err := w.Checkpoint(); !errors.Is(err, boom) {
		t.Fatalf("checkpoint error is %v, want %v", err, boom)
	}
	if len(w.months) != 0 {
		t.Errorf("a failed checkpoint left %d month(s) open with closed handles", len(w.months))
	}
	if _, err := w.Close(); err != nil {
		t.Errorf("closing after a failed checkpoint re-finished a closed part: %v", err)
	}
	if got := w.nextIdx[1]; got != 1 {
		t.Errorf("next index for january is %d, want 1: an index must never be reused", got)
	}
}

func TestRejectsRowFromAnotherYear(t *testing.T) {
	w := New(Config{Root: t.TempDir(), Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100})
	if err := w.Write([]model.V2Row{row("2024-12-31", "O:A250117C00055000")}); err == nil {
		t.Error("accepted a 2024 row in the 2025 writer")
	}
}

// An error partway through Write must not leave an already-open part
// unclosed: an unclosed parquet writer produces a file with no footer, which
// a reader cannot open. A month's part written before the error must still
// be a complete, readable parquet file.
func TestWriteClosesOpenPartsOnError(t *testing.T) {
	root := t.TempDir()
	w := New(Config{Root: root, Year: 2025, TargetBytes: 1 << 30, RowGroupRows: 100})
	err := w.Write([]model.V2Row{
		row("2025-04-04", "O:A250117C00055000"), // valid: opens April's part
		row("2024-12-31", "O:B250117C00055000"), // wrong year: aborts the call
	})
	if err == nil {
		t.Fatal("want an error for the cross-year row")
	}
	parts, _ := filepath.Glob(filepath.Join(root, "year=2025/month=04", "part-*.parquet"))
	if len(parts) != 1 {
		t.Fatalf("april parts %d want 1", len(parts))
	}
	if n := countRows(t, parts[0]); n != 1 {
		t.Errorf("april rows %d want 1: the part must have a footer, not be truncated", n)
	}
}

func countRows(t *testing.T, path string) int64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	pf, err := parquet.OpenFile(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	return pf.NumRows()
}
