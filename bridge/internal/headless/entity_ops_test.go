package headless

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

func TestHeadlessKUB39EntityLinkAlertOps(t *testing.T) {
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

	const kubeContext = "entity-ops"
	const linkID = "pod-a-to-pod-b"
	posA := protocol.Position{X: 4.5, Y: -2.5}
	posB := protocol.Position{X: 10.5, Y: -2.5}

	reply := kub39ApplyOps(t, server, 100,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Entity Ops"},
		protocol.CtxState{Ctx: kubeContext, Connected: true, ServerVersion: "v1.31.0", Mode: "observe"},
	)
	kub39AssertApply(t, reply, 100, 2)

	entityA := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "pod/a",
		Proto:  "kt-pod",
		Pos:    posA,
		Dir:    4,
		Label:  "Pod A",
		Status: "running",
		Badges: []string{"ready", "container"},
		Tags:   map[string]string{"namespace": "demo", "note": "quote=\" newline=\n snowman=☃"},
	}
	entityB := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "pod/b",
		Proto:  "kt-pod",
		Pos:    posB,
		Dir:    8,
		Label:  "Pod B",
		Status: "pending",
		Badges: []string{"pending"},
		Tags:   map[string]string{"namespace": "demo"},
	}

	reply = kub39ApplyOps(t, server, 101, entityA, entityB)
	kub39AssertApply(t, reply, 101, 2)
	snapshot := kub39DumpSnapshot(t, server, kubeContext)
	kub39AssertEntity(t, snapshot.Entities["pod/a"], entityA)
	kub39AssertEntity(t, snapshot.Entities["pod/b"], entityB)
	if snapshot.Storage.Entities != 2 || snapshot.Storage.ByUnit != 2 {
		t.Fatalf("entity storage = %+v", snapshot.Storage)
	}
	if len(snapshot.Links) != 0 || len(snapshot.Alerts) != 0 {
		t.Fatalf("unexpected links/alerts: links=%v alerts=%v", snapshot.Links, snapshot.Alerts)
	}

	// Re-applying the same upserts is idempotent: no new entities, no moved
	// positions and no changed metadata.
	reply = kub39ApplyOps(t, server, 102, entityA, entityB)
	kub39AssertApply(t, reply, 102, 2)
	again := kub39DumpSnapshot(t, server, kubeContext)
	if err := oracle.Compare(again, snapshot); err != nil {
		t.Fatalf("entity re-apply changed the dump: %v", err)
	}

	// A same-proto upsert updates in place, including position and metadata.
	entityA.Pos = protocol.Position{X: 6.5, Y: -4.5}
	entityA.Dir = 12
	entityA.Label = "Pod A updated"
	entityA.Status = "pending"
	entityA.Badges = []string{"pending", "image-error"}
	entityA.Tags = map[string]string{"namespace": "demo", "revision": "2"}
	reply = kub39ApplyOps(t, server, 103, entityA)
	kub39AssertApply(t, reply, 103, 1)
	updated := kub39DumpSnapshot(t, server, kubeContext)
	kub39AssertEntity(t, updated.Entities["pod/a"], entityA)
	if updated.Storage.Entities != 2 || updated.Storage.ByUnit != 2 {
		t.Fatalf("in-place update storage = %+v", updated.Storage)
	}

	// ent.status changes only the cheap fields and preserves the rest.
	status := protocol.EntStatus{
		Ctx:    kubeContext,
		Key:    "pod/a",
		Status: "running",
		Badges: []string{"ready"},
	}
	reply = kub39ApplyOps(t, server, 104, status)
	kub39AssertApply(t, reply, 104, 1)
	statusSnapshot := kub39DumpSnapshot(t, server, kubeContext)
	statusEntity := statusSnapshot.Entities["pod/a"]
	if statusEntity.Status != "running" || strings.Join(statusEntity.Badges, ",") != "ready" {
		t.Fatalf("ent.status result = %+v", statusEntity)
	}
	if statusEntity.Proto != entityA.Proto || statusEntity.Label != entityA.Label ||
		statusEntity.Position.X != entityA.Pos.X || statusEntity.Position.Y != entityA.Pos.Y ||
		statusEntity.Dir != entityA.Dir ||
		!kub39EqualStringMap(statusEntity.Tags, entityA.Tags) {
		t.Fatalf("ent.status changed non-status fields: %+v", statusEntity)
	}
	reply = kub39ApplyOps(t, server, 105, status)
	kub39AssertApply(t, reply, 105, 1)
	if err := oracle.Compare(kub39DumpSnapshot(t, server, kubeContext), statusSnapshot); err != nil {
		t.Fatalf("ent.status re-apply changed the dump: %v", err)
	}

	// A proto change replaces the world entity while preserving the key and
	// the by_unit cardinality.
	entityA.Proto = "kt-workload-header"
	reply = kub39ApplyOps(t, server, 106, entityA)
	kub39AssertApply(t, reply, 106, 1)
	replaced := kub39DumpSnapshot(t, server, kubeContext)
	if replaced.Entities["pod/a"].Proto != "kt-workload-header" {
		t.Fatalf("proto after replacement = %q", replaced.Entities["pod/a"].Proto)
	}
	if replaced.Storage.Entities != 2 || replaced.Storage.ByUnit != 2 {
		t.Fatalf("replacement storage = %+v", replaced.Storage)
	}
	reply = kub39ApplyOps(t, server, 107, entityA)
	kub39AssertApply(t, reply, 107, 1)
	if err := oracle.Compare(kub39DumpSnapshot(t, server, kubeContext), replaced); err != nil {
		t.Fatalf("replacement re-apply changed the dump: %v", err)
	}

	// Links render between two tracked entities and are keyed by id.
	link := protocol.LinkUpsert{
		Ctx:   kubeContext,
		ID:    linkID,
		From:  "pod/a",
		To:    "pod/b",
		Style: "network",
	}
	reply = kub39ApplyOps(t, server, 108, link)
	kub39AssertApply(t, reply, 108, 1)
	linked := kub39DumpSnapshot(t, server, kubeContext)
	gotLink, ok := linked.Links[linkID]
	if !ok {
		t.Fatalf("link %q is missing: %v", linkID, linked.Links)
	}
	if gotLink.Key != linkID || gotLink.From != "pod/a" || gotLink.To != "pod/b" ||
		gotLink.Style != "network" || !gotLink.Valid || gotLink.RenderID == 0 {
		t.Fatalf("link = %+v", gotLink)
	}
	if gotLink.FromPosition == nil || gotLink.ToPosition == nil || linked.Storage.Links != 1 {
		t.Fatalf("link positions/storage = %+v storage=%+v", gotLink, linked.Storage)
	}

	reply = kub39ApplyOps(t, server, 109, link)
	kub39AssertApply(t, reply, 109, 1)
	linkAgain := kub39DumpSnapshot(t, server, kubeContext)
	if linkAgain.Links[linkID].RenderID != gotLink.RenderID {
		t.Fatalf("link re-apply recreated render object: %d/%d",
			gotLink.RenderID, linkAgain.Links[linkID].RenderID)
	}
	if err := oracle.Compare(linkAgain, linked); err != nil {
		t.Fatalf("link re-apply changed the dump: %v", err)
	}

	link.Style = "danger"
	reply = kub39ApplyOps(t, server, 110, link)
	kub39AssertApply(t, reply, 110, 1)
	if got := kub39DumpSnapshot(t, server, kubeContext).Links[linkID]; got.Style != "danger" {
		t.Fatalf("updated link style = %q", got.Style)
	}

	// An alert is keyed by the involved entity key and exposes its TTL.
	alert := protocol.Alert{
		Ctx:      kubeContext,
		Key:      "pod/a",
		Severity: "warning",
		Text:     "Image pull failed",
		TTL:      1,
	}
	reply = kub39ApplyOps(t, server, 111, alert)
	kub39AssertApply(t, reply, 111, 1)
	alerted := kub39DumpSnapshot(t, server, kubeContext)
	gotAlert, ok := alerted.Alerts["pod/a"]
	if !ok {
		t.Fatalf("alert is missing: %v", alerted.Alerts)
	}
	if gotAlert.Key != "pod/a" || gotAlert.Severity != "warning" ||
		gotAlert.Text != "Image pull failed" || gotAlert.TTL != 1 {
		t.Fatalf("alert = %+v", gotAlert)
	}
	if gotAlert.ExpiresTick-gotAlert.CreatedTick != 1*60 || gotAlert.Position == nil {
		t.Fatalf("alert timing/position = %+v", gotAlert)
	}
	if alerted.Storage.Alerts != 1 {
		t.Fatalf("alert storage = %+v", alerted.Storage)
	}

	reply = kub39ApplyOps(t, server, 112, alert)
	kub39AssertApply(t, reply, 112, 1)
	alertAgain := kub39DumpSnapshot(t, server, kubeContext)
	if err := oracle.Compare(alertAgain, alerted); err != nil {
		t.Fatalf("alert re-apply changed the dump: %v", err)
	}

	// An auto-paused headless server advances one game tick per RCON command.
	// Let the one-second TTL elapse, then the same op creates a fresh alert.
	for i := 0; i < 65; i++ {
		if _, err := server.Execute("/kt-hello"); err != nil {
			t.Fatalf("advance alert ttl: %v", err)
		}
	}
	expired := kub39DumpSnapshot(t, server, kubeContext)
	if len(expired.Alerts) != 0 || expired.Storage.Alerts != 0 {
		t.Fatalf("alerts remain after ttl: %+v", expired.Alerts)
	}
	// The same op can create a fresh alert after the old one expired.
	reply = kub39ApplyOps(t, server, 113, alert)
	kub39AssertApply(t, reply, 113, 1)
	if len(kub39DumpSnapshot(t, server, kubeContext).Alerts) != 1 {
		t.Fatal("alert was not recreated after expiry")
	}

	// Player builds are removed with a message unless they are a recognised
	// kt-* ghost.
	build := kub39PlayerBuild(t, server, map[string]any{
		"ctx": kubeContext, "proto": "wooden-chest", "x": 24.5, "y": 4.5,
	})
	if !build.OK || build.Kept || build.Valid || len(build.Messages) == 0 ||
		!strings.Contains(build.Messages[0], "Kubetorio") {
		t.Fatalf("player-built chest = %+v", build)
	}
	build = kub39PlayerBuild(t, server, map[string]any{
		"ctx": kubeContext, "proto": "kt-pod", "x": 24.5, "y": 8.5,
	})
	if !build.OK || build.Kept || build.Valid {
		t.Fatalf("player-built kt entity = %+v", build)
	}
	build = kub39PlayerBuild(t, server, map[string]any{
		"ctx": kubeContext, "proto": "wooden-chest", "ghost": true, "x": 24.5, "y": 12.5,
	})
	if !build.OK || build.Kept || build.Valid {
		t.Fatalf("player-built non-kt ghost = %+v", build)
	}
	build = kub39PlayerBuild(t, server, map[string]any{
		"ctx": kubeContext, "proto": "kt-pod", "fake_ghost": true,
	})
	if !build.OK || !build.Kept || !build.Valid || len(build.Messages) != 0 {
		t.Fatalf("player-built kt ghost = %+v", build)
	}

	// Externally destroying a tracked entity is observed through
	// on_object_destroyed and clears its by_unit entry.
	entityC := protocol.EntUpsert{
		Ctx:    kubeContext,
		Key:    "pod/c",
		Proto:  "kt-pod",
		Pos:    protocol.Position{X: 18.5, Y: -2.5},
		Dir:    0,
		Label:  "Pod C",
		Status: "running",
		Badges: []string{"ready"},
		Tags:   map[string]string{"namespace": "demo"},
	}
	reply = kub39ApplyOps(t, server, 114, entityC)
	kub39AssertApply(t, reply, 114, 1)
	if got := kub39DumpSnapshot(t, server, kubeContext); got.Entities["pod/c"].Key != "pod/c" {
		t.Fatalf("entity C missing before destroy: %+v", got.Entities["pod/c"])
	}
	kub39DestroyEntity(t, server, kubeContext, "pod/c")
	// RCON advances the auto-paused simulation one tick per command; the
	// object-destruction event fires at the end of the current or next tick.
	for i := 0; i < 3; i++ {
		if _, err := server.Execute("/kt-hello"); err != nil {
			t.Fatalf("advance tick: %v", err)
		}
	}
	afterDestroy := kub39DumpSnapshot(t, server, kubeContext)
	if _, exists := afterDestroy.Entities["pod/c"]; exists {
		t.Fatal("destroyed entity is still tracked")
	}
	if afterDestroy.Storage.Entities != 2 || afterDestroy.Storage.ByUnit != 2 {
		t.Fatalf("on_object_destroyed storage = %+v", afterDestroy.Storage)
	}

	// ent.remove clears the entity, its by_unit entry, and any alert on it.
	reply = kub39ApplyOps(t, server, 115,
		protocol.EntRemove{Ctx: kubeContext, Key: "pod/a", Effect: "explosion"},
		protocol.EntRemove{Ctx: kubeContext, Key: "pod/b", Effect: "not-a-real-effect"},
	)
	kub39AssertApply(t, reply, 115, 2)
	removed := kub39DumpSnapshot(t, server, kubeContext)
	if len(removed.Entities) != 0 || removed.Storage.ByUnit != 0 || len(removed.Alerts) != 0 {
		t.Fatalf("remove left state: entities=%v storage=%+v alerts=%v",
			removed.Entities, removed.Storage, removed.Alerts)
	}
	// Removing an absent entity and link is an idempotent success.
	reply = kub39ApplyOps(t, server, 116,
		protocol.EntRemove{Ctx: kubeContext, Key: "pod/a"},
		protocol.LinkRemove{Ctx: kubeContext, ID: linkID},
	)
	kub39AssertApply(t, reply, 116, 2)
	if got := kub39DumpSnapshot(t, server, kubeContext); len(got.Links) != 0 {
		t.Fatalf("link remove left links: %v", got.Links)
	}
	reply = kub39ApplyOps(t, server, 117, protocol.LinkRemove{Ctx: kubeContext, ID: linkID})
	kub39AssertApply(t, reply, 117, 1)
}

