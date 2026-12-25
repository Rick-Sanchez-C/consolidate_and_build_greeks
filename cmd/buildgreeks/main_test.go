package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/rebuild"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/writer"
)

// fakeUploader is an in-memory Uploader that, unlike publish.NewLocalDir,
// actually honours the context it is given: it fails a call whose context is
// already cancelled or expired, exactly as the AWS SDK does. That is the whole
// point of it. The local-directory uploader ignores its context entirely,
// which is why the resume smoke test could not reproduce the defect this file
// exists to pin down — publication running on the run's cancellable context,
// so the very cancellation that triggers the final checkpoint also rejects
// every write that would have made it durable.
type fakeUploader struct {
	mu      sync.Mutex
	objects map[string][]byte
	calls   []string
}

func newFakeUploader() *fakeUploader {
	return &fakeUploader{objects: map[string][]byte{}}
}

func (f *fakeUploader) record(op, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op+" "+key)
}

func (f *fakeUploader) Upload(ctx context.Context, key, localPath string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("upload %s: %w", key, err)
	}
	b, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	f.record("upload", key)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = b
	return nil
}

func (f *fakeUploader) PutJSON(ctx context.Context, key string, v any) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f.record("put", key)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = b
	return nil
}

func (f *fakeUploader) GetJSON(ctx context.Context, key string, v any) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("get %s: %w", key, err)
	}
	f.record("get", key)
	f.mu.Lock()
	b, ok := f.objects[key]
	f.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, v)
}

func (f *fakeUploader) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.objects[key]
	return ok
}

