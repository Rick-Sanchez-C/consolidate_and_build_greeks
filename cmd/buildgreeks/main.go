// Command buildgreeks fills quote gaps and rebuilds implied volatility and
// greeks for one or more years of the daily options dataset.
//
// Output is durable as it is produced (spec section 5, revised 2026-09-12):
// each output part is uploaded to the destination as soon as the writer
// closes it and then deleted locally, a checkpoint is written periodically so
// a resumed run skips the compute it already paid for, and the manifest is
// written only once a year finishes, so it is safe to use as a reader's
// publication gate. A background watcher polls the instance metadata service
// for a Spot interruption notice and, on one, cancels every year in flight so
// each takes a final checkpoint and exits cleanly rather than being killed.
// Publication itself never rides on that cancellable context — see
// publishContext — because cancelling it is exactly what triggers the final
// checkpoint the run depends on.
//
// A resumed run is fired with the same year list it started with, so a year
// whose manifest already exists is skipped rather than recomputed, and a year
// with a checkpoint resumes from it.
//
// Exit codes: 0 success, 1 a real failure, 2 one or more years were
// interrupted (by a Spot notice or a cancelled run) with no real failure —
// distinct from both so a caller can tell "resume me" apart from "something
// is actually broken".
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/carry"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/publish"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/rebuild"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/s3io"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/ui"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/writer"
)

const defaultRegion = "eu-central-1"

// Exit codes. 0 (success) and 1 (failure) are Go's ordinary os.Exit
// conventions; exitInterrupted is this command's own and must stay distinct
// from both so a caller (or the user-data script that runs this on Spot
// capacity) can tell "the run was cut short cleanly, resume it" apart from
// "the run is actually broken".
const (
	exitFailure     = 1
	exitInterrupted = 2
)

// errRunInterrupted is returned by run when at least one year ended with
// rebuild.ErrInterrupted and no year failed for a real reason. main only
// needs to tell this apart from a nil error and from a real failure; the
// detail of which years were interrupted is in the JSON summary run already
// printed to stdout.
var errRunInterrupted = errors.New("buildgreeks: run interrupted; checkpoints were written, re-run to resume")

func main() {
	err := run()
	switch {
	case err == nil:
		return
	case errors.Is(err, errRunInterrupted):
		fmt.Fprintln(os.Stderr, "INTERRUPTED:", err)
		os.Exit(exitInterrupted)
	default:
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(exitFailure)
	}
}

