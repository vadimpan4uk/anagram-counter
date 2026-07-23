package aggregate

import "testing"

func TestAddGroupsAnagrams(t *testing.T) {
	a := New()
	a.Add("Listen")
	a.Add("silent")
	a.Add("listen") // duplicate spelling of an existing member's key
	g := a.Groups()["eilnst"]
	if g == nil {
		t.Fatal("expected group eilnst")
	}
	if g.Occurrences != 3 {
		t.Fatalf("occurrences = %d, want 3", g.Occurrences)
	}
	if len(g.Members) != 3 { // Listen, silent, listen are distinct spellings
		t.Fatalf("members = %d, want 3", len(g.Members))
	}
	if a.Len() != 1 {
		t.Fatalf("Len = %d, want 1", a.Len())
	}
}

func TestMergeAllFoldsIntoLargest(t *testing.T) {
	a1 := New()
	a1.Add("listen")
	a1.Add("silent")
	a1.Add("dog")
	a1.Add("cat") // extra unique group => a1 has 3 groups, strictly the largest

	a2 := New()
	a2.Add("Silent") // same key as listen
	a2.Add("god")    // same key as dog

	// a2 is listed first, but a1 (3 groups) must be selected as the base.
	merged := MergeAll([]*Aggregator{a2, a1})
	if merged != a1 {
		t.Fatal("MergeAll must fold into the largest aggregator (a1), got a different base")
	}
	g := merged.Groups()["eilnst"]
	if g.Occurrences != 3 {
		t.Fatalf("eilnst occurrences = %d, want 3", g.Occurrences)
	}
	if len(g.Members) != 3 { // listen, silent, Silent
		t.Fatalf("eilnst members = %d, want 3", len(g.Members))
	}
	dg := merged.Groups()["dgo"]
	if dg.Occurrences != 2 || len(dg.Members) != 2 {
		t.Fatalf("dgo = %+v, want occ 2 members 2", dg)
	}
}

func TestCountOnlyRetainsNoMembers(t *testing.T) {
	a := NewCountOnly()
	a.Add("Listen")
	a.Add("silent")
	a.Add("listen")
	g := a.Groups()["eilnst"]
	if g == nil {
		t.Fatal("expected group eilnst")
	}
	if g.Occurrences != 3 {
		t.Fatalf("occurrences = %d, want 3", g.Occurrences)
	}
	if g.Members != nil {
		t.Fatalf("count-only must not retain members, got %v", g.Members)
	}
}

func TestMergeAllCountOnly(t *testing.T) {
	a1 := NewCountOnly()
	a1.Add("listen")
	a1.Add("dog")

	a2 := NewCountOnly()
	a2.Add("silent") // same key as listen
	a2.Add("god")    // same key as dog

	merged := MergeAll([]*Aggregator{a1, a2})
	if got := merged.Groups()["eilnst"].Occurrences; got != 2 {
		t.Fatalf("eilnst occurrences = %d, want 2", got)
	}
	if got := merged.Groups()["dgo"].Occurrences; got != 2 {
		t.Fatalf("dgo occurrences = %d, want 2", got)
	}
	if merged.Groups()["eilnst"].Members != nil {
		t.Fatal("merged count-only groups must have nil Members")
	}
}

func TestMergeAllEmpty(t *testing.T) {
	if MergeAll(nil).Len() != 0 {
		t.Fatal("MergeAll(nil) should be empty")
	}
}
