package headless

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

type pendingSeed struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Player string `json:"player"`
	Tick   uint64 `json:"tick"`
}

type seedPayload struct {
	Ctx        string           `json:"ctx"`
	Generation uint64           `json:"generation"`
	Frozen     bool             `json:"frozen"`
	Entities   []oracle.Entity  `json:"entities"`
	Zones      []oracle.Zone    `json:"zones"`
	Pending    []pendingSeed    `json:"pending"`
	Outbox     []map[string]any `json:"outbox"`
}

type seedAck struct {
	OK         bool   `json:"ok"`
	Entities   int    `json:"entities"`
	Zones      int    `json:"zones"`
	Pending    int    `json:"pending"`
	Outbox     int    `json:"outbox"`
	ByUnit     int    `json:"by_unit"`
	Generation uint64 `json:"generation"`
	Frozen     bool   `json:"frozen"`
	Error      string `json:"error"`
}

func TestHeadlessOracle(t *testing.T) {
	if testing.Short() {
		t.Skip("headless integration test skipped in short mode")
	}
	if os.Getenv("KUBETORIO_FACTORIO_IMAGE") == "" {
		t.Skip("set KUBETORIO_FACTORIO_IMAGE to run the headless integration test")
	}

	root := repositoryRoot()
	modZip := filepath.Join(root, "dist", "kubetorio_"+modVersion(t, root)+".zip")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	server, err := Start(ctx, Options{
		ModZip:         modZip,
		TestHookFile:   filepath.Join(root, "test", "e2e", "oracle-hook", "seed.lua"),
		StartupTimeout: 90 * time.Second,
	})
	if err != nil {
		t.Fatalf("start headless server: %v", err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("headless server logs:\n%s", server.Logs())
		}
		_ = server.Close()
	})

	// An unknown/empty context is still a valid oracle target. The empty
	// collections must be [] rather than the helper's ambiguous empty object.
	empty, err := server.DumpPage("empty", "")
	if err != nil {
		t.Fatalf("dump empty context: %v", err)
	}
	if empty.Cursor != 0 || !empty.Done || empty.NextCursor != nil {
		t.Fatalf("empty paging = cursor %d next %v done %t", empty.Cursor, empty.NextCursor, empty.Done)
	}
	if empty.Total != 0 || empty.Generation != 0 || empty.Frozen {
		t.Fatalf("unexpected empty dump: %+v", empty)
	}
	if empty.Entities == nil || empty.Zones == nil {
		t.Fatalf("empty collections must be arrays, got entities=%v zones=%v", empty.Entities, empty.Zones)
	}
	if len(empty.Entities) != 0 || len(empty.Zones) != 0 {
		t.Fatalf("empty dump has %d entities and %d zones", len(empty.Entities), len(empty.Zones))
	}
	if empty.Storage.ProtocolVersion != 1 || empty.Storage.Entities != 0 ||
		empty.Storage.ByUnit != 0 || empty.Storage.Zones != 0 ||
		empty.Storage.Pending != 0 || empty.Storage.Outbox != 0 || empty.Storage.Frozen {
		t.Fatalf("empty storage summary = %+v", empty.Storage)
	}

	seed := makeSeed()
	payload, err := json.Marshal(seed)
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	rawAck, err := server.Execute("/kt-oracle-seed " + string(payload))
	if err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	var ack seedAck
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawAck)), &ack); err != nil {
		t.Fatalf("parse seed ack %q: %v", rawAck, err)
	}
	if !ack.OK {
		t.Fatalf("seed fixture failed: %s", ack.Error)
	}
	if ack.Entities != len(seed.Entities) || ack.Zones != len(seed.Zones) ||
		ack.Pending != len(seed.Pending) || ack.Outbox != len(seed.Outbox) ||
		ack.ByUnit != len(seed.Entities) || ack.Generation != seed.Generation ||
		ack.Frozen != seed.Frozen {
		t.Fatalf("seed ack = %+v", ack)
	}

	first, err := server.DumpPage(seed.Ctx, "")
	if err != nil {
		t.Fatalf("dump first page: %v", err)
	}
	if first.Cursor != 0 || first.NextCursor == nil || *first.NextCursor != 100 || first.Done {
		t.Fatalf("first paging = cursor %d next %v done %t total=%d entities=%d zones=%d storage=%+v",
			first.Cursor, first.NextCursor, first.Done, first.Total, len(first.Entities), len(first.Zones), first.Storage)
	}
	if first.Total != len(seed.Entities)+len(seed.Zones) {
		t.Fatalf("first total = %d", first.Total)
	}
	if len(first.Entities) != 100 || len(first.Zones) != 0 {
		t.Fatalf("first page has %d entities and %d zones", len(first.Entities), len(first.Zones))
	}
	for i, entity := range first.Entities {
		wantKey := fmt.Sprintf("pod/uid-%03d", i)
		if entity.Key != wantKey {
			t.Fatalf("first entity %d key = %q, want %q", i, entity.Key, wantKey)
		}
	}

	second, err := server.DumpPage(seed.Ctx, "100")
	if err != nil {
		t.Fatalf("dump second page: %v", err)
	}
	if second.Cursor != 100 || second.NextCursor != nil || !second.Done {
		t.Fatalf("second paging = cursor %d next %v done %t", second.Cursor, second.NextCursor, second.Done)
	}
	if len(second.Entities) != len(seed.Entities)-100 || len(second.Zones) != len(seed.Zones) {
		t.Fatalf("second page has %d entities and %d zones", len(second.Entities), len(second.Zones))
	}
	for i, zone := range second.Zones {
		wantID := fmt.Sprintf("namespace/zone-%d", i)
		if zone.ID != wantID {
			t.Fatalf("second zone %d id = %q, want %q", i, zone.ID, wantID)
		}
	}
	if second.Storage.Entities != len(seed.Entities) || second.Storage.ByUnit != len(seed.Entities) ||
		second.Storage.Zones != len(seed.Zones) || second.Storage.Pending != len(seed.Pending) ||
		second.Storage.Outbox != len(seed.Outbox) || second.Storage.Frozen != seed.Frozen {
		t.Fatalf("seeded storage summary = %+v", second.Storage)
	}

	got, err := server.Dump(seed.Ctx)
	if err != nil {
		t.Fatalf("dump all pages: %v", err)
	}
	want := snapshotFromSeed(seed)
	if err := oracle.Compare(got, want); err != nil {
		t.Fatalf("dump does not match seeded world: %v", err)
	}

	testOutboxRoundTrip(t, server, seed)
}

