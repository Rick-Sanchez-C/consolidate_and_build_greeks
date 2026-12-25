// Package ui renders progress: JSON lines for headless AWS runs, a
// bubbletea dashboard for interactive terminals. Both read the same
// progress.Tracker.
package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
)

func RenderJSON(s progress.Snapshot) string {
	b, err := json.Marshal(s)
	if err != nil { // Snapshot is a flat struct; cannot happen
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(b)
}

// RunHeadless prints one snapshot line every interval until ctx is done,
// then a final one. Blocks; run it in a goroutine.
func RunHeadless(ctx context.Context, w io.Writer, t *progress.Tracker, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(w, RenderJSON(t.Snapshot()))
			return
		case <-tick.C:
			fmt.Fprintln(w, RenderJSON(t.Snapshot()))
		}
	}
}
