// Package progress is the single source of truth both UIs render from:
// the TUI and the headless JSON emitter consume the same Snapshot.
package progress

import (
	"sync"
	"time"
)

type Step struct {
	Name    string
	Seconds float64
}

type Snapshot struct {
	TS          string  `json:"ts"`
	Phase       string  `json:"phase"`
	Pct         float64 `json:"pct"`
	RowsDone    int64   `json:"rows_done"`
	RowsTotal   int64   `json:"rows_total_est"`
	RowsPerSec  float64 `json:"rows_per_sec"`
	BytesPerSec float64 `json:"bytes_per_sec"`
	ETASec      float64 `json:"eta_sec"`
	Shard       int     `json:"shard"`
	ShardsTotal int     `json:"shards_total"`
}

type Tracker struct {
	now func() time.Time

	mu          sync.Mutex
	phase       string
	start       time.Time
	rowsDone    int64
	rowsTotal   int64
	bytesDone   int64
	shard       int
	shardsTotal int
	steps       []Step
}

func NewTracker(now func() time.Time) *Tracker {
	return &Tracker{now: now, start: now()}
}

func (t *Tracker) SetPhase(name string) { t.mu.Lock(); t.phase = name; t.mu.Unlock() }

func (t *Tracker) SetTotalRows(n int64) { t.mu.Lock(); t.rowsTotal = n; t.mu.Unlock() }

// ResetRows zeroes the row counter and the rate clock: each phase reports
// its own progress against its own denominator.
func (t *Tracker) ResetRows() {
	t.mu.Lock()
	t.rowsDone = 0
	t.bytesDone = 0
	t.start = t.now()
	t.mu.Unlock()
}

func (t *Tracker) AddRows(n int64) { t.mu.Lock(); t.rowsDone += n; t.mu.Unlock() }

func (t *Tracker) AddBytes(n int64) { t.mu.Lock(); t.bytesDone += n; t.mu.Unlock() }

func (t *Tracker) SetShards(done, total int) {
	t.mu.Lock()
	t.shard, t.shardsTotal = done, total
	t.mu.Unlock()
}

func (t *Tracker) StartStep(name string) func() {
	begin := t.now()
	return func() {
		secs := t.now().Sub(begin).Seconds()
		t.mu.Lock()
		t.steps = append(t.steps, Step{Name: name, Seconds: secs})
		t.mu.Unlock()
	}
}

func (t *Tracker) Steps() []Step {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Step, len(t.steps))
	copy(out, t.steps)
	return out
}

func (t *Tracker) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	nowT := t.now()
	elapsed := nowT.Sub(t.start).Seconds()
	s := Snapshot{
		TS: nowT.UTC().Format(time.RFC3339), Phase: t.phase,
		RowsDone: t.rowsDone, RowsTotal: t.rowsTotal,
		Shard: t.shard, ShardsTotal: t.shardsTotal,
	}
	if elapsed > 0 {
		s.RowsPerSec = float64(t.rowsDone) / elapsed
		s.BytesPerSec = float64(t.bytesDone) / elapsed
	}
	if t.rowsTotal > 0 {
		s.Pct = 100 * float64(t.rowsDone) / float64(t.rowsTotal)
		if s.RowsPerSec > 0 {
			s.ETASec = float64(t.rowsTotal-t.rowsDone) / s.RowsPerSec
		}
	}
	return s
}
