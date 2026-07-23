package report

import (
	"strings"
	"testing"

	"github.com/vadimpan4uk/anagram-counter/internal/aggregate"
)

func mkGroups() map[string]*aggregate.Group {
	return map[string]*aggregate.Group{
		"eilnst": {Members: map[string]struct{}{"silent": {}, "listen": {}}, Occurrences: 5},
		"dgo":    {Members: map[string]struct{}{"dog": {}, "god": {}}, Occurrences: 5},
		"abc":    {Members: map[string]struct{}{"cab": {}}, Occurrences: 9},
	}
}

func TestRankOrderAndFilter(t *testing.T) {
	// minMembers=1 keeps all; order: occ DESC then key ASC.
	got := Rank(mkGroups(), 1)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	// abc(9) first; then dgo(5) before eilnst(5) by key ASC.
	if got[0].Key != "abc" || got[1].Key != "dgo" || got[2].Key != "eilnst" {
		t.Fatalf("order = %s,%s,%s", got[0].Key, got[1].Key, got[2].Key)
	}
	// members sorted ASC
	if strings.Join(got[2].Members, ",") != "listen,silent" {
		t.Fatalf("members = %v, want [listen silent]", got[2].Members)
	}
}

func TestRankMinMembers(t *testing.T) {
	got := Rank(mkGroups(), 2) // drops the single-member "abc"
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	for _, r := range got {
		if r.Key == "abc" {
			t.Fatal("abc should be filtered out")
		}
	}
}

func TestPrintTop(t *testing.T) {
	results := Rank(mkGroups(), 1)

	var b strings.Builder
	PrintTop(&b, results, 2)
	got := b.String()
	if !strings.Contains(got, "OCCURRENCES") {
		t.Fatalf("output missing header; got:\n%s", got)
	}
	if !strings.Contains(got, "abc") || !strings.Contains(got, "dgo") {
		t.Fatalf("output missing top rows; got:\n%s", got)
	}
	if strings.Contains(got, "eilnst") {
		t.Fatalf("output should not contain 3rd row eilnst; got:\n%s", got)
	}

	var empty strings.Builder
	PrintTop(&empty, results, 0)
	if empty.String() != "" {
		t.Fatalf("n=0 output = %q, want empty string", empty.String())
	}

	var all strings.Builder
	PrintTop(&all, results, len(results)+5) // n larger than len(results)
	allOut := all.String()
	for _, key := range []string{"abc", "dgo", "eilnst"} {
		if !strings.Contains(allOut, key) {
			t.Fatalf("output missing %q when n > len(results); got:\n%s", key, allOut)
		}
	}
}

func TestRankCountOnlyGroups(t *testing.T) {
	// Count-only groups have nil Members: Rank must include them all (no member
	// filter) and produce empty member lists.
	groups := map[string]*aggregate.Group{
		"eilnst": {Occurrences: 5},
		"dgo":    {Occurrences: 9},
	}
	got := Rank(groups, 1)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].Key != "dgo" || got[0].Occurrences != 9 {
		t.Fatalf("top = %+v, want dgo/9", got[0])
	}
	if len(got[0].Members) != 0 {
		t.Fatalf("count-only members = %v, want empty", got[0].Members)
	}
	var b strings.Builder
	if err := WriteTSV(&b, got); err != nil {
		t.Fatal(err)
	}
	if want := "9\tdgo\t\n5\teilnst\t\n"; b.String() != want {
		t.Fatalf("TSV = %q, want %q", b.String(), want)
	}
}

func TestWriteTSV(t *testing.T) {
	var b strings.Builder
	if err := WriteTSV(&b, Rank(mkGroups(), 2)); err != nil {
		t.Fatal(err)
	}
	want := "5\tdgo\tdog,god\n5\teilnst\tlisten,silent\n"
	if b.String() != want {
		t.Fatalf("TSV = %q, want %q", b.String(), want)
	}
}
