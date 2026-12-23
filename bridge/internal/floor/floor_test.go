package floor

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const examplePath = "testdata/floor-snapshot-v1.json"

// otherStations are the five besides build.
const otherStations = `{"id":"desk"},{"id":"intake"},{"id":"ready"},{"id":"review"},{"id":"ship"}`

func readExample(t testing.TB) string {
	t.Helper()
	data, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLoadContractExample(t *testing.T) {
	got, err := Load(examplePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	at := func(hour, minute int) time.Time {
		return time.Date(2026, 12, 23, hour, minute, 0, 0, time.UTC)
	}
	buildOldest, deskOldest := at(5, 10), at(4, 0)
	want := &Snapshot{
		Project: "RAD",
		At:      at(6, 30),
		Stations: []Station{
			{ID: "build", Label: "Build", Count: 3, Blocked: 1, OldestSince: &buildOldest},
			{ID: "desk", Label: "Decision desk", Count: 2, OldestSince: &deskOldest},
			{ID: "intake", Label: "Intake"},
			{ID: "ready", Label: "Ready"},
			{ID: "review", Label: "Review"},
			{ID: "ship", Label: "Ship"},
		},
		Items:   []Item{{Key: "RAD-12", Station: "build", Since: at(5, 10), Worker: "s-1"}},
		Workers: []Worker{{ID: "s-1", Station: "build", Engine: "claude-code", State: "working", Item: "RAD-12", Since: at(5, 12)}},
		Flows:   []Flow{{From: "ready", To: "build", Moved24h: 7}},
		Desk:    &Desk{Waiting: 2, OldestSince: &deskOldest, DecidedToday: 3, Budget: 8},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot = %+v, want %+v", got, want)
	}
}

func TestDecodeAccepts(t *testing.T) {
	tests := map[string]string{
		"unknown fields": `{"v":1,"at":"2026-12-23T06:30:00Z","new":{"a":[1]},"stations":[{"id":"build","new":1},` + otherStations + `],"items":[]}`,
		"nulls and empty lists": `{"v":1,"at":"2026-12-23T06:30:00Z","stations":[{"id":"build","oldestSince":null},` + otherStations + `],` +
			`"items":[{"key":"RAD-1","station":"build","worker":null}],"workers":[{"id":"s-1","station":"build","item":null}],"flows":[],"desk":null}`,
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode(strings.NewReader(input)); err != nil {
				t.Fatalf("Decode: %v", err)
			}
		})
	}
}

func TestDecodeRefuses(t *testing.T) {
	example := readExample(t)
	replace := func(old, new string) string {
		t.Helper()
		if !strings.Contains(example, old) {
			t.Fatalf("example does not contain %s", old)
		}
		return strings.Replace(example, old, new, 1)
	}
	tests := []struct{ name, input, want string }{
		{"unknown version", replace(`"v": 1`, `"v": 2`), "unknown snapshot version 2"},
		{"unknown version with another shape", `{"v":2,"stations":"none"}`, "unknown snapshot version 2"},
		{"no version", `{}`, "no version"},
		{"null", `null`, "no version"},
		{"too large", example + strings.Repeat(" ", MaxSize), "larger than 4194304 bytes"},
		{"unknown station", replace(`"id": "build"`, `"id": "paint"`), `stations[0]: unknown station "paint"`},
		{"unknown item station", replace(`"RAD-12", "station": "build"`, `"RAD-12", "station": "paint"`), `items[0]: unknown station "paint"`},
		{"unknown worker station", replace(`"s-1", "station": "build"`, `"s-1", "station": "paint"`), `workers[0]: unknown station "paint"`},
		{"unknown flow source", replace(`"from": "ready"`, `"from": "paint"`), `flows[0].from: unknown station "paint"`},
		{"unknown flow target", replace(`"to": "build"`, `"to": "paint"`), `flows[0].to: unknown station "paint"`},
		{"no time", `{"v":1,"stations":[{"id":"build"}],"items":[]}`, `no "at" time`},
		{"no stations", `{"v":1,"at":"2026-12-23T06:30:00Z","items":[]}`, `no station "intake"`},
		{"a missing station", `{"v":1,"at":"2026-12-23T06:30:00Z","stations":[` + otherStations + `],"items":[]}`, `no station "build"`},
		{"no items", `{"v":1,"at":"2026-12-23T06:30:00Z","stations":[{"id":"build"}]}`, "no items list"},
		{"two documents", example + example, "invalid JSON"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			snapshot, err := Decode(strings.NewReader(test.input))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if snapshot != nil {
				t.Fatalf("snapshot = %+v, want nil", snapshot)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	snapshot, err := Load(filepath.Join(t.TempDir(), "floor.json"))
	if !errors.Is(err, fs.ErrNotExist) || snapshot != nil {
		t.Fatalf("Load = %+v, %v; want nil, not exist", snapshot, err)
	}
}

func TestLoadHalfWrittenFile(t *testing.T) {
	example := strings.TrimSpace(readExample(t))
	path := filepath.Join(t.TempDir(), "floor.json")
	for n := range []byte(example) {
		if err := os.WriteFile(path, []byte(example[:n]), 0o600); err != nil {
			t.Fatal(err)
		}
		if snapshot, err := Load(path); err == nil || snapshot != nil {
			t.Fatalf("first %d bytes: Load = %+v, %v; want nil and an error", n, snapshot, err)
		}
	}
}

func TestStale(t *testing.T) {
	at := time.Date(2026, 12, 23, 6, 30, 0, 0, time.UTC)
	snapshot := &Snapshot{At: at}
	for age, want := range map[time.Duration]bool{
		0:                              false,
		60 * time.Second:               false,
		60*time.Second + 1:             true,
		time.Hour:                      true,
		-time.Second /* clock skew */ : false,
	} {
		if got := snapshot.Stale(at.Add(age)); got != want {
			t.Errorf("Stale at age %s = %t, want %t", age, got, want)
		}
	}
}

func FuzzDecode(f *testing.F) {
	example := readExample(f)
	f.Add([]byte(example))
	f.Add([]byte(example[:len(example)/2]))
	f.Add([]byte(`{"v":2}`))
	f.Add([]byte(`null`))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		snapshot, err := Decode(bytes.NewReader(data))
		if err != nil {
			if snapshot != nil {
				t.Fatalf("snapshot returned with error %v", err)
			}
			return
		}
		if snapshot.At.IsZero() || len(snapshot.Stations) < len(plots) || snapshot.Items == nil {
			t.Fatalf("accepted an incomplete floor: %+v", snapshot)
		}
	})
}
