package headless

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/floor"
	"github.com/ab2525/kubetorio/bridge/internal/oracle"
)

// TestHeadlessRAD54Floor runs the bridge from a snapshot file through a stale,
// a fresh and a broken file, and through a Factorio that lost its world.
func TestHeadlessRAD54Floor(t *testing.T) {
	if testing.Short() {
		t.Skip("headless integration test skipped in short mode")
	}
	if os.Getenv("KUBETORIO_FACTORIO_IMAGE") == "" {
		t.Skip("set KUBETORIO_FACTORIO_IMAGE to run the headless integration test")
	}

	root := repositoryRoot()
	example, err := os.ReadFile(filepath.Join(root, "bridge", "internal", "floor", "testdata", "floor-snapshot-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	binary := kub42BridgeBinary(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	server, err := Start(ctx, Options{
		ModZip:         filepath.Join(root, "dist", "kubetorio_"+modVersion(t, root)+".zip"),
		StartupTimeout: 90 * time.Second,
	})
	if err != nil {
		t.Fatalf("start headless server: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })

	path := filepath.Join(t.TempDir(), "floor.json")
	replace := func(content string) {
		t.Helper()
		if err := os.WriteFile(path+".tmp", []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	// An hour ahead stays fresh for the whole test.
	fresh := strings.Replace(string(example), "2026-12-23T06:30:00Z", time.Now().Add(time.Hour).UTC().Format(time.RFC3339), 1)

	replace(string(example))
	var output bytes.Buffer
	bridge := exec.CommandContext(ctx, binary, "run", "--floor", path,
		"--rcon-addr", server.Addr, "--rcon-password", defaultPassword)
	// No Kubernetes to find.
	bridge.Env = []string{"HOME=" + t.TempDir(), "KUBECONFIG=/nonexistent"}
	bridge.Stdout, bridge.Stderr = &output, &output
	if err := bridge.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = bridge.Process.Kill()
		_ = bridge.Wait()
		if t.Failed() {
			t.Logf("bridge output:\n%s", output.String())
		}
	})

	// shows waits until the game shows ticket at build, marked old or not.
	shows := func(ticket string, old bool) oracle.Snapshot {
		t.Helper()
		var got oracle.Snapshot
		var err error
		for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if got, err = server.Dump(floor.Ctx); err != nil || got.Surface == nil || len(got.Zones) != 6 {
				continue
			}
			caption := got.Zones["station/build"].Caption
			if got.Entities["item/build/000"].Label == ticket &&
				strings.Contains(got.Surface.Label, "OLD PICTURE") == old && (caption != nil) == old &&
				(!old || strings.HasPrefix(caption.Text, "OLD since ") && strings.HasSuffix(caption.Text, " UTC")) {
				return got
			}
		}
		t.Fatalf("the floor never showed %s, old %v: %v, surface %+v, build %+v",
			ticket, old, err, got.Surface, got.Zones["station/build"])
		return got
	}

	entities := len(shows("RAD-12", true).Entities) // the example is long past
	replace(fresh)
	shows("RAD-12", false)
	replace(strings.ReplaceAll(fresh, "RAD-12", "RAD-13"))
	shows("RAD-13", false)
	replace("{")
	if got := len(shows("RAD-13", true).Entities); got != entities {
		t.Fatalf("a broken file left %d entities, want %d", got, entities)
	}
	replace(fresh)
	shows("RAD-12", false)

	// Kill, not stop: Factorio does not save, and comes back with no floor.
	for _, action := range []string{"kill", "start"} {
		if out, err := exec.CommandContext(ctx, server.docker, action, server.container).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v\n%s", action, err, out)
		}
	}
	reconnectCtx, cancelReconnect := context.WithTimeout(ctx, 90*time.Second)
	defer cancelReconnect()
	if err := server.client.Reconnect(reconnectCtx); err != nil {
		t.Fatal(err)
	}
	if got := len(shows("RAD-12", false).Entities); got != entities {
		t.Fatalf("after a restart %d entities, want %d", got, entities)
	}
}
