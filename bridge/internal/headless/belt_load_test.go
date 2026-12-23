package headless

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
)

// TestHeadlessRAD51BeltLoad covers belt.load: load, reload, change, cap and
// remove. The items are sprites, so no real item may ever exist.
func TestHeadlessRAD51BeltLoad(t *testing.T) {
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

	const kubeContext = "belt-load"
	lua := func(code string) string {
		t.Helper()
		out, err := server.Execute("/silent-command " + code)
		if err != nil {
			t.Fatalf("lua %q: %v", code, err)
		}
		return strings.TrimSpace(out)
	}
	// The first Lua command only answers with the achievements warning.
	lua("rcon.print(1)")

	const itemSprites = `local n, x = 0, "" for _, o in pairs(rendering.get_all_objects("kubetorio")) do ` +
		`if o.type == "sprite" and o.sprite:find("^item/") then n = n + 1 x = x .. serpent.line(o.target.offset) end end `
	load := func(items ...string) protocol.BeltLoad {
		return protocol.BeltLoad{Ctx: kubeContext, Key: "belt/feed", Items: items}
	}
	assertItems := func(want ...string) oracle.Snapshot {
		t.Helper()
		snapshot := kub39DumpSnapshot(t, server, kubeContext)
		if got := strings.Join(snapshot.Entities["belt/feed"].Items, ","); got != strings.Join(want, ",") {
			t.Fatalf("belt items = %s, want %v", got, want)
		}
		if got := lua(itemSprites + "rcon.print(n)"); got != strconv.Itoa(len(want)) {
			t.Fatalf("item sprites = %s, want %d", got, len(want))
		}
		// Neither the ground nor the belt's own lines ever hold a real item.
		if got := lua(`local n = 0 local s = game.surfaces["kt:belt-load"] ` +
			`n = n + s.count_entities_filtered{type = "item-entity"} ` +
			`for _, b in pairs(s.find_entities_filtered{name = "kt-belt"}) do n = n + b.get_item_count() end rcon.print(n)`); got != "0" {
			t.Fatalf("real items in the world = %s, want 0", got)
		}
		return snapshot
	}

	belt := protocol.EntUpsert{
		Ctx: kubeContext, Key: "belt/feed", Proto: "kt-belt",
		Pos: protocol.Position{X: 12.5, Y: -7.5}, Dir: 4,
	}
	pod := protocol.EntUpsert{
		Ctx: kubeContext, Key: "pod/a", Proto: "kt-pod",
		Pos: protocol.Position{X: 4.5, Y: -7.5},
	}
	kub39AssertApply(t, kub39ApplyOps(t, server, 1,
		protocol.SurfaceEnsure{Ctx: kubeContext, Label: "Belt Load"}, belt, pod), 1, 3)
	assertItems()

	// Load, then reload the same list: nothing changes, not even the sprites.
	const spriteIDs = `local ids = {} for _, o in pairs(rendering.get_all_objects("kubetorio")) do ` +
		`if o.type == "sprite" then ids[#ids + 1] = o.id end end table.sort(ids) rcon.print(table.concat(ids, ","))`
	kub39AssertApply(t, kub39ApplyOps(t, server, 2, load("iron-plate", "copper-plate", "iron-plate")), 2, 1)
	loaded := assertItems("iron-plate", "copper-plate", "iron-plate")
	ids := lua(spriteIDs)
	kub39AssertApply(t, kub39ApplyOps(t, server, 3, load("iron-plate", "copper-plate", "iron-plate")), 3, 1)
	if err := oracle.Compare(assertItems("iron-plate", "copper-plate", "iron-plate"), loaded); err != nil {
		t.Fatalf("reload changed the dump: %v", err)
	}
	if got := lua(spriteIDs); got != ids {
		t.Fatalf("reload redrew the items: ids %s, want %s", got, ids)
	}

	// The items ride: their offsets change as ticks pass (each RCON command
	// runs at least one tick, even while the empty server is paused).
	before := lua(itemSprites + "rcon.print(x)")
	for i := 0; i < 4; i++ {
		lua("rcon.print(game.tick)")
	}
	if after := lua(itemSprites + "rcon.print(x)"); after == before {
		t.Fatalf("items did not move: %s", after)
	}

	// Items that drop out of the list leave.
	kub39AssertApply(t, kub39ApplyOps(t, server, 4, load("copper-plate", "coal")), 4, 1)
	assertItems("copper-plate", "coal")

	// Moving a belt replaces the entity but keeps its load.
	belt.Pos.X = 16.5
	kub39AssertApply(t, kub39ApplyOps(t, server, 5, belt), 5, 1)
	assertItems("copper-plate", "coal")

	// Bad requests are reported and leave the load alone.
	reply := kub39ApplyOps(t, server, 6,
		load("no-such-item"),
		protocol.BeltLoad{Ctx: kubeContext, Key: "pod/a", Items: []string{"coal"}},
		protocol.BeltLoad{Ctx: kubeContext, Key: "belt/none", Items: []string{"coal"}})
	if reply.Applied != 0 || len(reply.Errors) != 3 {
		t.Fatalf("bad belt.load reply = %+v, want 3 errors", reply)
	}
	assertItems("copper-plate", "coal")

	// Above the cap the first 8 are shown and the reply says so.
	coal := strings.Split(strings.TrimSuffix(strings.Repeat("coal,", 10), ","), ",")
	reply = kub39ApplyOps(t, server, 7, load(coal...))
	if len(reply.Errors) != 1 || !strings.Contains(reply.Errors[0].Message, "wants 10 items; showing the cap of 8") {
		t.Fatalf("over-cap reply = %+v", reply)
	}
	assertItems(coal[:8]...)

	// An empty load clears the belt; removing a loaded belt leaves nothing.
	kub39AssertApply(t, kub39ApplyOps(t, server, 8, load()), 8, 1)
	assertItems()
	kub39AssertApply(t, kub39ApplyOps(t, server, 9, load("coal"),
		protocol.EntRemove{Ctx: kubeContext, Key: "belt/feed"}), 9, 2)
	assertItems()
	// A new belt under the same key starts empty.
	kub39AssertApply(t, kub39ApplyOps(t, server, 10, belt), 10, 1)
	assertItems()
}
