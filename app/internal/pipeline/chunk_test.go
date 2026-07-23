package pipeline

import (
	"io"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/vadimpan4uk/anagram-counter/internal/tokenize"
)

// tokensOf reads every word from a byte range [start,end) of a file the way a
// worker does: seek to start, limit to the range, tokenize.
func tokensOf(t *testing.T, path string, s span) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if s.start > 0 {
		if _, err := f.Seek(s.start, 0); err != nil {
			t.Fatal(err)
		}
	}
	tk := tokenize.New(io.LimitReader(f, s.end-s.start))
	var out []string
	for {
		w, ok := tk.Next()
		if !ok {
			break
		}
		out = append(out, w)
	}
	return out
}

func TestNextBoundaryLandsAfterSeparator(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "b.txt", "abcd efgh ijkl")
	f, _ := os.Open(p)
	defer f.Close()
	// from=6 is inside "efgh" (a=0..3, space=4, e=5,f=6...). The next separator
	// is the space at index 9, so the boundary is index 10 (start of "ijkl").
	if got := nextBoundary(f, 6, 14); got != 10 {
		t.Fatalf("nextBoundary = %d, want 10", got)
	}
	// A range starting at 10 must begin exactly at "ijkl".
	if got := tokensOf(t, p, span{10, 14}); len(got) != 1 || got[0] != "ijkl" {
		t.Fatalf("tokens from boundary = %v, want [ijkl]", got)
	}
}

func TestNextBoundaryNoSeparatorReturnsSize(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "solid.txt", "abcdefgh") // one long word, no separator
	f, _ := os.Open(p)
	defer f.Close()
	if got := nextBoundary(f, 2, 8); got != 8 {
		t.Fatalf("nextBoundary with no separator = %d, want 8 (size)", got)
	}
}

// The core guarantee: for ANY chunk size, concatenating the tokens of the planned
// spans equals the tokens of the whole file — no word lost, split, or duplicated.
func TestPlanSpansPreservesAllWords(t *testing.T) {
	dir := t.TempDir()
	// Mixed ASCII + multibyte runes, varied word/separator lengths, so tiny chunk
	// sizes force boundaries to fall inside words and inside multibyte sequences.
	content := "Listen silent café Ärger dog god 12 21 straße naïve listen SILENT below elbow thing night"
	p := writeFile(t, dir, "mix.txt", content)
	size := int64(len(content))

	whole := tokensOf(t, p, span{0, size})
	if len(whole) == 0 {
		t.Fatal("expected some words")
	}

	for _, cs := range []int64{1, 2, 3, 5, 7, 8, 13, 16, 32, 1000} {
		spans := planSpans(osOpen, Job{Path: p, Size: size}, cs)
		var got []string
		var prevEnd int64
		for i, s := range spans {
			// spans must tile the file with no gaps or overlaps.
			if s.start != prevEnd {
				t.Fatalf("chunk=%d gap/overlap at span %d: start=%d prevEnd=%d", cs, i, s.start, prevEnd)
			}
			prevEnd = s.end
			got = append(got, tokensOf(t, p, s)...)
		}
		if prevEnd != size {
			t.Fatalf("chunk=%d spans end at %d, want %d", cs, prevEnd, size)
		}
		if !sameMultiset(got, whole) {
			t.Fatalf("chunk=%d tokens differ from whole-file read\n got=%v\nwant=%v", cs, got, whole)
		}
	}
}

func TestPlanSpansWordLongerThanChunk(t *testing.T) {
	dir := t.TempDir()
	huge := strings.Repeat("x", 5000)
	content := "a " + huge + " b" // a 5000-byte word with chunkSize 64
	p := writeFile(t, dir, "huge.txt", content)
	size := int64(len(content))

	spans := planSpans(osOpen, Job{Path: p, Size: size}, 64)
	var got []string
	for _, s := range spans {
		got = append(got, tokensOf(t, p, s)...)
	}
	if !sameMultiset(got, []string{"a", huge, "b"}) {
		t.Fatalf("huge-word tokens = %d tokens, want [a <5000x> b]", len(got))
	}
}

func TestPlanSpansSplitsOnUnicodeSeparators(t *testing.T) {
	dir := t.TempDir()
	// Words separated ONLY by non-ASCII separators: em dash (U+2014, 3 bytes) and
	// non-breaking space (U+00A0, 2 bytes). An ASCII-only boundary search would
	// find no separator and collapse the file into a single chunk; the rune-aware
	// search must split it AND preserve every word.
	words := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta", "iota", "kappa"}
	content := ""
	for i, w := range words {
		if i > 0 {
			if i%2 == 0 {
				content += "—" // em dash
			} else {
				content += " " // non-breaking space
			}
		}
		content += w
	}
	p := writeFile(t, dir, "uni.txt", content)
	size := int64(len(content))

	spans := planSpans(osOpen, Job{Path: p, Size: size}, 16)
	if len(spans) < 2 {
		t.Fatalf("expected the rune-aware boundary search to split into >1 chunk, got %d", len(spans))
	}
	var got []string
	for _, s := range spans {
		got = append(got, tokensOf(t, p, s)...)
	}
	if !sameMultiset(got, words) {
		t.Fatalf("unicode-separated tokens = %v, want %v", got, words)
	}
}

func TestPlanSpansSingleWhenSmall(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "s.txt", "listen silent")
	spans := planSpans(osOpen, Job{Path: p, Size: 13}, 1024)
	if len(spans) != 1 || spans[0] != (span{0, 13}) {
		t.Fatalf("small file spans = %v, want one [0,13)", spans)
	}
}

func sameMultiset(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	ac := append([]string(nil), a...)
	bc := append([]string(nil), b...)
	sort.Strings(ac)
	sort.Strings(bc)
	for i := range ac {
		if ac[i] != bc[i] {
			return false
		}
	}
	return true
}