func run() error {
	years := flag.String("years", "", "comma-separated years, 2022 or newer (required)")
	outRoot := flag.String("out", "./out", "output root; year=/month= partitions are created under it")
	outPrefix := flag.String("out-prefix", "daily_greeks_v2", "destination key prefix for uploaded parts, checkpoints and the manifest")
	mode := flag.String("mode", "", "cli|headless (default: cli when stdout is a TTY)")
	workers := flag.Int("workers", runtime.GOMAXPROCS(0), "contract workers per year")
	steps := flag.Int("steps", greeks.Steps, "binomial tree steps; 100 reproduces the vendor")
	vegaBump := flag.Float64("vega-bump", greeks.VegaBump, "central-difference step for vega")
	targetMB := flag.Int64("target-mb", 256, "output part size target in MB")
	rgRows := flag.Int("row-group-rows", 1_000_000, "rows per output row group")
	repriceEvery := flag.Int("reprice-every", 200, "reprice one row in every N; 0 disables")
	repriceTol := flag.Float64("reprice-tol", 1e-5, "reprice tolerance, relative to the mid: the residual must be under tol*max(1,mid). It is relative because the volatility fed back in is the float32 stored in the row, whose rounding error alone moves the price by vega*1.5e-8, which no fixed absolute tolerance survives on a high-priced underlying")
	checkpointRows := flag.Int64("checkpoint-rows", 40_000_000, "input rows consumed between checkpoints; a resumed run discards this many leading input rows rather than recomputing them")
	batchTarget := flag.Int("batch-target", 0, "rows accumulated in memory before cutting a flush at a contract boundary; 0 uses the production default (500000). Controls flush granularity: lower it to checkpoint more often and bound the compute an interruption can cost, at the price of smaller, more numerous parts; raise it to hold more rows in flight for fewer, larger parts")
	local := flag.String("local-in", "", "read inputs from this directory instead of S3")
	s3Bucket := flag.String("bucket", os.Getenv("S3_BUCKET"), "S3 bucket for inputs and published outputs (required unless --local-in is set, or set S3_BUCKET)")
	awsRegion := flag.String("region", defaultRegion, "AWS region of the S3 bucket")
	awsProfile := flag.String("aws-profile", "", "named AWS profile for the S3 client; empty uses the default credential chain (e.g. an instance role)")
	flag.Parse()

	if *years == "" {
		return fmt.Errorf("--years is required")
	}
	var list []int
	for _, s := range strings.Split(*years, ",") {
		y, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return fmt.Errorf("bad year %q: %w", s, err)
		}
		if y < 2022 {
			return fmt.Errorf("year %d is out of scope; the dataset starts in 2022", y)
		}
		list = append(list, y)
	}
	if *mode == "" {
		if st, _ := os.Stdout.Stat(); st != nil && st.Mode()&os.ModeCharDevice != 0 {
			*mode = "cli"
		} else {
			*mode = "headless"
		}
	}
	if *mode != "cli" && *mode != "headless" {
		return fmt.Errorf("--mode must be cli or headless, got %q", *mode)
	}
	if *workers < 1 {
		return fmt.Errorf("--workers must be at least 1, got %d", *workers)
	}

	// in reads input rows. uploader and deleteKey publish output (parts,
	// checkpoints, the manifest) to the run's destination. Off an instance
	// (--local-in) that destination is a directory rather than a bucket, so a
	// local smoke test exercises the whole upload/checkpoint/manifest path
	// without needing real AWS credentials.
	var in source.Opener
	var uploader publish.Uploader
	var deleteKey func(ctx context.Context, key string) error
	if *local != "" {
		in = source.NewLocalDir(*local)
		localRoot := *outRoot
		uploader = publish.NewLocalDir(localRoot)
		deleteKey = func(_ context.Context, key string) error {
			if err := os.Remove(filepath.Join(localRoot, filepath.FromSlash(key))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
	} else {
		if *s3Bucket == "" {
			return fmt.Errorf("--bucket (or S3_BUCKET) is required when --local-in is not set")
		}
		client, err := s3io.NewClient(context.Background(), *awsProfile, *awsRegion)
		if err != nil {
			return err
		}
		in = source.NewS3(client, *s3Bucket, "")
		uploader = publish.NewS3(client, *s3Bucket)
		deleteKey = func(ctx context.Context, key string) error {
			_, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(*s3Bucket), Key: aws.String(key)})
			return err
		}
	}

	tracker := progress.NewTracker(time.Now)
	tracker.SetPhase("rebuild")
	// ui.RunTUI (the bubbletea dashboard) is not wired here: it takes a
	// single completion channel carrying one pipeline.Result, but this
	// command runs several years concurrently with no single result to
	// report against that shape, so making it fit would mean reshaping a
	// frozen, already-reviewed package. Both cli and headless modes render
	// through the same headless JSON renderer instead, so an interactive
	// run is never mute.
	//
	// ctx drives the year loop, the progress renderer and the spot
	// interruption watcher below, and nothing else: cancelling it once, from
	// the watcher, a signal, or this function's own deferred cancel, is what
	// stops every year in flight.
	//
	// It is deliberately NOT the context publication runs on. Cancelling it
	// is precisely the moment every year closes its open parts, uploads them
	// and writes a final checkpoint, so handing that work a cancelled
	// context would make the whole interruption feature fail at the instant
	// it is needed — the SDK would reject every call, the run would report a
	// real failure instead of an interruption, and no checkpoint would
	// survive. Publication uses publishContext below instead.
	ctx, cancel := context.WithCancel(context.Background())
	progressDone := make(chan struct{})
	go func() { ui.RunHeadless(ctx, os.Stdout, tracker, 5*time.Second); close(progressDone) }()
	defer func() { cancel(); <-progressDone }()

	go watchSpotInterruption(ctx, cancel)

	// A SIGINT or SIGTERM takes the same path as a Spot notice: cancel ctx so
	// every year takes a final checkpoint and the run exits 2 rather than
	// being killed mid-year. This matters on the instance as well as on a
	// laptop, because the watchdog's `shutdown -h now` terminates this
	// process with SIGTERM.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case s := <-sigCh:
			log.Printf("received %v; checkpointing and stopping", s)
			cancel()
		case <-ctx.Done():
		}
	}()

	cfg := yearConfig{
		in: in, uploader: uploader, deleteKey: deleteKey,
		outRoot: *outRoot, outPrefix: *outPrefix, localIn: *local,
		steps: *steps, vegaBump: *vegaBump, workers: *workers,
		targetBytes: *targetMB << 20, rowGroupRows: *rgRows,
		repriceEvery: *repriceEvery, repriceTol: *repriceTol,
		checkpointRows: *checkpointRows, batchTarget: *batchTarget,
		onRows: tracker.AddRows, rebuildYear: rebuild.Year,
	}

	results := make([]outcome, len(list))
	var wg sync.WaitGroup
	for i, y := range list {
		wg.Add(1)
		go func(i, y int) {
			defer wg.Done()
			results[i] = runYear(ctx, y, cfg)
		}(i, y)
	}
	wg.Wait()

	var firstErr error
	var anyInterrupted bool
	summary := map[string]any{}
	for _, r := range results {
		switch {
		case r.err != nil:
			if firstErr == nil {
				firstErr = r.err
			}
		case r.interrupted:
			anyInterrupted = true
			summary[strconv.Itoa(r.year)] = map[string]string{"status": "interrupted"}
		case r.published:
			summary[strconv.Itoa(r.year)] = publishedSummary(r.rep)
		default:
			ys := yearSummary(r.rep)
			if r.warn != nil {
				// Surfaced for an operator to see, but deliberately not
				// folded into firstErr/anyInterrupted above: the year
				// itself succeeded.
				ys["warning"] = r.warn.Error()
			}
			summary[strconv.Itoa(r.year)] = ys
		}
	}
	b, _ := json.MarshalIndent(summary, "", "  ")
	fmt.Println(string(b))

	if firstErr != nil {
		return firstErr
	}
	if anyInterrupted {
		return errRunInterrupted
	}
	return nil
}

