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

// TestHeadlessKUB49PodAppearance applies every spec 4.3 pod state and checks
// the visual treatment the mod reports through /kt-dump.
func TestHeadlessKUB49PodAppearance(t *testing.T) {
	if testing.Short() {
		t.Skip("headless integration test skipped in short mode")
	}
	if os.Getenv("KUBETORIO_FACTORIO_IMAGE") == "" {
		t.Skip("set KUBETORIO_FACTORIO_IMAGE to run the headless integration test")
	}

	root := repositoryRoot()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	server, err := Start(ctx, Options{
		ModZip:         filepath.Join(root, "dist", "kubetorio_"+modVersion(t, root)+".zip"),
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

	const kubeContext = "pod-appearance"
	reply := kub39ApplyOps(t, server, 1,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Pod Appearance"},
	)
	kub39AssertApply(t, reply, 1, 1)

	entities := []protocol.EntUpsert{
		appearanceEntity("pod/ready", 0, "running", nil),
		appearanceEntity("pod/not-ready", 4, "running", []string{"not-ready"}),
		appearanceEntity("pod/unscheduled", 8, "pending", []string{"pending"}),
		appearanceEntity("pod/waiting", 12, "pending", []string{"waiting"}),
		appearanceEntity("pod/image-error", 16, "pending", []string{"image-error"}),
		appearanceEntity("pod/crash-loop", 20, "running", []string{"crash-loop", "restarts-3", "containers-2"}),
		appearanceEntity("pod/oom", 24, "running", []string{"oom", "restarts-4"}),
		appearanceEntity("pod/terminating", 28, "terminating", []string{"terminating"}),
		appearanceEntity("pod/succeeded", 32, "succeeded", []string{"succeeded"}),
		appearanceEntity("pod/failed", 36, "failed", []string{"failed"}),
		appearanceEntity("pod/rollout", 40, "running", []string{"new-revision"}),
		appearanceEntity("pod/disposable", 44, "pending", []string{"pending", "crash-loop", "restarts-2"}),
	}
	ops := make([]protocol.Op, 0, len(entities))
	for _, entity := range entities {
		ops = append(ops, entity)
	}
	reply = kub39ApplyOps(t, server, 2, ops...)
	kub39AssertApply(t, reply, 2, len(ops))

	snapshot := kub39DumpSnapshot(t, server, kubeContext)

	ready := snapshot.Entities["pod/ready"].Appearance
	if ready == nil || !ready.Working || ready.Mode != "working" || ready.DisabledByScript {
		t.Fatalf("running ready appearance = %+v", ready)
	}

	notReady := snapshot.Entities["pod/not-ready"].Appearance
	if notReady == nil || notReady.Working || !notReady.DisabledByScript ||
		!containsVisual(notReady.BadgeSprites, "kt-badge-not-ready") {
		t.Fatalf("running not-ready appearance = %+v", notReady)
	}

	unscheduled := snapshot.Entities["pod/unscheduled"].Appearance
	if unscheduled == nil || !unscheduled.Ghost || !unscheduled.RenderIDs.Ghost {
		t.Fatalf("unscheduled appearance = %+v", unscheduled)
	}

	waiting := snapshot.Entities["pod/waiting"].Appearance
	if waiting == nil || waiting.Ghost || !containsVisual(waiting.BadgeSprites, "kt-badge-waiting") {
		t.Fatalf("pending pulling appearance = %+v", waiting)
	}

	imageError := snapshot.Entities["pod/image-error"].Appearance
	if imageError == nil || !containsVisual(imageError.BadgeSprites, "kt-badge-image-error") {
		t.Fatalf("image pull failure appearance = %+v", imageError)
	}

	crashLoop := snapshot.Entities["pod/crash-loop"].Appearance
	if crashLoop == nil || !crashLoop.Fire || !crashLoop.RenderIDs.Fire ||
		crashLoop.RestartCount != 3 || crashLoop.RenderIDs.Restart == 0 ||
		!containsVisual(crashLoop.BadgeSprites, "kt-badge-crash-loop") ||
		!containsVisual(crashLoop.BadgeSprites, "kt-badge-container") {
		t.Fatalf("crash-loop appearance = %+v", crashLoop)
	}

	oom := snapshot.Entities["pod/oom"].Appearance
	if oom == nil || !oom.Explosion || oom.Explosions != 1 ||
		oom.RestartCount != 4 || !oom.Working {
		t.Fatalf("OOM appearance = %+v", oom)
	}

	terminating := snapshot.Entities["pod/terminating"].Appearance
	if terminating == nil || !terminating.Deconstructing ||
		!containsVisual(terminating.BadgeSprites, "kt-badge-terminating") {
		t.Fatalf("terminating appearance = %+v", terminating)
	}

	succeeded := snapshot.Entities["pod/succeeded"].Appearance
	if succeeded == nil || succeeded.Mode != "dark" || succeeded.RenderIDs.Dark == 0 {
		t.Fatalf("succeeded appearance = %+v", succeeded)
	}
	failed := snapshot.Entities["pod/failed"].Appearance
	if failed == nil || failed.Mode != "dark" || failed.RenderIDs.Dark == 0 {
		t.Fatalf("failed appearance = %+v", failed)
	}

	rollout := snapshot.Entities["pod/rollout"].Appearance
	if rollout == nil || !rollout.Tinted || rollout.Tint == nil ||
		rollout.RenderIDs.Tint == 0 || !rollout.Working {
		t.Fatalf("rollout appearance = %+v", rollout)
	}

	// Re-applying an identical state must not redraw or re-trigger the
	// one-off explosion: the oracle must be idempotent for visuals too.
	reply = kub39ApplyOps(t, server, 3, entities[6])
	kub39AssertApply(t, reply, 3, 1)
	again := kub39DumpSnapshot(t, server, kubeContext)
	oomAgain := again.Entities["pod/oom"].Appearance
	if oomAgain == nil || oomAgain.Explosions != 1 {
		t.Fatalf("repeated OOM observation fired again: %+v", oomAgain)
	}
	if !reflectDeepEqualAppearance(again.Entities["pod/ready"].Appearance, ready) ||
		!reflectDeepEqualAppearance(again.Entities["pod/crash-loop"].Appearance, crashLoop) {
		t.Fatal("identical re-apply changed visual render objects")
	}

	// Clearing the semantic badges clears the corresponding effects too.
	reply = kub39ApplyOps(t, server, 4,
		protocol.EntStatus{Ctx: kubeContext, Key: "pod/terminating", Status: "running", Badges: []string{}},
		protocol.EntStatus{Ctx: kubeContext, Key: "pod/crash-loop", Status: "running", Badges: []string{}},
	)
	kub39AssertApply(t, reply, 4, 2)
	cleared := kub39DumpSnapshot(t, server, kubeContext)
	if term := cleared.Entities["pod/terminating"].Appearance; term == nil || term.Deconstructing {
		t.Fatalf("terminating overlay did not clear: %+v", term)
	}
	if fire := cleared.Entities["pod/crash-loop"].Appearance; fire == nil || fire.Fire {
		t.Fatalf("crash-loop fire did not clear: %+v", fire)
	}

	// Destruction outside ent.remove must clean up the same cosmetic objects.
	disposable := snapshot.Entities["pod/disposable"].Appearance
	if disposable == nil || !disposable.Ghost || !disposable.Fire {
		t.Fatalf("disposable effects were not created: %+v", disposable)
	}
	destroyed := kub49DestroyEntity(t, server, kubeContext, "pod/disposable")
	if !destroyed.OK {
		t.Fatalf("destroy entity failed: %+v", destroyed)
	}
	cosmetics := kub49CosmeticCount(t, server, kubeContext, 44, 0, 3)
	if cosmetics.Fire != 0 || cosmetics.Ghosts != 0 {
		t.Fatalf("external destroy left cosmetic entities: %+v", cosmetics)
	}
	if _, exists := kub39DumpSnapshot(t, server, kubeContext).Entities["pod/disposable"]; exists {
		t.Fatal("externally destroyed entity is still tracked")
	}
}

func appearanceEntity(key string, x float64, status string, badges []string) protocol.EntUpsert {
	return protocol.EntUpsert{
		Ctx:    "pod-appearance",
		Key:    key,
		Proto:  "kt-pod-1",
		Pos:    protocol.Position{X: x, Y: 0},
		Label:  key,
		Status: status,
		Badges: badges,
		Tags:   map[string]string{"namespace": "demo"},
	}
}

type kub49DestroyAck struct {
	OK                bool   `json:"ok"`
	AppearanceCleared bool   `json:"appearance_cleared"`
	FireValid         bool   `json:"fire_valid"`
	GhostValid        bool   `json:"ghost_valid"`
	Error             string `json:"error"`
}

func kub49DestroyEntity(t *testing.T, server *Server, ctx, key string) kub49DestroyAck {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"ctx": ctx, "key": key})
	if err != nil {
		t.Fatalf("marshal destroy payload: %v", err)
	}
	response, err := server.Execute("/kt-oracle-entity-destroy " + string(raw))
	if err != nil {
		t.Fatalf("destroy entity command: %v", err)
	}
	var ack kub49DestroyAck
	if err := json.Unmarshal([]byte(strings.TrimSpace(response)), &ack); err != nil {
		t.Fatalf("parse destroy ack %q: %v", response, err)
	}
	if !ack.OK {
		t.Fatalf("destroy entity command failed: %s", ack.Error)
	}
	return ack
}