func testOutboxRoundTrip(t *testing.T, server *Server, seed seedPayload) {
	t.Helper()

	// The seeded outbox proves the plain /kt-poll array decodes through the
	// same protocol path the bridge uses. Draining must empty it.
	seeded, err := server.PollEvents()
	if err != nil {
		t.Fatalf("poll seeded outbox: %v", err)
	}
	wantSeeded := []protocol.Event{
		protocol.PlayerJoin{Player: "alice"},
		protocol.PlayerLeave{Player: "bob"},
	}
	if !reflect.DeepEqual(seeded, wantSeeded) {
		t.Fatalf("seeded /kt-poll events = %#v, want %#v", seeded, wantSeeded)
	}

	drained, err := server.PollEvents()
	if err != nil {
		t.Fatalf("poll drained outbox: %v", err)
	}
	if len(drained) != 0 {
		t.Fatalf("drained /kt-poll events = %#v, want none", drained)
	}
	page, err := server.DumpPage(seed.Ctx, "")
	if err != nil {
		t.Fatalf("dump after outbox drain: %v", err)
	}
	if page.Storage.Outbox != 0 {
		t.Fatalf("storage.outbox after drain = %d, want 0", page.Storage.Outbox)
	}

	// No graphical client exists in this harness. The test hook invokes the
	// same enqueue functions the real join/leave handlers use, then the
	// events must round-trip through /kt-poll in order.
	simulate := func(eventName, player string, wantOutbox int) {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"event": eventName, "player": player})
		if err != nil {
			t.Fatalf("marshal simulated event: %v", err)
		}
		raw, err := server.Execute("/kt-oracle-player-event " + string(payload))
		if err != nil {
			t.Fatalf("simulate %s: %v", eventName, err)
		}
		var ack struct {
			OK     bool   `json:"ok"`
			Outbox int    `json:"outbox"`
			Error  string `json:"error"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &ack); err != nil {
			t.Fatalf("parse simulated event ack %q: %v", raw, err)
		}
		if !ack.OK {
			t.Fatalf("simulate %s failed: %s", eventName, ack.Error)
		}
		if ack.Outbox != wantOutbox {
			t.Fatalf("outbox after %s = %d, want %d", eventName, ack.Outbox, wantOutbox)
		}
	}

	simulate(protocol.EventPlayerJoin, "alice", 1)
	simulate(protocol.EventPlayerLeave, "alice", 2)

	page, err = server.DumpPage(seed.Ctx, "")
	if err != nil {
		t.Fatalf("dump queued join/leave: %v", err)
	}
	if page.Storage.Outbox != 2 {
		t.Fatalf("storage.outbox before join/leave poll = %d, want 2", page.Storage.Outbox)
	}

	joined, err := server.PollEvents()
	if err != nil {
		t.Fatalf("poll join/leave outbox: %v", err)
	}
	wantJoined := []protocol.Event{
		protocol.PlayerJoin{Player: "alice"},
		protocol.PlayerLeave{Player: "alice"},
	}
	if !reflect.DeepEqual(joined, wantJoined) {
		t.Fatalf("join/leave events = %#v, want %#v", joined, wantJoined)
	}

	empty, err := server.PollEvents()
	if err != nil {
		t.Fatalf("poll after join/leave drain: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("events after second drain = %#v, want none", empty)
	}
}

func makeSeed() seedPayload {
	seed := seedPayload{
		Ctx:        "oracle-test",
		Generation: 12,
		Frozen:     true,
		Entities:   make([]oracle.Entity, 0, 105),
		Zones:      make([]oracle.Zone, 0, 3),
		Pending: []pendingSeed{
			{ID: "intent-1", Key: "pod/uid-000", Player: "alice", Tick: 100},
			{ID: "intent-2", Key: "pod/uid-001", Player: "bob", Tick: 101},
		},
		Outbox: []map[string]any{
			{"event": "player.join", "player": "alice"},
			{"event": "player.leave", "player": "bob"},
		},
	}

	for i := 0; i < 105; i++ {
		status := "running"
		badges := []string{"ready", "container"}
		if i%2 == 1 {
			status = "pending"
			badges = []string{"pending", "image-error"}
		}
		seed.Entities = append(seed.Entities, oracle.Entity{
			Key:      fmt.Sprintf("pod/uid-%03d", i),
			Proto:    "kt-pod",
			Position: oracle.Position{X: float64((i%16)*4) + 0.5, Y: float64((i/16)*4) + 0.5},
			Status:   status,
			Badges:   badges,
			Gen:      seed.Generation,
			Label:    fmt.Sprintf("Pod %03d", i),
			Dir:      (i % 4) * 4,
			Tags:     seedTags(i),
		})
	}

	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("namespace/zone-%d", i)
		rect := oracle.Rect{X: float64(i * 40), Y: -32, W: 32, H: 24}
		badges := []string{}
		flags := []string{}
		if i == 2 {
			badges = []string{"protected"}
			flags = []string{"no-build"}
		}
		seed.Zones = append(seed.Zones, oracle.Zone{
			ID:       id,
			Key:      id,
			Kind:     "namespace",
			Proto:    "namespace",
			Rect:     rect,
			Position: oracle.Position{X: rect.X, Y: rect.Y},
			Label:    fmt.Sprintf("District %d", i),
			Status:   "present",
			Badges:   badges,
			Gen:      seed.Generation,
			Flags:    flags,
			Tint:     &oracle.Tint{R: []float64{0.25, 0.5, 0.75}[i], G: 0.2, B: 0.3, A: 1},
		})
	}
	return seed
}

func seedTags(index int) map[string]string {
	tags := map[string]string{"namespace": "demo", "index": fmt.Sprintf("%03d", index)}
	if index == 0 {
		tags["escaping"] = "quote=\" backslash=\\ newline=\n snowman=☃"
	}
	return tags
}

func snapshotFromSeed(seed seedPayload) oracle.Snapshot {
	snapshot := oracle.Snapshot{
		Ctx:        seed.Ctx,
		Generation: seed.Generation,
		Frozen:     seed.Frozen,
		Entities:   make(map[string]oracle.Entity, len(seed.Entities)),
		Zones:      make(map[string]oracle.Zone, len(seed.Zones)),
	}
	for _, entity := range seed.Entities {
		snapshot.Entities[entity.Key] = entity
	}
	for _, zone := range seed.Zones {
		snapshot.Zones[zone.ID] = zone
	}
	return snapshot
}

func modVersion(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "mod", "kubetorio", "info.json"))
	if err != nil {
		t.Fatalf("read mod info: %v", err)
	}
	var info struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatalf("parse mod info: %v", err)
	}
	return info.Version
}