// publishTimeout bounds one publication call (an upload, a checkpoint write,
// a manifest write, a checkpoint delete). It has to be generous enough for a
// 256 MB part to finish inside the two-minute Spot notice window, and bounded
// so that a hung call cannot stall shutdown for ever and get the process
// killed with its checkpoint unwritten.
const publishTimeout = 60 * time.Second

// publishContext returns the context for a single publication call. It is
// rooted at context.Background(), never at the run's cancellable context, so
// that the cancellation which *triggers* the final checkpoint cannot also
// reject the writes that make it durable. The caller must always call the
// returned cancel func.
func publishContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), publishTimeout)
}

// outcome is what one year's goroutine reports back.
type outcome struct {
	year        int
	rep         *rebuild.YearReport
	interrupted bool
	// published is true when the year already had a manifest at the
	// destination when this run started, so it was skipped rather than
	// recomputed. rep then holds that existing manifest's report.
	published bool
	err       error
	// warn is a non-fatal problem that must reach an operator without
	// changing the year's outcome: today, only a failed checkpoint delete
	// after the manifest has already published successfully. The year is
	// still a success (rep is set, err is nil) — a leftover checkpoint is
	// harmless, since the next run finds the manifest first and skips the
	// year anyway.
	warn error
}

// yearConfig is everything runYear needs that does not vary per year. It is
// copied per goroutine and never mutated.
type yearConfig struct {
	in        source.Opener
	uploader  publish.Uploader
	deleteKey func(ctx context.Context, key string) error

	outRoot   string
	outPrefix string
	localIn   string

	steps          int
	vegaBump       float64
	workers        int
	targetBytes    int64
	rowGroupRows   int
	repriceEvery   int
	repriceTol     float64
	checkpointRows int64
	batchTarget    int

	onRows func(int64)

	// rebuildYear is rebuild.Year in production. It is a field so the
	// driver's own resume, skip and interruption handling can be tested
	// against a stub that reproduces Year's contract (fire OnPartClosed,
	// fire OnCheckpoint on cancellation, return ErrInterrupted) without
	// running a real year of pricing.
	rebuildYear func(context.Context, rebuild.YearOptions) (*rebuild.YearReport, error)
}

