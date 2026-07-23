// Package report ranks anagram groups and renders them.
package report

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/vadimpan4uk/anagram-counter/internal/aggregate"
)

const (
	// tsvMemberSep joins members in the machine-readable -out file (no space).
	tsvMemberSep = ","
	// displayMemberSep joins members in the human-readable stdout table.
	displayMemberSep = ", "
	// tsvLineFormat is the -out contract: occurrences, key, members, newline.
	tsvLineFormat = "%d\t%s\t%s\n"
	// topHeaderFormat / topRowFormat lay out the stdout top-N table.
	topHeaderFormat = "%-12s  %-20s  %s\n"
	topRowFormat    = "%-12d  %-20s  %s\n"
)

// Result is a ranked, presentation-ready anagram group.
type Result struct {
	Key         string
	Members     []string // sorted ascending
	Occurrences uint64
}

// Rank flattens groups into deterministic order: occurrences DESC, key ASC,
// with each group's members sorted ascending. Groups with fewer than
// minMembers distinct spellings are omitted.
func Rank(groups map[string]*aggregate.Group, minMembers int) []Result {
	out := make([]Result, 0, len(groups))
	for key, g := range groups {
		var members []string
		if g.Members != nil {
			// Normal mode: member spellings are retained, so the min-members
			// filter applies and members are listed.
			if len(g.Members) < minMembers {
				continue
			}
			members = make([]string, 0, len(g.Members))
			for m := range g.Members {
				members = append(members, m)
			}
			sort.Strings(members)
		}
		// Count-only mode (Members == nil): no member data to filter on or list;
		// the CLI guarantees minMembers == 1 here.
		out = append(out, Result{Key: key, Members: members, Occurrences: g.Occurrences})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// WriteTSV writes every result as "occurrences\tkey\tmember1,member2,...".
func WriteTSV(w io.Writer, results []Result) error {
	bw := bufio.NewWriter(w)
	for _, r := range results {
		if _, err := fmt.Fprintf(bw, tsvLineFormat, r.Occurrences, r.Key, strings.Join(r.Members, tsvMemberSep)); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// PrintTop prints up to n results as a readable table to w.
func PrintTop(w io.Writer, results []Result, n int) {
	if n > len(results) {
		n = len(results)
	}
	if n <= 0 {
		return
	}
	fmt.Fprintf(w, topHeaderFormat, "OCCURRENCES", "KEY", "MEMBERS")
	for i := 0; i < n; i++ {
		r := results[i]
		fmt.Fprintf(w, topRowFormat, r.Occurrences, r.Key, strings.Join(r.Members, displayMemberSep))
	}
}
