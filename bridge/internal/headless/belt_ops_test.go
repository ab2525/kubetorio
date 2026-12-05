package headless

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

// TestHeadlessKUB139BeltUpsert covers belt placement through ent.upsert.
// Factorio rejects transport-belt creation with snap_to_grid=false away from
// tile centres, and belts cannot be teleported once placed.
func TestHeadlessKUB139BeltUpsert(t *testing.T) {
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

	const kubeContext = "belt-upsert"
	reply := kub39ApplyOps(t, server, 200,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Belt Upsert"},
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.0", Mode: "observe"},
	)
	kub39AssertApply(t, reply, 200, 2)

	// Integer positions are tile corners, not belt centres. The belt must be
	// snapped to the tile centre, while the pod keeps its exact position.
	belt := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "belt/feed",
		Proto:  "kt-belt",
		Pos:    protocol.Position{X: 12, Y: -8},
		Dir:    4,
		Label:  "feed",
		Status: "running",
		Badges: []string{"ready"},
		Tags:   map[string]string{"namespace": "demo"},
	}
	pod := protocol.EntUpsert{
		Ctx:   kubeContext,
		Key:   "pod/a",
		Proto: "kt-pod",
		Pos:   protocol.Position{X: 4, Y: -8},
		Dir:   4,
		Label: "pod a",
	}
	reply = kub39ApplyOps(t, server, 201, belt, pod)
	kub39AssertApply(t, reply, 201, 2)

	snapshot := kub39DumpSnapshot(t, server, kubeContext)
	gotBelt, ok := snapshot.Entities[belt.Key]
	if !ok {
		t.Fatalf("belt missing from dump: entities=%v", snapshot.Entities)
	}
	wantBeltPosition := oracle.Position{X: 12.5, Y: -7.5}
	if gotBelt.Proto != belt.Proto || gotBelt.Position != wantBeltPosition ||
		gotBelt.Dir != belt.Dir || gotBelt.Label != belt.Label || gotBelt.Status != belt.Status ||
		strings.Join(gotBelt.Badges, "\x00") != strings.Join(belt.Badges, "\x00") ||
		!kub39EqualStringMap(gotBelt.Tags, belt.Tags) {
		t.Fatalf("belt entity = %+v, want proto=%s position=%+v dir=%d label=%q status=%q badges=%v tags=%v",
			gotBelt, belt.Proto, wantBeltPosition, belt.Dir, belt.Label, belt.Status, belt.Badges, belt.Tags)
	}
	// Non-belt prototypes keep exact placement.
	kub39AssertEntity(t, snapshot.Entities[pod.Key], pod)

	// Re-applying the same belt upsert is idempotent.
	reply = kub39ApplyOps(t, server, 202, belt, pod)
	kub39AssertApply(t, reply, 202, 2)
	if err := oracle.Compare(kub39DumpSnapshot(t, server, kubeContext), snapshot); err != nil {
		t.Fatalf("belt re-apply changed the dump: %v", err)
	}

	// Moving a belt replaces it, since transport belts cannot be teleported.
	belt.Pos = protocol.Position{X: 16, Y: -8}
	reply = kub39ApplyOps(t, server, 203, belt)
	kub39AssertApply(t, reply, 203, 1)
	moved := kub39DumpSnapshot(t, server, kubeContext)
	movedBelt, ok := moved.Entities[belt.Key]
	if !ok {
		t.Fatalf("moved belt missing from dump: entities=%v", moved.Entities)
	}
	wantMovedPosition := oracle.Position{X: 16.5, Y: -7.5}
	if movedBelt.Position != wantMovedPosition {
		t.Fatalf("moved belt position = %+v, want %+v", movedBelt.Position, wantMovedPosition)
	}
	if len(moved.Entities) != 2 {
		t.Fatalf("entity count after belt move = %d, want 2", len(moved.Entities))
	}
}