// runYear runs one year end to end: skip it if it is already published, run
// the carry pre-pass, resume from a checkpoint if there is one, rebuild, then
// publish the manifest and retire the checkpoint.
//
// ctx drives the rebuild and is what an interruption cancels. Every call that
// publishes something uses publishContext instead — see the comment there.
func runYear(ctx context.Context, y int, cfg yearConfig) outcome {
	outPrefix, outRoot := cfg.outPrefix, cfg.outRoot
	checkpointKey := fmt.Sprintf("%s/_checkpoint/%d.json", outPrefix, y)
	manifestKey := fmt.Sprintf("%s/_manifest/%d.json", outPrefix, y)

	// A year that already finished has a manifest and no checkpoint, because
	// publishing the manifest is what deletes the checkpoint. Looking only
	// for a checkpoint would therefore treat a finished year as a fresh one
	// and recompute it in full — the exact cost this whole mechanism exists
	// to avoid — and rewrite parts under a prefix a reader is already
	// entitled to trust. The documented resume is "fire the launch workflow
	// again with the same years" (README, spec section 6), so the year list
	// on a resumed run always names years that are already done; that is
	// handled here rather than by asking the operator to inspect anything.
	{
		pctx, pcancel := publishContext()
		var done rebuild.YearReport
		ok, err := cfg.uploader.GetJSON(pctx, manifestKey, &done)
		pcancel()
		if err != nil {
			return outcome{year: y, err: fmt.Errorf("read manifest for %d: %w", y, err)}
		}
		if ok {
			log.Printf("year %d is already published (%s exists); skipping it", y, manifestKey)
			return outcome{year: y, rep: &done, published: true}
		}
	}

	// The carry pre-pass reads the previous year's input directly, so
	// years never wait on each other (spec section 2.5).
	var carryMissing bool
	carryPath := filepath.Join(outRoot, "_carry", fmt.Sprintf("%d.parquet", y-1))
	if _, err := os.Stat(carryPath); os.IsNotExist(err) && y > 2022 {
		prevKey := fmt.Sprintf("daily_greeks/%d_final.parquet", y-1)
		if cfg.localIn != "" {
			prevKey = fmt.Sprintf("%d_final.parquet", y-1)
		}
		lastDay := lastDayOf(y - 1)
		_, rows, err := carry.Build(cfg.in, prevKey, lastDay)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// No previous year's input is available (e.g. this year is
			// being rebuilt standalone, without its predecessor in the
			// source). carry.Load already treats a missing carry file
			// as an empty carry, so skip writing one rather than
			// failing the year over data this run was never given.
			// Recorded on the report (CarryMissing) rather than only
			// here, so a production run against a prefix that should
			// hold the previous year cannot lose this silently.
			carryMissing = true
		case err != nil:
			return outcome{year: y, err: fmt.Errorf("carry pre-pass for %d: %w", y, err)}
		default:
			if err := os.MkdirAll(filepath.Dir(carryPath), 0o755); err != nil {
				return outcome{year: y, err: err}
			}
			if err := carry.Write(carryPath, rows); err != nil {
				return outcome{year: y, err: err}
			}
		}
	}
	key := fmt.Sprintf("daily_greeks/%d_final.parquet", y)
	if cfg.localIn != "" {
		key = fmt.Sprintf("%d_final.parquet", y)
	}

	// On start, a previously written checkpoint (if any) is loaded and
	// handed to Year so a resumed run discards the input rows it
	// already made durable rather than recomputing them.
	var checkpoint *rebuild.Checkpoint
	var cp rebuild.Checkpoint
	{
		pctx, pcancel := publishContext()
		ok, err := cfg.uploader.GetJSON(pctx, checkpointKey, &cp)
		pcancel()
		if err != nil {
			return outcome{year: y, err: fmt.Errorf("read checkpoint for %d: %w", y, err)}
		}
		if ok {
			checkpoint = &cp
		}
	}

	onPartClosed := func(p writer.Part, localPath string) error {
		pctx, pcancel := publishContext()
		defer pcancel()
		if err := cfg.uploader.Upload(pctx, fmt.Sprintf("%s/%s", outPrefix, p.Key), localPath); err != nil {
			return err
		}
		// The part is durable at the destination now, so the local
		// copy must go: this is what keeps disk usage bounded to the
		// current working set rather than the whole year's output,
		// which the next task relies on to size the instance's root
		// volume down.
		return os.Remove(localPath)
	}
	onCheckpoint := func(cp rebuild.Checkpoint) error {
		pctx, pcancel := publishContext()
		defer pcancel()
		return cfg.uploader.PutJSON(pctx, checkpointKey, cp)
	}

	rep, err := cfg.rebuildYear(ctx, rebuild.YearOptions{
		Year: y, In: cfg.in, InKey: key,
		CarryOpener: source.NewLocalDir(filepath.Join(outRoot, "_carry")),
		CarryKey:    fmt.Sprintf("%d.parquet", y-1),
		OutRoot:     outRoot,
		Steps:       cfg.steps, VegaBump: cfg.vegaBump,
		Workers: cfg.workers, TargetBytes: cfg.targetBytes,
		RowGroupRows: cfg.rowGroupRows, RepriceEvery: cfg.repriceEvery,
		RepriceTol:     cfg.repriceTol,
		Checkpoint:     checkpoint,
		CheckpointRows: cfg.checkpointRows,
		BatchTarget:    cfg.batchTarget,
		OnPartClosed:   onPartClosed,
		OnCheckpoint:   onCheckpoint,
		OnRows:         cfg.onRows,
		CarryMissing:   carryMissing,
	})
	if err != nil {
		if errors.Is(err, rebuild.ErrInterrupted) {
			// Not a failure: Year has already taken and persisted a
			// final checkpoint covering everything done so far. The
			// manifest must stay unwritten and the checkpoint must
			// stay in place, so the next run picks up exactly here.
			return outcome{year: y, interrupted: true}
		}
		return outcome{year: y, err: fmt.Errorf("year %d: %w", y, err)}
	}

	// The manifest is the publication gate (spec section 5): it is
	// written only here, once the year has actually succeeded, never
	// before. Only once it is written is the now-superseded
	// checkpoint removed.
	pctx, pcancel := publishContext()
	defer pcancel()
	if err := cfg.uploader.PutJSON(pctx, manifestKey, rep); err != nil {
		return outcome{year: y, err: fmt.Errorf("publish manifest for %d: %w", y, err)}
	}
	// The manifest is durable now, so the year has succeeded: deleting the
	// now-superseded checkpoint is cleanup, not part of the outcome. It gets
	// its own budget rather than the publish call's remainder, and its
	// failure is reported as a warning rather than promoted into a failed
	// year — a leftover checkpoint is harmless, because the next run finds
	// this manifest first and skips the year anyway.
	dctx, dcancel := publishContext()
	defer dcancel()
	var warn error
	if err := cfg.deleteKey(dctx, checkpointKey); err != nil {
		warn = fmt.Errorf("delete checkpoint for %d: %w", y, err)
	}
	return outcome{year: y, rep: rep, warn: warn}
}

