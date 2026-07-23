package anagram

import "testing"

func reverseRunes(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// FuzzCanonical checks the invariants that define a canonical anagram key:
// it never panics (even on invalid UTF-8), its output is sorted, it is
// idempotent, and it is invariant under any permutation of the input runes.
func FuzzCanonical(f *testing.F) {
	for _, s := range []string{"", "a", "Listen", "silent", "12 21", "Ärger", "AaBb", "\xff\xfe\x80"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, w string) {
		got := Canonical(w)

		// Output runes are in non-decreasing code-point order.
		runes := []rune(got)
		for i := 1; i < len(runes); i++ {
			if runes[i-1] > runes[i] {
				t.Fatalf("Canonical(%q)=%q is not sorted", w, got)
			}
		}

		// Idempotent: canonicalizing an already-canonical key is a no-op.
		if again := Canonical(got); again != got {
			t.Fatalf("not idempotent: Canonical(%q)=%q, Canonical(that)=%q", w, got, again)
		}

		// Permutation-invariant: reversing the runes (a permutation) must not
		// change the key — this is the property that makes anagrams collide.
		if rev := Canonical(reverseRunes(w)); rev != got {
			t.Fatalf("not permutation-invariant: Canonical(%q)=%q, Canonical(reverse)=%q", w, got, rev)
		}
	})
}
