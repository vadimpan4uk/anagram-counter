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
