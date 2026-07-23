package tokenize

import (
	"errors"
	"strings"
	"testing"
)

func collect(t *testing.T, in string) []string {
	t.Helper()
	tk := New(strings.NewReader(in))
	var out []string
	for {
		w, ok := tk.Next()
		if !ok {
			break
		}
		out = append(out, w)
	}
	if err := tk.Err(); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNext(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"empty", "", nil},
		{"only separators", "  ,.;\n\t ", nil},
		{"simple", "listen silent", []string{"listen", "silent"}},
		{"punctuation", "a,b.c!d", []string{"a", "b", "c", "d"}},
		{"leading/trailing seps", "  hello  ", []string{"hello"}},
		{"digits", "12 21", []string{"12", "21"}},
		{"unicode", "café Ärger", []string{"café", "Ärger"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := collect(t, c.in); !eq(got, c.want) {
				t.Fatalf("Next tokens = %v, want %v", got, c.want)
			}
		})
	}
}

func TestNextInvalidUTF8(t *testing.T) {
	// 0xff and 0xfe are invalid UTF-8; ReadRune decodes each to RuneError,
	// which is neither a letter nor a digit and so acts as a separator.
	got := collect(t, "ab\xffcd\xfe\xffef")
	if !eq(got, []string{"ab", "cd", "ef"}) {
		t.Fatalf("invalid-UTF-8 tokens = %v, want [ab cd ef]", got)
	}
}

func TestNextHugeToken(t *testing.T) {
	huge := strings.Repeat("x", 200000) // far larger than any read buffer
	got := collect(t, "a "+huge+" b")
	if !eq(got, []string{"a", huge, "b"}) {
		t.Fatalf("huge token not reassembled (got %d tokens)", len(got))
	}
}

type errReader struct{ n int }

func (e *errReader) Read(p []byte) (int, error) {
	if e.n == 0 {
		e.n = 1
		copy(p, []byte("ab"))
		return 2, nil
	}
	return 0, errors.New("boom")
}

func TestErrIsReported(t *testing.T) {
	tk := New(&errReader{})
	for {
		if _, ok := tk.Next(); !ok {
			break
		}
	}
	if tk.Err() == nil {
		t.Fatal("expected read error to be reported")
	}
}

func BenchmarkNext(b *testing.B) {
	text := strings.Repeat("listen silent, hello world! 12 21. ", 1000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tk := New(strings.NewReader(text))
		for {
			if _, ok := tk.Next(); !ok {
				break
			}
		}
	}
}
