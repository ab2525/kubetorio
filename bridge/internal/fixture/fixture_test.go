package fixture

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
)

func TestLoadThreeDistrictFixture(t *testing.T) {
	world, err := Load(filepath.Join(repositoryRoot(t), "test", "fixtures", "three-district.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if world.Ctx != "three-district-factory" {
		t.Fatalf("ctx = %q", world.Ctx)
	}
	if world.Label != "Three-District Factory" {
		t.Fatalf("label = %q", world.Label)
	}
	if len(world.Zones) != 3 {
		t.Fatalf("zones = %d, want 3", len(world.Zones))
	}
	if len(world.Entities) != 36 {
		t.Fatalf("entities = %d, want 36", len(world.Entities))
	}
	if len(world.Links) != 21 {
		t.Fatalf("links = %d, want 21", len(world.Links))
	}
	for _, zone := range world.Zones {
		if zone.Ctx != world.Ctx {
			t.Fatalf("zone %q ctx = %q", zone.ID, zone.Ctx)
		}
	}
	for _, entity := range world.Entities {
		if entity.Ctx != world.Ctx {
			t.Fatalf("entity %q ctx = %q", entity.Key, entity.Ctx)
		}
	}

	ops, err := world.Ops()
	if err != nil {
		t.Fatalf("Ops: %v", err)
	}
	if len(ops) != 1+len(world.Zones)+len(world.Entities)+len(world.Links) {
		t.Fatalf("ops = %d", len(ops))
	}
	if ops[0].OpName() != protocol.OpSurfaceEnsure {
		t.Fatalf("first op = %s, want %s", ops[0].OpName(), protocol.OpSurfaceEnsure)
	}
	for i, op := range ops {
		if op.OpName() == protocol.OpLinkUpsert {
			if i < 1+len(world.Zones)+len(world.Entities) {
				t.Fatalf("link op at %d precedes an entity op", i)
			}
		}
	}

	commands, err := rcon.EncodeApplyCommands(1, ops, 0)
	if err != nil {
		t.Fatalf("EncodeApplyCommands: %v", err)
	}
	for i, command := range commands {
		if len(command.Payload) > rcon.DefaultMaxCommandBytes {
			t.Fatalf("command %d is %d bytes", i, len(command.Payload))
		}
		if command.Seq != uint64(i+1) {
			t.Fatalf("command %d seq = %d", i, command.Seq)
		}
	}

	snapshot, err := world.ExpectedSnapshot()
	if err != nil {
		t.Fatalf("ExpectedSnapshot: %v", err)
	}
	if snapshot.Ctx != world.Ctx || len(snapshot.Zones) != 3 ||
		len(snapshot.Entities) != len(world.Entities) ||
		len(snapshot.Links) != len(world.Links) {
		t.Fatalf("expected snapshot = ctx %q zones %d entities %d links %d",
			snapshot.Ctx, len(snapshot.Zones), len(snapshot.Entities), len(snapshot.Links))
	}
	zone := snapshot.Zones["namespace/logistics"]
	if zone.Key != zone.ID || zone.Proto != "namespace" || zone.Position.X != 16 ||
		zone.Position.Y != -64 || len(zone.Flags) != 1 || zone.Flags[0] != "protected" {
		t.Fatalf("logistics zone = %+v", zone)
	}
	pod := snapshot.Entities["pod/assembler-a"]
	if pod.Proto != "kt-pod" || pod.Label != "Pod/assembler-a" ||
		pod.Position.X != -50 || pod.Position.Y != -28 || pod.Tags["namespace"] != "circuits" {
		t.Fatalf("assembler pod = %+v", pod)
	}
	link := snapshot.Links["link/smelting-service-a"]
	if link.Key != link.ID || link.From != "service/smelting" || link.To != "pod/smelter-a" ||
		link.Style != "service" {
		t.Fatalf("smelting link = %+v", link)
	}
}

func TestDecodeRejectsUnknownFieldsAndMultipleDocuments(t *testing.T) {
	_, err := Decode(strings.NewReader("ctx: test\nzones:\n  - {id: z, kind: namespace, rect: {x: 0, y: 0, w: 8, h: 8}, lable: typo}\n"))
	if err == nil || !strings.Contains(err.Error(), "lable") {
		t.Fatalf("unknown-field error = %v", err)
	}

	_, err = Decode(strings.NewReader("ctx: one\n---\nctx: two\n"))
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("multiple-document error = %v", err)
	}
}

func TestNormalizeRejectsDanglingLinksAndConflictingContexts(t *testing.T) {
	world := World{
		Ctx: "test",
		Entities: []protocol.EntUpsert{
			{Key: "pod/a", Proto: "kt-pod"},
		},
		Links: []protocol.LinkUpsert{
			{ID: "link/a", From: "pod/a", To: "pod/missing"},
		},
	}
	if err := world.Normalize(); err == nil || !strings.Contains(err.Error(), "pod/missing") {
		t.Fatalf("dangling-link error = %v", err)
	}

	world = World{
		Ctx:      "test",
		Entities: []protocol.EntUpsert{{Ctx: "other", Key: "pod/a", Proto: "kt-pod"}},
	}
	if err := world.Normalize(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("context-mismatch error = %v", err)
	}
}

func TestOpsDefaultContextAndLabels(t *testing.T) {
	world := World{
		Ctx: "defaults",
		Zones: []protocol.ZoneUpsert{{
			ID: "namespace/demo", Rect: protocol.Rect{X: 1, Y: 2, W: 8, H: 8},
		}},
		Entities: []protocol.EntUpsert{{Key: "pod/a", Proto: "kt-pod"}},
		Links:    []protocol.LinkUpsert{{ID: "link/a", From: "pod/a", To: "pod/a"}},
	}
	ops, err := world.Ops()
	if err != nil {
		t.Fatalf("Ops: %v", err)
	}
	surface := ops[0].(protocol.SurfaceEnsure)
	if surface.Label != "defaults" {
		t.Fatalf("surface label = %q", surface.Label)
	}
	zone := ops[1].(protocol.ZoneUpsert)
	if zone.Ctx != "defaults" || zone.Kind != "zone" {
		t.Fatalf("zone defaults = %+v", zone)
	}
	entity := ops[2].(protocol.EntUpsert)
	if entity.Ctx != "defaults" {
		t.Fatalf("entity ctx = %q", entity.Ctx)
	}
	link := ops[3].(protocol.LinkUpsert)
	if link.Ctx != "defaults" || link.Style != "default" {
		t.Fatalf("link defaults = %+v", link)
	}
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}
