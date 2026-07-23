package tokenize

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"unicode"
)

func drain(t *testing.T, r io.Reader) []string {
	t.Helper()
	tk := New(r)
	var out []string
	for {
		w, ok := tk.Next()
		if !ok {
			break
		}
		out = append(out, w)
	}
	if err := tk.Err(); err != nil {
		t.Fatalf("unexpected reader error: %v", err)
	}
	return out
}

// FuzzTokenizer checks the tokenizer's invariants on arbitrary input (including
// invalid UTF-8): it never panics, every token is a non-empty run of word runes,
// the token stream is independent of how the reader chunks its bytes, and
// re-tokenizing the space-joined tokens is a fixed point.
func FuzzTokenizer(f *testing.F) {
	for _, s := range []string{"", "listen silent", "a,b.c!d", "  hi  ", "café Ärger 12", "\xff\xfe bad \x80 utf8", strings.Repeat("x", 100000)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		toks := drain(t, strings.NewReader(s))

		// Every token is non-empty and contains only word runes.
		for _, tok := range toks {
			if tok == "" {
				t.Fatalf("empty token from %q", s)
			}
			for _, r := range tok {
				if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
					t.Fatalf("token %q from %q contains non-word rune %q", tok, s, r)
				}
			}
		}

		// Read-chunk independence: feeding one byte per Read must yield the same
		// tokens (guards the bufio/ReadRune handling of runes split across reads).
		if oneByte := drain(t, iotest.OneByteReader(strings.NewReader(s))); !eq(toks, oneByte) {
			t.Fatalf("token stream depends on read chunking:\n whole=%v\n 1-byte=%v", toks, oneByte)
		}

		// Fixed point: the tokens joined by a separator re-tokenize to themselves.
		if again := drain(t, strings.NewReader(strings.Join(toks, " "))); !eq(toks, again) {
			t.Fatalf("not a fixed point:\n first=%v\n again=%v", toks, again)
		}
	})
}