// publishedSummary shapes the entry for a year this run skipped because it was
// already published. It reports only the year totals read back from the
// existing manifest: this invocation computed nothing for it, so there is no
// this_run leg to report, and saying "ok" would hide the fact that the year
// was not touched.
func publishedSummary(rep *rebuild.YearReport) map[string]any {
	m := map[string]any{
		"status": "already_published",
		"note":   "a manifest for this year already existed at the destination, so the year was skipped rather than recomputed; delete the manifest to force a rebuild",
	}
	if rep != nil {
		m["year_totals"] = map[string]any{
			"rows":          rep.Manifest.Rows,
			"parts":         len(rep.Manifest.Parts),
			"input_rows":    rep.InputRows,
			"carry_missing": rep.CarryMissing,
		}
	}
	return m
}

// yearSummary shapes one year's report for the printed summary so a reader
// under pressure — someone tailing a log after a resumed run — cannot
// mistake "this leg's numbers" for "the year's numbers".
//
// rep.Manifest and rep.InputRows already describe the whole year: Year seeds
// them from the checkpoint (if any) before adding this run's own work, and
// the row-count invariant it enforces ties InputRows to Manifest.Rows
// directly. rep.Stats, rep.Counts and the reprice figures do not: Checkpoint
// carries forward only Parts/Rows/NextPart/InputRowsDone, not those, so they
// cover only the rows this invocation itself computed. On a resumed year
// that is smaller — sometimes far smaller — than the year's true size, and
// printed without this split it reads as "the year only has this many rows",
// which is exactly the wrong conclusion (an operator could reasonably, and
// wrongly, re-run a year that has already finished).
func yearSummary(rep *rebuild.YearReport) map[string]any {
	return map[string]any{
		"status": "ok",
		// The whole year, regardless of how many legs it took to get here.
		"year_totals": map[string]any{
			"rows":          rep.Manifest.Rows,
			"parts":         len(rep.Manifest.Parts),
			"input_rows":    rep.InputRows,
			"carry_missing": rep.CarryMissing,
		},
		// Only what this invocation computed. Equal to the year totals for a
		// year that ran start to finish in one leg; smaller after a resume.
		"this_run": map[string]any{
			"note":            "covers only the rows this invocation itself processed, not the whole year; compare against year_totals above",
			"stats":           rep.Stats,
			"counts":          rep.Counts,
			"reprice_checked": rep.RepriceChecked,
			"reprice_worst":   rep.RepriceWorst,
		},
	}
}

