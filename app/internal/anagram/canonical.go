// Package anagram computes canonical anagram keys.
package anagram

import (
	"slices"
	"unicode"
)

// Canonical returns the case-insensitive, rune-sorted key for word.
// unicode.ToLower is applied in place (1:1 rune mapping), so non-ASCII letters
// are handled without the intermediate lowercase string. Two words are anagrams
// iff they share a Canonical value.
//
// Allocation-conscious: exactly one []rune and one result string per call, which
// matters on multi-GB inputs where this runs once per word.
func Canonical(word string) string {
	if word == "" {
		return ""
	}
	runes := []rune(word)
	for i, r := range runes {
		runes[i] = unicode.ToLower(r)
	}
	slices.Sort(runes)
	return string(runes)
}
