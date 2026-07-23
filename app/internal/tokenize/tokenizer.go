// Package tokenize streams words (maximal runs of Unicode letters/digits)
// from an io.Reader with constant memory beyond the current token.
package tokenize

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"unicode"
)

// readBufferSize is the tokenizer's bufio read-ahead window.
const readBufferSize = 64 * 1024

// Tokenizer emits words from a reader. It is not safe for concurrent use.
type Tokenizer struct {
	br  *bufio.Reader
	buf strings.Builder
	err error
}

// New wraps r in a Tokenizer.
func New(r io.Reader) *Tokenizer {
	return &Tokenizer{br: bufio.NewReaderSize(r, readBufferSize)}
}

// Next returns the next word and true, or "" and false at end of input.
// Words are maximal runs of unicode.IsLetter or unicode.IsDigit; every other
// rune (and any invalid UTF-8 byte, decoded as RuneError) is a separator.
func (t *Tokenizer) Next() (string, bool) {
	t.buf.Reset()
	for {
		r, _, err := t.br.ReadRune()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.err = err
			}
			if t.buf.Len() > 0 {
				return t.buf.String(), true
			}
			return "", false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			t.buf.WriteRune(r)
		} else if t.buf.Len() > 0 {
			return t.buf.String(), true
		}
	}
}

// Err returns the first non-EOF read error encountered, or nil.
func (t *Tokenizer) Err() error { return t.err }
