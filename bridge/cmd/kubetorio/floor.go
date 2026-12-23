package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/floor"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
	"github.com/ab2525/kubetorio/bridge/internal/world"
)

// floorInterval is how often the bridge reads the snapshot file and checks
// that Factorio is still there.
const floorInterval = time.Second

type floorBridge struct {
	path       string
	started    time.Time
	last       *floor.Snapshot // the last good one, nil before the first
	reconciler *world.Reconciler
	stdout     io.Writer
	said       string
}

// runFloor keeps the factory floor in step with the snapshot file at path. It
// never touches Kubernetes.
//
// It does not call /kt-poll: the floor takes nothing from the game, and
// polling would take events from a cluster's bridge on the same server.
// ponytail: with no other bridge the mod's outbox keeps its few player events;
// drain it here if that ever grows large.
func runFloor(ctx context.Context, client *rcon.Client, hello protocol.Hello, path string, stdout io.Writer) error {
	f := &floorBridge{path: path, started: time.Now(), stdout: stdout}
	f.reset(hello)
	ticker := time.NewTicker(floorInterval)
	defer ticker.Stop()

	var err error
	for {
		if err != nil {
			err = f.reconnect(ctx, client)
		}
		if err == nil {
			err = f.step(ctx, client, time.Now())
		}
		if err != nil && ctx.Err() == nil {
			f.say(fmt.Sprintf("floor: lost Factorio, reconnecting: %v", err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (f *floorBridge) reconnect(ctx context.Context, client *rcon.Client) error {
	if err := client.Reconnect(ctx); err != nil {
		return err
	}
	hello, _, err := fetchHello(client)
	if err != nil {
		return err
	}
	if err := hello.CheckCompatible(); err != nil {
		return err
	}
	f.reset(hello)
	return nil
}

// reset forgets what Factorio shows, since a restart may have loaded an older
// save. The next picture is then sent whole.
func (f *floorBridge) reset(hello protocol.Hello) {
	f.reconciler = world.New(world.WithStatusDebounce(0))
	f.reconciler.SetGeneration(floor.Ctx, hello.Generations[floor.Ctx])
}

// step reads the file once and sends what changed. An error means the
// connection to Factorio can no longer be trusted.
func (f *floorBridge) step(ctx context.Context, client world.Executor, now time.Time) error {
	state := "floor: drawing " + f.path
	snapshot, loadErr := floor.Load(f.path)
	if loadErr == nil {
		f.last = snapshot
	} else {
		state = fmt.Sprintf("%v; keeping the last picture", loadErr)
	}

	var plan world.Plan
	if f.last == nil {
		// With no picture of our own, leave the one in the save alone: a full
		// plan would sweep it away. Only the plaza text can say it is old.
		label := "Factory floor: NO SNAPSHOT since " + floor.FormatTime(f.started)
		plan.Ctx = floor.Ctx
		if f.reconciler.Observed(floor.Ctx).SurfaceLabel != label {
			plan.Ops = []protocol.Op{protocol.SurfaceEnsure{Ctx: floor.Ctx, Label: label}}
		}
	} else {
		desired := floor.Render(floor.Ctx, f.last)
		stale := f.last.Stale(now)
		if stale || loadErr != nil {
			floor.MarkOld(&desired, f.last.At)
		}
		if stale && loadErr == nil {
			state = fmt.Sprintf("floor: %s is old, written %s", f.path, floor.FormatTime(f.last.At))
		}
		var err error
		if plan, err = f.reconciler.PlanAt(desired, now); err != nil {
			return err
		}
	}

	if plan.Empty() {
		// Nothing to send, so ask for a sign of life: a restart drops the
		// connection, and the picture must be sent again after one.
		if _, err := client.Execute("/kt-hello"); err != nil {
			return err
		}
	} else if result, err := f.reconciler.Apply(ctx, client, plan); errors.Is(err, world.ErrApplyReply) {
		// Factorio is there but refused an op. The next step sends it all again.
		state = "floor: apply: " + formatApplyErrors(result.Errors)
	} else if err != nil {
		return err
	}
	f.say(state)
	return nil
}

// say prints a line only when it differs from the one before.
func (f *floorBridge) say(line string) {
	if line != f.said {
		fmt.Fprintln(f.stdout, line)
		f.said = line
	}
}