type kub39PlayerBuildAck struct {
	OK       bool     `json:"ok"`
	Kept     bool     `json:"kept"`
	Valid    bool     `json:"valid"`
	Message  string   `json:"message"`
	Messages []string `json:"messages"`
	Error    string   `json:"error"`
}

func kub39PlayerBuild(t *testing.T, server *Server, payload map[string]any) kub39PlayerBuildAck {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal build payload: %v", err)
	}
	response, err := server.Execute("/kt-oracle-player-build " + string(raw))
	if err != nil {
		t.Fatalf("player build command: %v", err)
	}
	var ack kub39PlayerBuildAck
	if err := json.Unmarshal([]byte(strings.TrimSpace(response)), &ack); err != nil {
		t.Fatalf("parse player build ack %q: %v", response, err)
	}
	if !ack.OK {
		t.Fatalf("player build command failed: %s", ack.Error)
	}
	return ack
}

func kub39DestroyEntity(t *testing.T, server *Server, ctx, key string) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"ctx": ctx, "key": key})
	if err != nil {
		t.Fatalf("marshal destroy payload: %v", err)
	}
	response, err := server.Execute("/kt-oracle-entity-destroy " + string(raw))
	if err != nil {
		t.Fatalf("destroy entity command: %v", err)
	}
	var ack struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(response)), &ack); err != nil {
		t.Fatalf("parse destroy ack %q: %v", response, err)
	}
	if !ack.OK {
		t.Fatalf("destroy entity command failed: %s", ack.Error)
	}
}