type kub49CosmeticAck struct {
	OK     bool   `json:"ok"`
	Fire   int    `json:"fire"`
	Ghosts int    `json:"ghosts"`
	Error  string `json:"error"`
}

func kub49CosmeticCount(t *testing.T, server *Server, ctx string, x, y, radius float64) kub49CosmeticAck {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"ctx": ctx, "x": x, "y": y, "radius": radius})
	if err != nil {
		t.Fatalf("marshal cosmetic count payload: %v", err)
	}
	response, err := server.Execute("/kt-oracle-cosmetic-count " + string(raw))
	if err != nil {
		t.Fatalf("cosmetic count command: %v", err)
	}
	var ack kub49CosmeticAck
	if err := json.Unmarshal([]byte(strings.TrimSpace(response)), &ack); err != nil {
		t.Fatalf("parse cosmetic count ack %q: %v", response, err)
	}
	if !ack.OK {
		t.Fatalf("cosmetic count command failed: %s", ack.Error)
	}
	return ack
}

func containsVisual(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func reflectDeepEqualAppearance(a, b *oracle.Appearance) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Mode != b.Mode || a.Working != b.Working || a.Ghost != b.Ghost ||
		a.Tinted != b.Tinted || a.Deconstructing != b.Deconstructing ||
		a.Fire != b.Fire || a.Explosion != b.Explosion ||
		a.Explosions != b.Explosions || a.RestartCount != b.RestartCount ||
		a.NativeStatus != b.NativeStatus || a.DisabledByScript != b.DisabledByScript ||
		a.RenderIDs.Tint != b.RenderIDs.Tint || a.RenderIDs.Dark != b.RenderIDs.Dark ||
		a.RenderIDs.Restart != b.RenderIDs.Restart || a.RenderIDs.Ghost != b.RenderIDs.Ghost ||
		a.RenderIDs.Fire != b.RenderIDs.Fire {
		return false
	}
	if len(a.BadgeSprites) != len(b.BadgeSprites) || len(a.RenderIDs.Badges) != len(b.RenderIDs.Badges) {
		return false
	}
	for i := range a.BadgeSprites {
		if a.BadgeSprites[i] != b.BadgeSprites[i] {
			return false
		}
	}
	for i := range a.RenderIDs.Badges {
		if a.RenderIDs.Badges[i] != b.RenderIDs.Badges[i] {
			return false
		}
	}
	return true
}
