package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/floor"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/world"
)

// fakeMod acknowledges every op and records it.
type fakeMod struct {
	ops  []protocol.Op
	down bool
}

func (m *fakeMod) Execute(command string) (string, error) {
	if m.down {
		return "", errors.New("connection reset")
	}
	payload, ok := strings.CutPrefix(command, world.ApplyCommand+" ")
	if !ok {
		return "{}", nil
	}
	envelope, err := protocol.Decode(payload)
	if err != nil {
		return "", err
	}
	m.ops = append(m.ops, envelope.Ops...)
	reply, err := json.Marshal(protocol.ApplyReply{Seq: envelope.Seq, Applied: len(envelope.Ops)})
	return string(reply), err
}

func TestFloorStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "floor.json")
	start := time.Date(2026, 12, 23, 6, 30, 0, 0, time.UTC)
	write := func(at time.Time, item string) {
		t.Helper()
		body := `{"v":1,"project":"RAD","at":"` + at.Format(time.RFC3339) + `",` +
			`"stations":[{"id":"build","count":1},{"id":"desk"},{"id":"intake"},{"id":"ready"},{"id":"review"},{"id":"ship"}],` +
			`"items":[{"key":"` + item + `","station":"build"}]}`
		if item == "" {
			body = "{"
		}
		if err := os.WriteFile(path+".tmp", []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}

	mod := &fakeMod{}
	f := &floorBridge{path: path, started: start, stdout: io.Discard}
	f.reset(protocol.Hello{Generations: map[string]uint64{floor.Ctx: 7}})
	step := func(now time.Time) []protocol.Op {
		t.Helper()
		mod.ops = nil
		if err := f.step(context.Background(), mod, now); err != nil {
			t.Fatal(err)
		}
		return mod.ops
	}
	// marked checks that ops only say the picture is old, or only take that back.
	marked := func(ops []protocol.Op, old bool) {
		t.Helper()
		if len(ops) != 7 {
			t.Fatalf("got %d ops, want the surface and six stations: %v", len(ops), ops)
		}
		label, caption := "RAD factory floor", ""
		if old {
			label += ": OLD PICTURE, not updated since 2026-12-23 06:30 UTC"
			caption = "OLD since Dec 23 06:30 UTC"
		}
		if op, ok := ops[0].(protocol.SurfaceEnsure); !ok || op.Label != label {
			t.Fatalf("surface op = %#v, want label %q", ops[0], label)
		}
		for _, op := range ops[1:] {
			if zone, ok := op.(protocol.ZoneUpsert); !ok || zone.Caption != caption {
				t.Fatalf("op = %#v, want a station with caption %q", op, caption)
			}
		}
	}

	// With no snapshot yet, nothing may sweep the picture in the save away.
	ops := step(start)
	if len(ops) != 1 || ops[0] != (protocol.SurfaceEnsure{
		Ctx: "factory-floor", Label: "Factory floor: NO SNAPSHOT since 2026-12-23 06:30 UTC",
	}) {
		t.Fatalf("without a snapshot sent %#v", ops)
	}
	if ops := step(start); len(ops) != 0 {
		t.Fatalf("repeated it: %#v", ops)
	}

	// The first picture goes whole, above the generation in the save.
	write(start, "RAD-1")
	ops = step(start)
	if begin, ok := ops[0].(protocol.ResyncBegin); !ok || begin.Generation != 8 {
		t.Fatalf("first op = %#v, want resync.begin generation 8", ops[0])
	}
	if ops := step(start.Add(floor.StaleAfter)); len(ops) != 0 {
		t.Fatalf("an unchanged floor sent %#v", ops)
	}

	// Stale, then fresh again with the same floor.
	marked(step(start.Add(floor.StaleAfter+time.Second)), true)
	now := start.Add(2 * floor.StaleAfter)
	write(now, "RAD-1")
	marked(step(now), false)

	// A replaced file sends only the change.
	write(start, "RAD-2")
	ops = step(start)
	if len(ops) != 1 {
		t.Fatalf("one new ticket sent %#v", ops)
	}
	if entity, ok := ops[0].(protocol.EntUpsert); !ok || entity.Label != "RAD-2" {
		t.Fatalf("one new ticket sent %#v", ops[0])
	}

	// Broken, then missing, then good.
	write(start, "")
	marked(step(start), true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if ops := step(start); len(ops) != 0 {
		t.Fatalf("still unreadable, yet sent %#v", ops)
	}
	write(start, "RAD-2")
	marked(step(start), false)

	// Lost Factorio shows even with nothing to send; after it the picture goes whole.
	mod.down = true
	if err := f.step(context.Background(), mod, start); err == nil {
		t.Fatal("a dead connection went unnoticed")
	}
	mod.down = false
	f.reset(protocol.Hello{})
	if ops := step(start); len(ops) == 0 || ops[0] != (protocol.ResyncBegin{Ctx: floor.Ctx, Generation: 1}) {
		t.Fatalf("after a restart sent %#v", ops)
	}
}

func TestFloorAndClusterStayApart(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, []byte("contexts: [{name: "+floor.Ctx+"}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runLive(context.Background(), nil, protocol.Hello{}, liveOptions{configPath: config}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("a cluster named %s gave %v", floor.Ctx, err)
	}
	err = runCommand([]string{"--floor", "floor.json", "--config", config}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "together") {
		t.Fatalf("--floor with --config gave %v", err)
	}
}