func (f *fakeUploader) get(t *testing.T, key string, v any) {
	t.Helper()
	f.mu.Lock()
	b, ok := f.objects[key]
	f.mu.Unlock()
	if !ok {
		f.mu.Lock()
		keys := make([]string, 0, len(f.objects))
		for k := range f.objects {
			keys = append(keys, k)
		}
		f.mu.Unlock()
		sort.Strings(keys)
		t.Fatalf("no object at %q; have %v", key, keys)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// testConfig is a yearConfig wired to fakes: nothing touches S3, nothing runs
// a real year of pricing, and every publication goes through up.
func testConfig(t *testing.T, up *fakeUploader) (yearConfig, *[]string) {
	t.Helper()
	var deleted []string
	var mu sync.Mutex
	return yearConfig{
		uploader:  up,
		outRoot:   t.TempDir(),
		outPrefix: "daily_greeks_v2",
		workers:   1,
		deleteKey: func(ctx context.Context, key string) error {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("delete %s: %w", key, err)
			}
			mu.Lock()
			defer mu.Unlock()
			deleted = append(deleted, key)
			up.mu.Lock()
			delete(up.objects, key)
			up.mu.Unlock()
			return nil
		},
	}, &deleted
}

// A Spot interruption cancels the run's context, and that cancellation is
// precisely what makes every year close its open parts, upload them and write
// a final checkpoint. If publication rode on that same cancelled context the
// whole feature would be dead on the instance: every upload and the checkpoint
// write would be rejected, the year would report a real failure instead of the
// interrupted sentinel, the run would exit 1 rather than 2, and the next run
// would find no checkpoint and recompute the year from scratch.
//
// The stub below reproduces rebuild.Year's contract on cancellation — fire
// OnPartClosed for each part it closes, then OnCheckpoint, then return
// ErrInterrupted — so the assertions are about the driver's plumbing only.
func TestRunYearInterruptionUploadsAndCheckpointsAfterCancel(t *testing.T) {
	up := newFakeUploader()
	cfg, _ := testConfig(t, up)

	partDir := filepath.Join(cfg.outRoot, "year=2022", "month=01")
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		t.Fatal(err)
	}
	partPath := filepath.Join(partDir, "part-000.parquet")
	if err := os.WriteFile(partPath, []byte("parquet bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	part := writer.Part{Key: "year=2022/month=01/part-000.parquet", Rows: 10, Bytes: 13}

	cfg.rebuildYear = func(ctx context.Context, o rebuild.YearOptions) (*rebuild.YearReport, error) {
		<-ctx.Done()
		if err := o.OnPartClosed(part, partPath); err != nil {
			return nil, err
		}
		cp := rebuild.Checkpoint{
			Year: 2022, InputRowsDone: 10, Rows: 10,
			NextPart: map[int]int{1: 1},
			Parts:    []writer.Part{part},
		}
		if err := o.OnCheckpoint(cp); err != nil {
			return nil, err
		}
		return nil, rebuild.ErrInterrupted
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan outcome, 1)
	go func() { done <- runYear(ctx, 2022, cfg) }()
	cancel()
	got := <-done

	if got.err != nil {
		t.Fatalf("interrupted year reported a real failure: %v", got.err)
	}
	if !got.interrupted {
		t.Fatal("year did not report itself interrupted")
	}
	var cp rebuild.Checkpoint
	up.get(t, "daily_greeks_v2/_checkpoint/2022.json", &cp)
	if cp.Year != 2022 || cp.InputRowsDone != 10 || cp.Rows != 10 {
		t.Errorf("persisted checkpoint is %+v, want year 2022 with 10 rows done", cp)
	}
	if !up.has("daily_greeks_v2/year=2022/month=01/part-000.parquet") {
		t.Error("the part closed by the interruption was not uploaded")
	}
	if _, err := os.Stat(partPath); !os.IsNotExist(err) {
		t.Errorf("uploaded part was not deleted locally: %v", err)
	}
	if up.has("daily_greeks_v2/_manifest/2022.json") {
		t.Error("an interrupted year published a manifest; the manifest is the publication gate")
	}
}

// The documented resume is "fire the launch workflow again with the same
// years" (README, spec section 6), so a resumed run always names years that
// already finished. A finished year has a manifest and no checkpoint — the
// manifest write is what deletes the checkpoint — so looking only for a
// checkpoint would treat it as fresh and pay for the whole year again, and
// rewrite parts under a prefix a reader is entitled to trust.
func TestRunYearSkipsAnAlreadyPublishedYear(t *testing.T) {
	up := newFakeUploader()
	cfg, deleted := testConfig(t, up)

	rep := rebuild.YearReport{
		Manifest:  writer.Manifest{Year: 2022, Rows: 42, Parts: []writer.Part{{Key: "year=2022/month=01/part-000.parquet", Rows: 42}}},
		InputRows: 42,
	}
	if err := up.PutJSON(context.Background(), "daily_greeks_v2/_manifest/2022.json", rep); err != nil {
		t.Fatal(err)
	}

	var called bool
	cfg.rebuildYear = func(ctx context.Context, o rebuild.YearOptions) (*rebuild.YearReport, error) {
		called = true
		return &rebuild.YearReport{}, nil
	}

	got := runYear(context.Background(), 2022, cfg)
	if got.err != nil {
		t.Fatalf("unexpected error: %v", got.err)
	}
	if called {
		t.Fatal("recomputed a year that was already published")
	}
	if !got.published {
		t.Fatal("year was not reported as already published")
	}
	if got.rep == nil || got.rep.Manifest.Rows != 42 {
		t.Errorf("skipped year did not report the existing manifest's totals: %+v", got.rep)
	}
	if len(*deleted) != 0 {
		t.Errorf("skipping a published year touched the destination: deleted %v", *deleted)
	}
	s := publishedSummary(got.rep)
	if s["status"] != "already_published" {
		t.Errorf("summary status is %v, want already_published", s["status"])
	}
}

// The ordinary path: an existing checkpoint is loaded and handed to Year, the
// manifest is published on success, and only then is the checkpoint retired.
func TestRunYearResumesThenPublishesAndRetiresTheCheckpoint(t *testing.T) {
	up := newFakeUploader()
	cfg, deleted := testConfig(t, up)

	saved := rebuild.Checkpoint{
		Year: 2022, InputRowsDone: 7, Rows: 7,
		NextPart: map[int]int{1: 1},
		Parts:    []writer.Part{{Key: "year=2022/month=01/part-000.parquet", Rows: 7}},
	}
	if err := up.PutJSON(context.Background(), "daily_greeks_v2/_checkpoint/2022.json", saved); err != nil {
		t.Fatal(err)
	}

	var seen *rebuild.Checkpoint
	cfg.rebuildYear = func(ctx context.Context, o rebuild.YearOptions) (*rebuild.YearReport, error) {
		seen = o.Checkpoint
		return &rebuild.YearReport{
			Manifest:  writer.Manifest{Year: 2022, Rows: 9, Parts: saved.Parts},
			InputRows: 9,
		}, nil
	}

	got := runYear(context.Background(), 2022, cfg)
	if got.err != nil {
		t.Fatalf("unexpected error: %v", got.err)
	}
	if seen == nil || seen.InputRowsDone != 7 {
		t.Fatalf("the saved checkpoint was not handed to the rebuild: %+v", seen)
	}
	var published rebuild.YearReport
	up.get(t, "daily_greeks_v2/_manifest/2022.json", &published)
	if published.Manifest.Rows != 9 {
		t.Errorf("published manifest has %d rows, want 9", published.Manifest.Rows)
	}
	if len(*deleted) != 1 || !strings.HasSuffix((*deleted)[0], "_checkpoint/2022.json") {
		t.Errorf("checkpoint was not retired after publication: deleted %v", *deleted)
	}
}

// A year whose manifest has already published successfully has succeeded,
// full stop: a checkpoint delete that fails afterward is cleanup that did
// not land, not a reason to report the year as failed. The leftover
// checkpoint is harmless -- the next run finds the manifest first and skips
// the year -- but the failure must still reach an operator rather than
// vanish, so it is expected as a warning alongside the success.
func TestRunYearReportsSuccessWhenCheckpointDeleteFailsAfterManifestPublishes(t *testing.T) {
	up := newFakeUploader()
	cfg, _ := testConfig(t, up)
	deleteErr := fmt.Errorf("simulated delete failure")
	cfg.deleteKey = func(ctx context.Context, key string) error {
		return deleteErr
	}

	cfg.rebuildYear = func(ctx context.Context, o rebuild.YearOptions) (*rebuild.YearReport, error) {
		return &rebuild.YearReport{
			Manifest:  writer.Manifest{Year: 2022, Rows: 9, Parts: []writer.Part{{Key: "year=2022/month=01/part-000.parquet", Rows: 9}}},
			InputRows: 9,
		}, nil
	}

	got := runYear(context.Background(), 2022, cfg)
	if got.err != nil {
		t.Fatalf("a failed checkpoint delete was promoted into a year failure: %v", got.err)
	}
	if got.interrupted {
		t.Fatal("a failed checkpoint delete must not report the year as interrupted")
	}
	if got.rep == nil || got.rep.Manifest.Rows != 9 {
		t.Fatalf("year did not report success with its published manifest: %+v", got.rep)
	}
	if !up.has("daily_greeks_v2/_manifest/2022.json") {
		t.Error("manifest was not published")
	}
	if got.warn == nil {
		t.Error("the failed checkpoint delete must still be reported, not silently dropped")
	}
}

// publishContext must not inherit the run's cancellation: it is the context
// the final checkpoint is written on, at the one moment the run's context is
// guaranteed to be cancelled. It must still be bounded, so a hung call cannot
// hold shutdown open past the two-minute notice window.
func TestPublishContextIsNotCancelledByTheRunContext(t *testing.T) {
	runCtx, cancel := context.WithCancel(context.Background())
	cancel()
	<-runCtx.Done()

	pctx, pcancel := publishContext()
	defer pcancel()
	if err := pctx.Err(); err != nil {
		t.Fatalf("publication context is already dead: %v", err)
	}
	if _, ok := pctx.Deadline(); !ok {
		t.Error("publication context has no deadline; a hung call would stall shutdown for ever")
	}
}
