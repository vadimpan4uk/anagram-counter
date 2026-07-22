package anagram

import "testing"

func TestCanonical(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"single", "a", "a"},
		{"case insensitive listen/silent", "Listen", "eilnst"},
		{"silent equals listen", "Silent", "eilnst"},
		{"digits", "21", "12"},
		{"mixed alnum", "A1a", "1aa"},
		{"unicode letters", "Ärger", "egrrä"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Canonical(c.in); got != c.want {
				t.Fatalf("Canonical(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestCanonicalEqualForAnagrams(t *testing.T) {
	if Canonical("Listen") != Canonical("siLENt") {
		t.Fatal("anagrams must share a canonical key")
	}
}

func BenchmarkCanonical(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = Canonical("Supercalifragilistic")
	}
}
