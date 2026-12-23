package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/fixture"
	"github.com/ab2525/kubetorio/bridge/internal/floor"
	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/world"
)

// opsHook makes the mod list the ops it was sent, so a test can tell that
// nothing else arrived. /kt-test-ops returns the list and clears it.
const opsHook = `
do
  local seen = {}
  for name, handler in pairs(op_handlers) do
    op_handlers[name] = function(op)
      seen[#seen + 1] = name .. " " .. (op.key or op.id or op.ctx)
      return handler(op)
    end
  end
  commands.add_command("kt-test-ops", "", function()
    rcon.print(table.concat(seen, "\n"))
    seen = {}
  end)
end
`

// TestHeadlessRAD54Floor proves the whole path from the snapshot file through
// the bridge and the mod to the world: the contract's example, one moved
// ticket, a file that goes stale, a broken one, and a restarted Factorio.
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
	hook := filepath.Join(t.TempDir(), "ops.lua")
	if err := os.WriteFile(hook, []byte(opsHook), 0o600); err != nil {
		t.Fatal(err)
	}
	server, err := Start(ctx, Options{
		ModZip:         filepath.Join(root, "dist", "kubetorio_"+modVersion(t, root)+".zip"),
		TestHookFile:   hook,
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
	edit := func(content, old, new string) string {
		t.Helper()
		if strings.Count(content, old) != 1 {
			t.Fatalf("want %q once in:\n%s", old, content)
		}
		return strings.Replace(content, old, new, 1)
	}
	writtenAt := func(content string, at time.Time) string {
		t.Helper()
		return edit(content, "2026-12-23T06:30:00Z", at.UTC().Format(time.RFC3339))
	}
	moved := edit(edit(string(example), `"RAD-12", "station": "build"`, `"RAD-12", "station": "review"`), `"count": 3`, `"count": 2`)
	moved = edit(moved, `"label": "Review", "count": 0`, `"label": "Review", "count": 1`)
	// An hour ahead stays fresh for the whole test.
	later := time.Now().Add(time.Hour)
	fresh, movedFresh := writtenAt(string(example), later), writtenAt(moved, later)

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

	// shows waits until the game shows exactly the floor in content: every
	// station, item, worker and belt load, marked old or not.
	shows := func(content string, old bool) oracle.Snapshot {
		t.Helper()
		snapshot, err := floor.Decode(strings.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		drawn := floor.Render(floor.Ctx, snapshot)
		if old {
			floor.MarkOld(&drawn, snapshot.At)
		}
		want, err := fixture.World{Ctx: drawn.Ctx, Label: drawn.Label, Zones: drawn.Zones, Entities: drawn.Entities}.ExpectedSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		for _, load := range drawn.Loads {
			belt := want.Entities[load.Key]
			belt.Items = load.Items
			want.Entities[load.Key] = belt
		}

		compare := func(got oracle.Snapshot) error {
			// Everything must belong to the generation the world is at.
			want.Generation = got.Generation
			for key, entity := range want.Entities {
				entity.Gen = got.Generation
				want.Entities[key] = entity
			}
			for id, zone := range want.Zones {
				zone.Gen = got.Generation
				want.Zones[id] = zone
			}
			if got.Surface == nil || got.Surface.Label != drawn.Label {
				return fmt.Errorf("surface = %+v, want label %q", got.Surface, drawn.Label)
			}
			for _, zone := range drawn.Zones {
				caption := ""
				if c := got.Zones[zone.ID].Caption; c != nil {
					caption = c.Text
				}
				if caption != zone.Caption {
					return fmt.Errorf("%s caption = %q, want %q", zone.ID, caption, zone.Caption)
				}
			}
			return oracle.Compare(got, want)
		}
		for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			var got oracle.Snapshot
			if got, err = server.Dump(floor.Ctx); err == nil {
				if err = compare(got); err == nil {
					return got
				}
			}
		}
		t.Fatalf("the floor never showed the file, old %v: %v", old, err)
		return oracle.Snapshot{}
	}
	// arrived lists the ops the mod was sent since the last call.
	arrived := func() []string {
		t.Helper()
		out, err := server.Execute("/kt-test-ops")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(out), "\n")
	}

	// The example is long past, so it shows as old. Spell out what the contract
	// says is on it, apart from what the renderer makes of it.
	got := shows(string(example), true)
	riding := 0
	for key, entity := range got.Entities {
		if strings.HasPrefix(key, "belt/ready-build/") {
			riding += len(entity.Items)
		}
	}
	if len(got.Zones) != 6 || got.Zones["station/build"].Label != "Build: 3" ||
		got.Entities["item/build/000"].Label != "RAD-12" ||
		got.Entities["worker/build/00"].Label != "claude-code working on RAD-12" || riding != 7 {
		t.Fatalf("the example is not on the floor: %d belt items, zones %+v", riding, got.Zones)
	}
	replace(fresh)
	shows(fresh, false)

	// One ticket moves from build to review, and nothing else is sent.
	arrived()
	replace(movedFresh)
	shows(movedFresh, false)
	want := []string{
		"zone.upsert station/build", "zone.upsert station/review",
		"ent.upsert item/review/000", "ent.remove item/build/000",
	}
	if got := arrived(); !slices.Equal(got, want) {
		t.Fatalf("one moved ticket sent %q, want %q", got, want)
	}

	// The writer stops: the same file turns old while it lies there.
	aging := writtenAt(moved, time.Now().Add(20*time.Second-floor.StaleAfter))
	replace(aging)
	shows(aging, false)
	shows(aging, true)
	replace(movedFresh)
	shows(movedFresh, false)

	replace("{")
	shows(movedFresh, true)
	replace(movedFresh)
	shows(movedFresh, false)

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
	shows(movedFresh, false)

	timeFloorUpdate(t, ctx, server)
}

