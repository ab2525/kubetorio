package headless

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

func TestHeadlessKUB41ResyncMarkAndSweep(t *testing.T) {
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

	const kubeContext = "resync"
	zoneKeep := protocol.ZoneUpsert{
		Ctx:   kubeContext,
		ID:    "namespace/keep",
		Kind:  "namespace",
		Rect:  protocol.Rect{X: 64, Y: 32, W: 32, H: 24},
		Label: "Keep",
		Tint:  protocol.Tint{R: 0.2, G: 0.6, B: 0.9, A: 1},
		Flags: []string{"protected"},
	}
	zoneDrop := protocol.ZoneUpsert{
		Ctx:   kubeContext,
		ID:    "namespace/drop",
		Kind:  "namespace",
		Rect:  protocol.Rect{X: 128, Y: 32, W: 32, H: 24},
		Label: "Drop",
		Tint:  protocol.Tint{R: 0.9, G: 0.4, B: 0.1, A: 1},
	}
	entityA := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "pod/a",
		Proto:  "kt-pod",
		Pos:    protocol.Position{X: 4.5, Y: -2.5},
		Dir:    4,
		Label:  "Pod A",
		Status: "running",
		Badges: []string{"ready", "container"},
		Tags:   map[string]string{"namespace": "demo"},
	}
	entityB := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "pod/b",
		Proto:  "kt-pod",
		Pos:    protocol.Position{X: 10.5, Y: -2.5},
		Dir:    8,
		Label:  "Pod B",
		Status: "pending",
		Badges: []string{"pending"},
		Tags:   map[string]string{"namespace": "demo"},
	}
	entityC := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "pod/c",
		Proto:  "kt-pod",
		Pos:    protocol.Position{X: 18.5, Y: -2.5},
		Dir:    12,
		Label:  "Pod C",
		Status: "running",
		Badges: []string{"ready"},
		Tags:   map[string]string{"namespace": "demo"},
	}
	link := protocol.LinkUpsert{
		Ctx:   kubeContext,
		ID:    "pod-b-to-pod-c",
		From:  "pod/b",
		To:    "pod/c",
		Style: "network",
	}

	// Push the complete fixture. Before the first resync all records carry
	// generation 0 and /kt-hello has no generation for the context.
	reply := kub39ApplyOps(t, server, 200,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Resync"},
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.0", Mode: "observe"},
		zoneKeep, zoneDrop, entityA, entityB, entityC, link,
	)
	kub39AssertApply(t, reply, 200, 8)
	before := kub39DumpSnapshot(t, server, kubeContext)
	if before.Generation != 0 || len(before.Entities) != 3 || len(before.Zones) != 2 || len(before.Links) != 1 {
		t.Fatalf("fixture snapshot = generation:%d entities:%d zones:%d links:%d",
			before.Generation, len(before.Entities), len(before.Zones), len(before.Links))
	}
	if got := kub41Hello(t, server).Generations[kubeContext]; got != 0 {
		t.Fatalf("initial /kt-hello generation = %d, want 0", got)
	}

	// Resync the same fixture minus pod/a. begin bumps the generation, every
	// re-sent upsert is stamped with it, and end sweeps only the stale entity.
	reply = kub39ApplyOps(t, server, 201,
		protocol.ResyncBegin{Ctx: kubeContext, Generation: 1},
		protocol.ResyncBegin{Ctx: kubeContext, Generation: 1}, // duplicate delivery
		zoneKeep, zoneDrop, entityB, entityC, link,
		protocol.ResyncEnd{Ctx: kubeContext, Generation: 1},
	)
	kub39AssertApply(t, reply, 201, 8)

	after := kub39DumpSnapshot(t, server, kubeContext)
	if after.Generation != 1 {
		t.Fatalf("generation after resync = %d, want 1", after.Generation)
	}
	if _, exists := after.Entities["pod/a"]; exists {
		t.Fatal("pod/a survived the resync")
	}
	if len(after.Entities) != 2 || len(after.Zones) != 2 || len(after.Links) != 1 {
		t.Fatalf("after resync entities:%d zones:%d links:%d, want 2/2/1",
			len(after.Entities), len(after.Zones), len(after.Links))
	}
	if got := kub41Hello(t, server).Generations[kubeContext]; got != 1 {
		t.Fatalf("/kt-hello generation after resync = %d, want 1", got)
	}

	// Everything retained must be identical apart from the generation stamp.
	want := oracle.Snapshot{
		Ctx:        before.Ctx,
		Generation: 1,
		Frozen:     before.Frozen,
		Entities:   make(map[string]oracle.Entity, 2),
		Zones:      make(map[string]oracle.Zone, 2),
		Links:      make(map[string]oracle.Link, len(before.Links)),
		Alerts:     make(map[string]oracle.Alert, len(before.Alerts)),
		Storage:    before.Storage,
	}
	want.Storage.Entities = 2
	want.Storage.ByUnit = 2
	for key, entity := range before.Entities {
		if key == "pod/a" {
			continue
		}
		entity.Gen = 1
		want.Entities[key] = entity
	}
	for id, zone := range before.Zones {
		zone.Gen = 1
		want.Zones[id] = zone
	}
	for id, link := range before.Links {
		want.Links[id] = link
	}
	for key, alert := range before.Alerts {
		want.Alerts[key] = alert
	}
	if err := oracle.Compare(after, want); err != nil {
		t.Fatalf("resync changed retained state: %v", err)
	}
	if after.Storage.Entities != 2 || after.Storage.ByUnit != 2 || after.Storage.Zones != 2 {
		t.Fatalf("storage after entity sweep = %+v", after.Storage)
	}

	// A second resync leaves the dropped zone out of the desired set, so the
	// same sweep removes it while every re-sent object survives.
	reply = kub39ApplyOps(t, server, 202,
		protocol.ResyncBegin{Ctx: kubeContext, Generation: 2},
		zoneKeep, entityB, entityC, link,
		protocol.ResyncEnd{Ctx: kubeContext, Generation: 2},
	)
	kub39AssertApply(t, reply, 202, 6)

	swept := kub39DumpSnapshot(t, server, kubeContext)
	if swept.Generation != 2 {
		t.Fatalf("generation after zone sweep = %d, want 2", swept.Generation)
	}
	if len(swept.Zones) != 1 {
		t.Fatalf("zones after resync = %d, want 1", len(swept.Zones))
	}
	if _, exists := swept.Zones[zoneDrop.ID]; exists {
		t.Fatal("stale zone survived the resync")
	}
	keptZone, exists := swept.Zones[zoneKeep.ID]
	if !exists || keptZone.Gen != 2 || keptZone.Label != zoneKeep.Label {
		t.Fatalf("kept zone = %+v", keptZone)
	}
	if len(swept.Entities) != 2 || len(swept.Links) != 1 {
		t.Fatalf("zone resync disturbed entities/links: entities:%d links:%d",
			len(swept.Entities), len(swept.Links))
	}
	if swept.Storage.Entities != 2 || swept.Storage.ByUnit != 2 || swept.Storage.Zones != 1 {
		t.Fatalf("storage after zone sweep = %+v", swept.Storage)
	}
	if got := kub41Hello(t, server).Generations[kubeContext]; got != 2 {
		t.Fatalf("/kt-hello generation after zone sweep = %d, want 2", got)
	}
}

func kub41Hello(t *testing.T, server *Server) protocol.Hello {
	t.Helper()
	raw, err := server.Execute("/kt-hello")
	if err != nil {
		t.Fatalf("/kt-hello: %v", err)
	}
	hello, err := protocol.ParseHello(raw)
	if err != nil {
		t.Fatalf("parse /kt-hello reply %q: %v", raw, err)
	}
	return hello
}