// imdsBase is the instance metadata service endpoint (IMDSv2). It answers
// only from inside an EC2 instance; anywhere else (a laptop, CI, a container
// without the hop limit raised) it is simply unreachable, which is the
// expected, non-fatal case handled in checkSpotInterruption below.
const imdsBase = "http://169.254.169.254/latest"

// imdsTokenTTL is what this command asks IMDSv2 for on each token PUT, and
// imdsTokenRefreshBefore is how far ahead of that TTL's expiry a cached token
// is renewed rather than reused. A whole run polls every five seconds, so
// reusing one token across many polls (renewing only as it nears expiry,
// rather than on every single poll) is what keeps a twelve-hour run to a
// handful of token requests instead of thousands.
const (
	imdsTokenTTL           = 6 * time.Hour
	imdsTokenRefreshBefore = 1 * time.Minute
)

// imdsToken is the cached IMDSv2 session token, held for the life of one
// watchSpotInterruption goroutine. It is only ever touched from that single
// goroutine's sequential poll loop, so it needs no locking.
type imdsToken struct {
	value  string
	expiry time.Time
}

func (t *imdsToken) valid() bool {
	return t.value != "" && time.Now().Before(t.expiry.Add(-imdsTokenRefreshBefore))
}

// watchSpotInterruption polls the instance metadata service every five
// seconds for the Spot two-minute interruption notice and, on one, cancels
// ctx so every year in flight takes its final checkpoint and stops cleanly.
//
// Any error checking the notice — including the ordinary case of not running
// on an instance at all, where the service is simply unreachable, and
// including a failure to refresh the cached token — must never be treated as
// fatal and must never cancel the run: a failure to ask the question is not
// an answer of "yes". It is logged once, so an off-instance run does not spam
// its output every five seconds for the whole run, and polling continues
// regardless.
func watchSpotInterruption(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var tok imdsToken
	var loggedErr bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		interrupted, err := checkSpotInterruption(ctx, &tok)
		if err != nil {
			if !loggedErr {
				log.Printf("spot interruption watcher: %v; treating as no notice and continuing to poll", err)
				loggedErr = true
			}
			continue
		}
		if interrupted {
			log.Println("spot interruption notice received; checkpointing and stopping")
			cancel()
			return
		}
	}
}

// checkSpotInterruption makes one IMDSv2 round trip: reuse tok if it is still
// good for a while yet, otherwise PUT for a fresh one, then GET for the
// interruption notice using it. A 200 on the GET means a notice is pending; a
// 404 means none yet, which is not an error.
func checkSpotInterruption(ctx context.Context, tok *imdsToken) (bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	if !tok.valid() {
		if err := refreshIMDSToken(reqCtx, tok); err != nil {
			return false, err
		}
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, imdsBase+"/meta-data/spot/instance-action", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("X-aws-ec2-metadata-token", tok.value)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		// The cached token was rejected (expired early, instance rebooted its
		// metadata service, etc.). Drop it so the next poll fetches a fresh
		// one instead of retrying the same rejected value forever.
		tok.value = ""
		return false, fmt.Errorf("imds spot notice: status %d (token rejected)", resp.StatusCode)
	default:
		return false, fmt.Errorf("imds spot notice: status %d", resp.StatusCode)
	}
}

// refreshIMDSToken PUTs for a new IMDSv2 session token and caches it in tok.
// A failure here leaves tok unchanged and is reported to the caller as an
// ordinary error, which checkSpotInterruption and watchSpotInterruption both
// already treat as "no notice", never as grounds to cancel the run.
func refreshIMDSToken(ctx context.Context, tok *imdsToken) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, imdsBase+"/api/token", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", strconv.Itoa(int(imdsTokenTTL.Seconds())))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("imds token request: status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	tok.value = string(b)
	tok.expiry = time.Now().Add(imdsTokenTTL)
	return nil
}

func lastDayOf(year int) int32 {
	return int32(time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}
