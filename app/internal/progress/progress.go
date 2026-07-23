// Package progress holds shared atomic counters and a ticker-driven reporter.
package progress

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"sync/atomic"
	"time"
)

// Counters is the shared, lock-free progress state.
type Counters struct {
	FilesDone  atomic.Int64
	FilesTotal atomic.Int64
	Words      atomic.Int64
	Errors     atomic.Int64
	PeakHeap   atomic.Uint64 // peak runtime HeapAlloc observed, bytes

	// groupSizes[i] is worker i's current local map size. The reporter sums
	// them for an APPROXIMATE (upper-bound) group count; the exact count is
	// known only after the final merge.
	groupSizes []atomic.Int64
}

// NewCounters allocates counters for the given number of workers.
func NewCounters(workers int) *Counters {
	if workers < 1 {
		workers = 1
	}
	return &Counters{groupSizes: make([]atomic.Int64, workers)}
}

// SetGroupSize records worker's current local map size (overwrite, not add).
func (c *Counters) SetGroupSize(worker, n int) {
	if worker >= 0 && worker < len(c.groupSizes) {
		c.groupSizes[worker].Store(int64(n))
	}
}

// GroupsApprox is the summed per-worker local map size (upper bound).
func (c *Counters) GroupsApprox() int64 {
	var sum int64
	for i := range c.groupSizes {
		sum += c.groupSizes[i].Load()
	}
	return sum
}

// SampleHeap reads current heap usage and raises PeakHeap if larger.
func (c *Counters) SampleHeap() {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	for {
		old := c.PeakHeap.Load()
		if m.HeapAlloc <= old {
			return
		}
		if c.PeakHeap.CompareAndSwap(old, m.HeapAlloc) {
			return
		}
	}
}

// Reporter prints a progress line every interval until its context is done.
type Reporter struct {
	c        *Counters
	interval time.Duration
	start    time.Time
	w        io.Writer
}

// NewReporter builds a reporter writing to w.
func NewReporter(c *Counters, interval time.Duration, start time.Time, w io.Writer) *Reporter {
	return &Reporter{c: c, interval: interval, start: start, w: w}
}

// Line renders a single progress line for the given elapsed duration.
func (r *Reporter) Line(elapsed time.Duration) string {
	return fmt.Sprintf("files %d/%d | words %d | groups ~%d | errors %d | elapsed %s",
		r.c.FilesDone.Load(), r.c.FilesTotal.Load(), r.c.Words.Load(),
		r.c.GroupsApprox(), r.c.Errors.Load(), elapsed.Round(time.Millisecond))
}

// Run samples heap and prints a line each interval until ctx is cancelled.
func (r *Reporter) Run(ctx context.Context) {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.c.SampleHeap()
			fmt.Fprintln(r.w, r.Line(time.Since(r.start)))
		}
	}
}
