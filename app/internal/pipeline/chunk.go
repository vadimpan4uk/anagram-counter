package pipeline

import (
	"bufio"
	"io"
	"unicode"
	"unicode/utf8"
)

// boundaryScanBufSize is the read-ahead window used while scanning for the next
// separator during chunk planning.
const boundaryScanBufSize = 64 * 1024

// Job is a discovered input file and its size (captured during discovery so
// chunk planning needs no extra stat).
type Job struct {
	Path string
	Size int64
}

// span is a half-open byte range [start, end) within a file.
type span struct {
	start, end int64
}

// isWordRune matches the tokenizer's definition of a word character. Its
// negation is a separator — the only place a chunk boundary may fall.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// nextBoundary returns the offset just past the first separator rune at or after
// `from`, or `size` if none is found before EOF. Splitting a file only at such
// offsets guarantees no word straddles a boundary: the rune before the boundary
// is a separator, so the words on either side are complete and belong
// unambiguously to one chunk each.
//
// The search is rune-aware (not ASCII-only), so text separated only by non-ASCII
// characters — an em dash, a non-breaking space — still splits into real chunks
// instead of degenerating to one. Because `from` may land mid-rune, we first
// resync to a rune boundary by skipping UTF-8 continuation bytes (0x80–0xBF),
// which is safe since a continuation byte can never begin a rune.
func nextBoundary(ra io.ReaderAt, from, size int64) int64 {
	if from >= size {
		return size
	}
	br := bufio.NewReaderSize(io.NewSectionReader(ra, from, size-from), boundaryScanBufSize)
	offset := from

	// Resync: advance past any UTF-8 continuation bytes to the next rune start.
	for {
		b, err := br.ReadByte()
		if err != nil {
			return size
		}
		if utf8.RuneStart(b) { // first byte of a rune (ASCII or a leading byte)
			_ = br.UnreadByte()
			break
		}
		offset++ // skipped a stray continuation byte
	}

	// The boundary is just past the first separator rune. Invalid UTF-8 decodes
	// to RuneError, which is not a word rune, so it acts as a separator too.
	for {
		r, sz, err := br.ReadRune()
		if err != nil {
			return size
		}
		offset += int64(sz)
		if !isWordRune(r) {
			return offset
		}
	}
}

// planSpans divides a file into byte ranges of about chunkSize bytes, each
// boundary snapped forward to a word separator via nextBoundary. A word longer
// than chunkSize simply yields one larger span (boundaries never split it), so
// the "no maximum token size" guarantee is preserved.
//
// Falls back to a single whole-file span when chunking is disabled
// (chunkSize <= 0), the file already fits in one chunk, or the handle is not
// randomly addressable (opening it failed, or it is a non-ReaderAt reader).
func planSpans(open OpenFunc, j Job, chunkSize int64) []span {
	if chunkSize <= 0 || j.Size <= chunkSize {
		return []span{{0, j.Size}}
	}
	rc, err := open(j.Path)
	if err != nil {
		return []span{{0, j.Size}} // processing will re-open and surface the error
	}
	defer func() { _ = rc.Close() }() // read handle: a close error is not actionable
	ra, ok := rc.(io.ReaderAt)
	if !ok {
		return []span{{0, j.Size}}
	}

	var spans []span
	start := int64(0)
	for start < j.Size {
		target := start + chunkSize
		end := j.Size
		if target < j.Size {
			end = nextBoundary(ra, target, j.Size)
		}
		spans = append(spans, span{start, end})
		start = end
	}
	return spans
}
