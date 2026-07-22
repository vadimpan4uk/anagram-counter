// Package anagram computes canonical anagram keys.
package anagram

import (
	"sort"
	"strings"
)

// Canonical returns the case-insensitive, rune-sorted key for word.
// strings.ToLower is Unicode-aware, so this handles non-ASCII letters.
// Two words are anagrams iff they share a Canonical value.
func Canonical(word string) string {
	if word == "" {
		return ""
	}
	runes := make([]rune, 0, len(word))
	for _, r := range strings.ToLower(word) {
		runes = append(runes, r)
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })
	return string(runes)
}
