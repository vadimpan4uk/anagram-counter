package pipeline

import "io"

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

// isASCIIAlnum reports whether b is an ASCII letter or digit. A byte failing
// this test that is also < 0x80 is an ASCII separator — and crucially cannot be
// a UTF-8 continuation byte (those are >= 0x80), so it is always a safe rune
// boundary as well as a word boundary.
func isASCIIAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// nextBoundary returns the offset just past the first ASCII separator byte at or
// after `from`, or `size` if none is found before EOF. Splitting a file only at
// such offsets guarantees no word straddles a boundary: the byte before the
// boundary is a separator, so the words on either side are complete and belong
// unambiguously to one chunk each.
func nextBoundary(ra io.ReaderAt, from, size int64) int64 {
	if from >= size {
		return size
	}
	buf := make([]byte, 64*1024)
	pos := from
	for pos < size {
		n, err := ra.ReadAt(buf, pos)
		for i := 0; i < n; i++ {
			if b := buf[i]; b < 0x80 && !isASCIIAlnum(b) {
				return pos + int64(i) + 1
			}
		}
		pos += int64(n)
		if err != nil { // io.EOF or a read error: stop searching
			break
		}
	}
	return size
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
	defer rc.Close()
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
