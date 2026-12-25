package ui

import (
	"reflect"
	"testing"
)

func TestMergeAutoAddedSeedsLiveUpdatesDraftAndBaseline(t *testing.T) {
	const port = 24256
	const seedA = "10.9.1.1-10.9.1.255"
	const seedAuto = "10.9.88.1-10.9.88.255"

	draft := []string{seedA}
	baseline := []string{seedA}
	known := []string{seedA}
	latest := []string{seedA, seedAuto}

	nextDraft, nextBaseline, changed := mergeAutoAddedSeeds(draft, baseline, known, latest, port)
	if !changed {
		t.Fatal("new persisted seed did not mark changed")
	}
	if want := []string{seedA, seedAuto}; !reflect.DeepEqual(nextDraft, want) || !reflect.DeepEqual(nextBaseline, want) {
		t.Fatalf("draft=%v baseline=%v, want %v", nextDraft, nextBaseline, want)
	}
	// Background additions update both sides, so the form stays clean.
	if !settingsDraftEqual(settingsDraft{seeds: nextDraft}, settingsDraft{seeds: nextBaseline}) {
		t.Fatal("background-added seed marked the settings draft dirty")
	}
	// Original slices are not mutated in place.
	if !reflect.DeepEqual(draft, []string{seedA}) || !reflect.DeepEqual(baseline, []string{seedA}) {
		t.Fatalf("inputs mutated: draft=%v baseline=%v", draft, baseline)
	}

	// Already-known entries are never appended a second time.
	if _, _, again := mergeAutoAddedSeeds(nextDraft, nextBaseline, latest, latest, port); again {
		t.Fatal("known seeds reported changed again")
	}
}

func TestMergeAutoAddedSeedsPreservesUserDeletionAndEdits(t *testing.T) {
	const port = 24256
	const seedA = "10.9.1.1-10.9.1.255"
	const seedB = "10.9.2.1-10.9.2.255"
	const seedAuto = "10.9.88.1-10.9.88.255"

	// User deleted seedA in the draft (not saved yet); config still has it.
	// Background then persists seedAuto. Only seedAuto may be appended; seedA
	// must not be resurrected, and the user's deletion keeps the form dirty.
	nextDraft, nextBaseline, changed := mergeAutoAddedSeeds(
		[]string{}, []string{seedA}, []string{seedA}, []string{seedA, seedAuto}, port)
	if !changed {
		t.Fatal("new auto seed must be merged even with a dirty draft")
	}
	if want := []string{seedAuto}; !reflect.DeepEqual(nextDraft, want) {
		t.Fatalf("draft=%v, want %v (deleted seedA resurrected?)", nextDraft, want)
	}
	if want := []string{seedA, seedAuto}; !reflect.DeepEqual(nextBaseline, want) {
		t.Fatalf("baseline=%v, want %v", nextBaseline, want)
	}
	if settingsDraftEqual(settingsDraft{seeds: nextDraft}, settingsDraft{seeds: nextBaseline}) {
		t.Fatal("user deletion must still count as dirty after auto merge")
	}

	// User manually added seedB while background persisted seedAuto: both
	// coexist and the form remains dirty because seedB is unsaved.
	nextDraft, nextBaseline, changed = mergeAutoAddedSeeds(
		[]string{seedA, seedB}, []string{seedA}, []string{seedA}, []string{seedA, seedAuto}, port)
	if !changed {
		t.Fatal("new auto seed not merged alongside manual draft edit")
	}
	if want := []string{seedA, seedB, seedAuto}; !reflect.DeepEqual(nextDraft, want) {
		t.Fatalf("draft=%v, want %v", nextDraft, want)
	}
	if want := []string{seedA, seedAuto}; !reflect.DeepEqual(nextBaseline, want) {
		t.Fatalf("baseline=%v, want %v", nextBaseline, want)
	}
	if settingsDraftEqual(settingsDraft{seeds: nextDraft}, settingsDraft{seeds: nextBaseline}) {
		t.Fatal("manual unsaved seed must keep the form dirty")
	}

	// A background seed equivalent to an entry already in the draft is skipped.
	nextDraft, nextBaseline, changed = mergeAutoAddedSeeds(
		[]string{seedAuto}, []string{seedAuto}, nil, []string{seedAuto}, port)
	if changed || !reflect.DeepEqual(nextDraft, []string{seedAuto}) || !reflect.DeepEqual(nextBaseline, []string{seedAuto}) {
		t.Fatalf("duplicate auto seed changed state: changed=%v draft=%v baseline=%v", changed, nextDraft, nextBaseline)
	}
}