// timeFloorUpdate logs how long one update of a floor with 500 items takes,
// from reading the file to the mod's last reply. The numbers on record are in
// docs/DECISIONS.md. It sets no limit: a shared runner's speed is not ours.
func timeFloorUpdate(t *testing.T, ctx context.Context, server *Server) {
	t.Helper()
	now := time.Now().UTC()
	stations := []string{"intake", "ready", "build", "review", "ship"}
	var items []map[string]any
	for n := 0; n < 500; n++ {
		items = append(items, map[string]any{
			"key": fmt.Sprintf("RAD-%d", n), "station": stations[n%len(stations)], "since": now.Add(time.Duration(n-500) * time.Minute),
		})
	}
	snapshot := map[string]any{"v": floor.Version, "project": "RAD", "at": now, "items": items}

	const kubeContext = "floor-500"
	path := filepath.Join(t.TempDir(), "floor.json")
	reconciler := world.New(world.WithStatusDebounce(0))
	update := func(name string) {
		t.Helper()
		counts := map[any]int{}
		for _, item := range items {
			counts[item["station"]]++
		}
		listed := []map[string]any{{"id": "desk"}}
		for _, id := range stations {
			listed = append(listed, map[string]any{"id": id, "count": counts[id]})
		}
		snapshot["stations"] = listed
		content, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		// The same calls as the bridge's step.
		start := time.Now()
		loaded, err := floor.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := reconciler.Plan(floor.Render(kubeContext, loaded))
		if err != nil {
			t.Fatal(err)
		}
		result, err := reconciler.Apply(ctx, server, plan)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("500 items, %s: %v, %d ops in %d commands", name, time.Since(start).Round(time.Millisecond), result.Applied, result.Commands)
	}

	update("whole floor")
	// The newest at build leaves one slot; the oldest moves the whole pile up.
	items[497]["station"], items[497]["since"] = "ship", now
	update("newest ticket moved")
	items[2]["station"], items[2]["since"] = "ship", now
	update("oldest ticket moved")
	update("nothing changed")
}
