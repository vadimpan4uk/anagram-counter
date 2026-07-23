package progress

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestGroupsApproxSumsWorkers(t *testing.T) {
	c := NewCounters(3)
	c.SetGroupSize(0, 10)
	c.SetGroupSize(1, 5)
	c.SetGroupSize(2, 7)
	if got := c.GroupsApprox(); got != 22 {
		t.Fatalf("GroupsApprox = %d, want 22", got)
	}
	c.SetGroupSize(1, 6) // overwrite, not add
	if got := c.GroupsApprox(); got != 23 {
		t.Fatalf("GroupsApprox = %d, want 23", got)
	}
}

func TestSampleHeapMonotonic(t *testing.T) {
	c := NewCounters(1)
	c.SampleHeap()
	first := c.PeakHeap.Load()
	if first == 0 {
		t.Fatal("expected non-zero heap sample")
	}
	c.SampleHeap()
	if c.PeakHeap.Load() < first {
		t.Fatal("PeakHeap must never decrease")
	}
}

func TestLineContainsFields(t *testing.T) {
	c := NewCounters(1)
	c.FilesDone.Store(2)
	c.FilesTotal.Store(4)
	c.Words.Store(100)
	c.Errors.Store(1)
	c.SetGroupSize(0, 9)
	line := NewReporter(c, time.Second, time.Now(), &strings.Builder{}).Line(3 * time.Second)
	for _, want := range []string{"files 2/4", "words 100", "groups", "9", "errors 1"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q missing %q", line, want)
		}
	}
}

func TestReporterRunStopsOnCtx(t *testing.T) {
	c := NewCounters(1)
	var b strings.Builder
	r := NewReporter(c, time.Millisecond, time.Now(), &b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after ctx cancel")
	}
}