func kub39AssertEntity(t *testing.T, got oracle.Entity, want protocol.EntUpsert) {
	t.Helper()
	if got.Key != want.Key || got.Proto != want.Proto ||
		got.Position.X != want.Pos.X || got.Position.Y != want.Pos.Y ||
		got.Dir != want.Dir || got.Label != want.Label || got.Status != want.Status ||
		strings.Join(got.Badges, "\x00") != strings.Join(want.Badges, "\x00") ||
		!kub39EqualStringMap(got.Tags, want.Tags) {
		t.Fatalf("entity = %+v, want %+v", got, want)
	}
}

func kub39EqualStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

func kub39ApplyOps(t *testing.T, server *Server, seq uint64, ops ...protocol.Op) protocol.ApplyReply {
	t.Helper()
	payload, err := protocol.Encode(protocol.NewEnvelope(seq, ops...))
	if err != nil {
		t.Fatalf("encode envelope: %v", err)
	}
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

func kub39AssertApply(t *testing.T, reply protocol.ApplyReply, seq uint64, applied int) {
	t.Helper()
	if reply.Seq != seq || reply.Applied != applied || len(reply.Errors) != 0 {
		t.Fatalf("apply reply = %+v, want seq=%d applied=%d", reply, seq, applied)
	}
}

func kub39DumpSnapshot(t *testing.T, server *Server, ctx string) oracle.Snapshot {
	t.Helper()
	got, err := server.Dump(ctx)
	if err != nil {
		t.Fatalf("dump %s: %v", ctx, err)
	}
	return got
}
