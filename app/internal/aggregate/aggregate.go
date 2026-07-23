// Package aggregate groups words into anagram sets and merges partial results.
package aggregate

import "github.com/vadimpan4uk/anagram-counter/internal/anagram"

// Group is one anagram set: the distinct surface spellings seen and the total
// number of occurrences across all of them.
type Group struct {
	Members     map[string]struct{}
	Occurrences uint64
}

// Aggregator accumulates words into anagram groups keyed by canonical form.
// It is owned by a single worker and is not safe for concurrent use.
//
// In countOnly mode it retains only per-group occurrence counts and never the
// member spellings, so memory scales with the number of anagram groups instead
// of the number of distinct words — the key lever for high-cardinality inputs.
type Aggregator struct {
	groups    map[string]*Group
	countOnly bool
}

// New returns an empty Aggregator that retains member spellings.
func New() *Aggregator { return &Aggregator{groups: make(map[string]*Group)} }

// NewCountOnly returns an empty Aggregator that counts occurrences without
// retaining member spellings (Group.Members stays nil).
func NewCountOnly() *Aggregator {
	return &Aggregator{groups: make(map[string]*Group), countOnly: true}
}

// Add records one occurrence of word under its canonical anagram key and
// reports whether this created a new group. Callers use the return value to
// keep an external group counter current without polling Len on a hot path.
func (a *Aggregator) Add(word string) (created bool) {
	key := anagram.Canonical(word)
	g := a.groups[key]
	if g == nil {
		g = &Group{}
		if !a.countOnly {
			g.Members = make(map[string]struct{})
		}
		a.groups[key] = g
		created = true
	}
	if !a.countOnly {
		g.Members[word] = struct{}{}
	}
	g.Occurrences++
	return created
}

// Len is the number of distinct anagram groups.
func (a *Aggregator) Len() int { return len(a.groups) }

// Groups exposes the underlying key->group map (read-only by convention).
func (a *Aggregator) Groups() map[string]*Group { return a.groups }

// MergeAll folds every aggregator into the largest one to minimize allocation,
// summing occurrences and unioning members. Returns an empty Aggregator for an
// empty input.
func MergeAll(aggs []*Aggregator) *Aggregator {
	if len(aggs) == 0 {
		return New()
	}
	base := 0
	for i, a := range aggs {
		if a.Len() > aggs[base].Len() {
			base = i
		}
	}
	dst := aggs[base]
	for i, a := range aggs {
		if i == base {
			continue
		}
		for key, g := range a.groups {
			dg := dst.groups[key]
			if dg == nil {
				dst.groups[key] = g
				continue
			}
			if dg.Members != nil { // no-op in count-only mode (Members is nil)
				for m := range g.Members {
					dg.Members[m] = struct{}{}
				}
			}
			dg.Occurrences += g.Occurrences
		}
	}
	return dst
}
