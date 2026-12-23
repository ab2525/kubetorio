package headless

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

func TestHeadlessKUB38SurfaceZoneOps(t *testing.T) {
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

	const kubeContext = "ops-test"
	const zoneID = "namespace/demo"
	zone := protocol.ZoneUpsert{
		Ctx:   kubeContext,
		ID:    zoneID,
		Kind:  "namespace",
		Rect:  protocol.Rect{X: 64, Y: 32, W: 32, H: 24},
		Label: "Demo",
		Tint:  protocol.Tint{R: 0.2, G: 0.6, B: 0.9, A: 1},
		Flags: []string{"protected"},
	}

	reply := kub38ApplyOps(t, server, 41,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Ops Test"},
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.0", Mode: "observe"},
		zone,
	)
	kub38AssertApply(t, reply, 41, 3)

	snapshot := kub38DumpSnapshot(t, server, kubeContext)
	if snapshot.Surface == nil {
		t.Fatal("surface is missing from /kt-dump")
	}
	surface := snapshot.Surface
	if surface.Name != "kt:"+kubeContext || surface.Surface != "kt:"+kubeContext {
		t.Fatalf("surface name = %q/%q", surface.Name, surface.Surface)
	}
	if surface.Label != "Ops Test" {
		t.Fatalf("surface label = %q", surface.Label)
	}
	if !surface.Exists || !surface.LabTiles || !surface.AlwaysDay || surface.Darkness != 0 {
		t.Fatalf("surface flags = exists:%t lab:%t day:%t darkness:%f", surface.Exists, surface.LabTiles, surface.AlwaysDay, surface.Darkness)
	}
	if surface.TileCounts.Lab == 0 {
		t.Fatalf("surface has no generated lab tiles: %+v", surface.TileCounts)
	}
	if !surface.NoEnemies || !surface.NoEnemiesMode || surface.EnemyCount != 0 {
		t.Fatalf("surface enemies = no_enemies:%t mode:%t count:%d", surface.NoEnemies, surface.NoEnemiesMode, surface.EnemyCount)
	}
	if surface.GenerationCalls != 1 || surface.ChartCalls != 1 || !surface.ChartRequested {
		t.Fatalf("surface chunk calls = generation:%d chart:%d requested:%t",
			surface.GenerationCalls, surface.ChartCalls, surface.ChartRequested)
	}
	if snapshot.Frozen {
		t.Fatal("connected ctx.state froze the context")
	}
	if snapshot.CtxState == nil || !snapshot.CtxState.Connected ||
		snapshot.CtxState.ServerVersion != "v1.31.0" || snapshot.CtxState.Mode != "observe" {
		t.Fatalf("ctx state = %+v", snapshot.CtxState)
	}
	if surface.Plaza == nil || !surface.Plaza.Valid ||
		!strings.Contains(surface.Plaza.Text, "Ops Test") ||
		!strings.Contains(surface.Plaza.Text, "v1.31.0") ||
		!strings.Contains(surface.Plaza.Text, "observe") {
		t.Fatalf("plaza = %+v", surface.Plaza)
	}

	gotZone, ok := snapshot.Zones[zoneID]
	if !ok {
		t.Fatalf("zone %q is missing", zoneID)
	}
	kub38AssertZoneRender(t, gotZone, "Demo")

	// Re-applying the same ops must not generate/chart/paint twice or recreate
	// the nameplate/map tag.
	nameplateID := gotZone.Nameplate.RenderID
	tagNumber := gotZone.MapTag.TagNumber
	reply = kub38ApplyOps(t, server, 41,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Ops Test"},
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.0", Mode: "observe"},
		zone,
	)
	kub38AssertApply(t, reply, 41, 3)
	again := kub38DumpSnapshot(t, server, kubeContext)
	againZone := again.Zones[zoneID]
	if again.Surface.GenerationCalls != 1 || again.Surface.ChartCalls != 1 {
		t.Fatalf("surface reapply calls = generation:%d chart:%d",
			again.Surface.GenerationCalls, again.Surface.ChartCalls)
	}
	if againZone.Chunks == nil || againZone.Chunks.GenerationCalls != 1 ||
		againZone.Chunks.ChartCalls != 1 || againZone.Tiles.PaintCalls != 1 {
		t.Fatalf("zone reapply counters: chunks=%+v tiles=%+v", againZone.Chunks, againZone.Tiles)
	}
	if againZone.Nameplate.RenderID != nameplateID || againZone.MapTag.TagNumber != tagNumber {
		t.Fatalf("zone render objects recreated: nameplate %d/%d tag %d/%d",
			nameplateID, againZone.Nameplate.RenderID, tagNumber, againZone.MapTag.TagNumber)
	}

	// A label/tint update changes the display but not the already prepared
	// chunks or tiles.
	zone.Label = "Demo Updated"
	zone.Tint = protocol.Tint{R: 0.9, G: 0.4, B: 0.1, A: 1}
	reply = kub38ApplyOps(t, server, 42, zone)
	kub38AssertApply(t, reply, 42, 1)
	updated := kub38DumpSnapshot(t, server, kubeContext).Zones[zoneID]
	kub38AssertZoneRender(t, updated, "Demo Updated")
	if updated.Chunks.GenerationCalls != 1 || updated.Chunks.ChartCalls != 1 ||
		updated.Tiles.PaintCalls != 1 {
		t.Fatalf("zone update repeated preparation: chunks=%+v tiles=%+v", updated.Chunks, updated.Tiles)
	}

	// Unknown ops are reported at their 1-based index, while valid ops before
	// and after them still apply. A disconnected ctx.state freezes the world.
	const secondZoneID = "namespace/second"
	raw := kub38RawEnvelope(t, 1, 43, []map[string]any{
		kub38ZoneMap(kubeContext, secondZoneID, "Second", 160, 64, 24, 16),
		{"op": "future.op"},
		kub38CtxStateMap(kubeContext, false, "v1.31.1", "dryrun"),
	})
	reply = kub38ExecuteApply(t, server, raw)
	if reply.Seq != 43 || reply.Applied != 2 || len(reply.Errors) != 1 {
		t.Fatalf("mixed reply = %+v", reply)
	}
	if reply.Errors[0].Op != 2 || !strings.Contains(strings.ToLower(reply.Errors[0].Message), "unknown op") {
		t.Fatalf("unknown-op error = %+v", reply.Errors[0])
	}
	mixed := kub38DumpSnapshot(t, server, kubeContext)
	if len(mixed.Zones) != 2 || mixed.Zones[secondZoneID].Label != "Second" {
		t.Fatalf("valid ops around unknown op did not apply: zones=%v", mixed.Zones)
	}
	if !mixed.Frozen || mixed.CtxState == nil || mixed.CtxState.Connected || !mixed.CtxState.Frozen {
		t.Fatalf("disconnected ctx.state did not freeze: frozen=%t state=%+v", mixed.Frozen, mixed.CtxState)
	}
	if mixed.Surface.Plaza == nil || !strings.Contains(mixed.Surface.Plaza.Text, "INTENTS FROZEN") {
		t.Fatalf("disconnected plaza = %+v", mixed.Surface.Plaza)
	}

	// A major-version mismatch rejects the whole envelope.
	raw = kub38RawEnvelope(t, 2, 44, []map[string]any{
		kub38ZoneMap(kubeContext, "namespace/rejected", "Rejected", 224, 64, 16, 16),
	})
	reply = kub38ExecuteApply(t, server, raw)
	if reply.Seq != 44 || reply.Applied != 0 || len(reply.Errors) == 0 {
		t.Fatalf("version-mismatch reply = %+v", reply)
	}
	if !strings.Contains(strings.ToLower(reply.Errors[0].Message), "version mismatch") {
		t.Fatalf("version-mismatch error = %+v", reply.Errors[0])
	}
	if _, exists := kub38DumpSnapshot(t, server, kubeContext).Zones["namespace/rejected"]; exists {
		t.Fatal("op from mismatched envelope was applied")
	}

	reply = kub38ApplyOps(t, server, 45,
		protocol.ZoneRemove{Ctx: kubeContext, ID: zoneID},
		protocol.ZoneRemove{Ctx: kubeContext, ID: secondZoneID},
	)
	kub38AssertApply(t, reply, 45, 2)
	removed := kub38DumpSnapshot(t, server, kubeContext)
	if len(removed.Zones) != 0 {
		t.Fatalf("zones remain after remove: %d", len(removed.Zones))
	}
	if removed.Surface.TileCounts.District != 0 {
		t.Fatalf("district tiles remain after remove: %+v", removed.Surface.TileCounts)
	}
	if removed.Surface.ChartTags != 0 {
		t.Fatalf("chart tags remain after remove: %d", removed.Surface.ChartTags)
	}

	// Removing an absent zone is an idempotent success.
	reply = kub38ApplyOps(t, server, 46, protocol.ZoneRemove{Ctx: kubeContext, ID: zoneID})
	kub38AssertApply(t, reply, 46, 1)

	reply = kub38ApplyOps(t, server, 47,
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.1", Mode: "operate"})
	kub38AssertApply(t, reply, 47, 1)
	final := kub38DumpSnapshot(t, server, kubeContext)
	if final.Frozen || final.CtxState == nil || !final.CtxState.Connected || final.CtxState.Frozen || final.CtxState.Mode != "operate" {
		t.Fatalf("final ctx state: frozen=%t state=%+v", final.Frozen, final.CtxState)
	}

	// RAD-68: setting up the surface is expensive, so per-item ops leave an
	// existing surface alone; surface.ensure and ctx.state reconcile it.
	alwaysDay := func() bool {
		t.Helper()
		return kub38DumpSnapshot(t, server, kubeContext).Surface.AlwaysDay
	}
	driftSurface := func() {
		t.Helper()
		_, _ = server.Execute(`/silent-command game.surfaces["kt:` + kubeContext + `"].always_day = false`)
		if alwaysDay() {
			t.Fatal("could not switch always_day off")
		}
	}
	// The first Lua command only answers with the achievements warning.
	_, _ = server.Execute("/silent-command rcon.print(1)")
	driftSurface()
	header := func(key string, x float64) protocol.EntUpsert {
		return protocol.EntUpsert{Ctx: kubeContext, Key: key, Proto: "kt-workload-header", Pos: protocol.Position{X: x, Y: 40}}
	}
	reply = kub38ApplyOps(t, server, 48, zone, header("a", 70), header("b", 80),
		protocol.LinkUpsert{Ctx: kubeContext, ID: "a-b", From: "a", To: "b"},
		protocol.Alert{Ctx: kubeContext, Key: "a", Severity: "info", Text: "hi", TTL: 5})
	kub38AssertApply(t, reply, 48, 5)
	if alwaysDay() {
		t.Fatal("per-item ops set the surface up again")
	}
	for i, op := range []protocol.Op{
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Ops Test"},
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.1", Mode: "operate"},
	} {
		driftSurface()
		seq := uint64(49 + i)
		kub38AssertApply(t, kub38ApplyOps(t, server, seq, op), seq, 1)
		if !alwaysDay() {
			t.Fatalf("%T did not reconcile the surface", op)
		}
	}
}

func kub38AssertZoneRender(t *testing.T, zone oracle.Zone, label string) {
	t.Helper()
	if zone.Label != label || zone.Kind != "namespace" {
		t.Fatalf("zone = %+v, want label %q", zone, label)
	}
	if zone.Tint == nil {
		t.Fatal("zone tint is missing")
	}
	if zone.Tiles == nil || !zone.Tiles.Painted || zone.Tiles.PaintCalls != 1 {
		t.Fatalf("zone tiles = %+v", zone.Tiles)
	}
	if zone.Tiles.Corner != "kt-district-border" {
		t.Fatalf("corner tile = %q, want kt-district-border", zone.Tiles.Corner)
	}
	if zone.Tiles.Inside != "kt-district-concrete" || zone.Tiles.Center != "kt-district-concrete" {
		t.Fatalf("interior tiles = inside %q center %q", zone.Tiles.Inside, zone.Tiles.Center)
	}
	if zone.Nameplate == nil || !zone.Nameplate.Valid || zone.Nameplate.Text != label {
		t.Fatalf("nameplate = %+v, want %q", zone.Nameplate, label)
	}
	if zone.RenderIDs == nil || zone.RenderIDs.Nameplate != zone.Nameplate.RenderID {
		t.Fatalf("zone render ids = %+v", zone.RenderIDs)
	}
	if zone.MapTag == nil || !zone.MapTag.Valid || zone.MapTag.Text != label {
		t.Fatalf("map tag = %+v, want %q", zone.MapTag, label)
	}
	if zone.Chunks == nil || !zone.Chunks.Prepared || !zone.Chunks.ChartRequested ||
		zone.Chunks.GenerationCalls != 1 || zone.Chunks.ChartCalls != 1 {
		t.Fatalf("zone chunks = %+v", zone.Chunks)
	}
}

func kub38ApplyOps(t *testing.T, server *Server, seq uint64, ops ...protocol.Op) protocol.ApplyReply {
	t.Helper()
	payload, err := protocol.Encode(protocol.NewEnvelope(seq, ops...))
	if err != nil {
		t.Fatalf("encode envelope: %v", err)
	}
	return kub38ExecuteApply(t, server, payload)
}

func kub38ExecuteApply(t *testing.T, server *Server, payload string) protocol.ApplyReply {
	t.Helper()
	raw, err := server.Execute("/kt-apply " + payload)
	if err != nil {
		t.Fatalf("/kt-apply: %v", err)
	}
	reply, err := protocol.ParseApplyReply(raw)
	if err != nil {
		t.Fatalf("parse /kt-apply reply %q: %v", raw, err)
	}
	return reply
}

func kub38AssertApply(t *testing.T, reply protocol.ApplyReply, seq uint64, applied int) {
	t.Helper()
	if reply.Seq != seq || reply.Applied != applied || len(reply.Errors) != 0 {
		t.Fatalf("apply reply = %+v, want seq=%d applied=%d", reply, seq, applied)
	}
}

func kub38DumpSnapshot(t *testing.T, server *Server, ctx string) oracle.Snapshot {
	t.Helper()
	got, err := server.Dump(ctx)
	if err != nil {
		t.Fatalf("dump %s: %v", ctx, err)
	}
	return got
}

func kub38ZoneMap(ctx, id, label string, x, y, w, h float64) map[string]any {
	return map[string]any{
		"op":    "zone.upsert",
		"ctx":   ctx,
		"id":    id,
		"kind":  "namespace",
		"rect":  map[string]any{"x": x, "y": y, "w": w, "h": h},
		"label": label,
		"tint":  map[string]any{"r": 0.2, "g": 0.6, "b": 0.9, "a": 1.0},
		"flags": []string{},
	}
}

func kub38CtxStateMap(ctx string, connected bool, version, mode string) map[string]any {
	return map[string]any{
		"op":             "ctx.state",
		"ctx":            ctx,
		"connected":      connected,
		"server_version": version,
		"mode":           mode,
	}
}

func kub38RawEnvelope(t *testing.T, version int, seq uint64, ops []map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"v": version, "seq": seq, "ops": ops})
	if err != nil {
		t.Fatalf("marshal raw envelope: %v", err)
	}
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("compress envelope: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close compressor: %v", err)
	}
	return base64.StdEncoding.EncodeToString(compressed.Bytes())
}
