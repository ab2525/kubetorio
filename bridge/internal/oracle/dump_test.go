package oracle

import (
	"strings"
	"testing"
)

func TestParseAndMergeSinglePage(t *testing.T) {
	raw := `{
		"ctx": "kind-dev",
		"generation": 3,
		"frozen": false,
		"entities": [{
			"key": "pod/abc",
			"proto": "kt-pod",
			"position": {"x": 4.5, "y": -2},
			"status": "running",
			"badges": ["ready"],
			"gen": 3,
			"label": "Pod abc",
			"tags": {"namespace": "demo"}
		}],
		"zones": [{
			"id": "namespace/demo",
			"key": "namespace/demo",
			"kind": "namespace",
			"proto": "namespace",
			"rect": {"x": 0, "y": 0, "w": 32, "h": 24},
			"position": {"x": 0, "y": 0},
			"label": "demo",
			"status": "present",
			"badges": [],
			"flags": []
		}],
		"storage": {"protocol_version": 1, "entities": 1, "by_unit": 1, "zones": 1, "pending": 0, "outbox": 0, "frozen": false},
		"cursor": 0,
		"next_cursor": null,
		"total": 2,
		"done": true
	}` + "\n"

	dump, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if dump.Entities == nil || len(dump.Entities) != 1 {
		t.Fatalf("entities = %#v", dump.Entities)
	}
	if dump.Zones == nil || len(dump.Zones) != 1 {
		t.Fatalf("zones = %#v", dump.Zones)
	}

	snapshot, err := Merge([]Dump{dump})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	want := Snapshot{
		Ctx:        "kind-dev",
		Generation: 3,
		Entities: map[string]Entity{
			"pod/abc": dump.Entities[0],
		},
		Zones: map[string]Zone{
			"namespace/demo": dump.Zones[0],
		},
	}
	if err := Compare(snapshot, want); err != nil {
		t.Fatalf("Compare: %v", err)
	}
}

func TestMergeChecksCursorContinuity(t *testing.T) {
	next := 1
	pages := []Dump{
		{Ctx: "c", Total: 2, Cursor: 0, NextCursor: &next, Entities: []Entity{{Key: "a"}}},
		{Ctx: "c", Total: 2, Cursor: 1, Done: true, Entities: []Entity{{Key: "b"}}},
	}
	snapshot, err := Merge(pages)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if len(snapshot.Entities) != 2 {
		t.Fatalf("entities = %d", len(snapshot.Entities))
	}

	pages[1].Cursor = 2
	if _, err := Merge(pages); err == nil || !strings.Contains(err.Error(), "cursor = 2, want 1") {
		t.Fatalf("Merge with cursor gap error = %v", err)
	}
}

func TestParseRejectsErrorReply(t *testing.T) {
	if _, err := Parse(`{"error":"cursor must be a non-negative integer"}`); err == nil ||
		!strings.Contains(err.Error(), "cursor must be a non-negative integer") {
		t.Fatalf("Parse error = %v", err)
	}
}

func TestCompareTreatsNilAndEmptyCollectionsAsEqual(t *testing.T) {
	got := Snapshot{
		Ctx:      "c",
		Entities: map[string]Entity{"pod/a": {Key: "pod/a", Badges: []string{}, Tags: map[string]string{}}},
		Zones:    map[string]Zone{"z": {ID: "z", Badges: []string{}, Flags: []string{}}},
	}
	want := Snapshot{
		Ctx:      "c",
		Entities: map[string]Entity{"pod/a": {Key: "pod/a"}},
		Zones:    map[string]Zone{"z": {ID: "z"}},
	}
	if err := Compare(got, want); err != nil {
		t.Fatalf("Compare: %v", err)
	}
}

func TestCompareAppearanceIgnoresRenderIDs(t *testing.T) {
	got := Snapshot{
		Ctx: "c",
		Entities: map[string]Entity{
			"pod/a": {
				Key: "pod/a",
				Appearance: &Appearance{
					Mode:         "idle",
					BadgeSprites: []string{},
					RenderIDs:    AppearanceRenderIDs{Badges: []uint64{1, 2}, Fire: true},
				},
			},
		},
	}
	want := Snapshot{
		Ctx: "c",
		Entities: map[string]Entity{
			"pod/a": {
				Key:        "pod/a",
				Appearance: &Appearance{Mode: "idle"},
			},
		},
	}
	if err := Compare(got, want); err != nil {
		t.Fatalf("Compare with different render ids: %v", err)
	}

	want.Entities["pod/a"].Appearance.Fire = true
	if err := Compare(got, want); err == nil {
		t.Fatal("Compare must still notice semantic appearance changes")
	}
}
