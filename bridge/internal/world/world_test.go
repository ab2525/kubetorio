package world

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/render"
)

func TestDiffDesiredAgainstObserved(t *testing.T) {
	observed := Observed{
		Ctx:          "kind-dev",
		SurfaceKnown: true,
		SurfaceLabel: "Kind Dev",
		Zones: map[string]protocol.ZoneUpsert{
			"namespace/a":    {Ctx: "kind-dev", ID: "namespace/a", Kind: "namespace", Label: "old"},
			"namespace/drop": {Ctx: "kind-dev", ID: "namespace/drop", Kind: "namespace", Label: "drop"},
		},
		Entities: map[string]protocol.EntUpsert{
			"pod/a":      {Ctx: "kind-dev", Key: "pod/a", Proto: "kt-pod-1", Label: "Pod A", Status: "running", Badges: []string{}},
			"pod/status": {Ctx: "kind-dev", Key: "pod/status", Proto: "kt-pod-1", Label: "Pod Status", Status: "running", Badges: []string{}},
			"pod/gone":   {Ctx: "kind-dev", Key: "pod/gone", Proto: "kt-pod-1", Label: "Pod Gone", Status: "running", Badges: []string{}},
		},
	}
	desired := render.World{
		Ctx:   "kind-dev",
		Label: "Kind Dev",
		Zones: []protocol.ZoneUpsert{
			{Ctx: "kind-dev", ID: "namespace/a", Kind: "namespace", Label: "new"},
			{Ctx: "kind-dev", ID: "namespace/b", Kind: "namespace", Label: "added"},
		},
		Entities: []protocol.EntUpsert{
			{Ctx: "kind-dev", Key: "pod/a", Proto: "kt-pod-1", Label: "Pod A", Status: "running", Badges: []string{}},
			{Ctx: "kind-dev", Key: "pod/status", Proto: "kt-pod-1", Label: "Pod Status", Status: "pending", Badges: []string{"waiting"}},
			{Ctx: "kind-dev", Key: "pod/new", Proto: "kt-pod-2", Label: "Pod New", Status: "running", Badges: []string{}},
		},
	}

	ops := Diff(desired, observed)
	if len(ops) != 6 {
		t.Fatalf("Diff returned %d ops, want 6: %#v", len(ops), ops)
	}
	if op, ok := ops[0].(protocol.ZoneUpsert); !ok || op.ID != "namespace/a" || op.Label != "new" {
		t.Fatalf("op 0 = %#v, want changed zone upsert", ops[0])
	}
	if op, ok := ops[1].(protocol.ZoneUpsert); !ok || op.ID != "namespace/b" {
		t.Fatalf("op 1 = %#v, want new zone upsert", ops[1])
	}
	if op, ok := ops[2].(protocol.ZoneRemove); !ok || op.ID != "namespace/drop" {
		t.Fatalf("op 2 = %#v, want stale zone remove", ops[2])
	}
	if op, ok := ops[3].(protocol.EntUpsert); !ok || op.Key != "pod/new" {
		t.Fatalf("op 3 = %#v, want new entity upsert", ops[3])
	}
	if op, ok := ops[4].(protocol.EntStatus); !ok || op.Key != "pod/status" || op.Status != "pending" {
		t.Fatalf("op 4 = %#v, want status-only ent.status", ops[4])
	}
	if op, ok := ops[5].(protocol.EntRemove); !ok || op.Key != "pod/gone" {
		t.Fatalf("op 5 = %#v, want stale entity remove", ops[5])
	}

	statusOps := Diff(desired, Observed{
		Ctx:          "kind-dev",
		SurfaceKnown: true,
		SurfaceLabel: "Kind Dev",
		Zones:        zoneMap(desired.Zones),
		Entities: map[string]protocol.EntUpsert{
			"pod/status": observed.Entities["pod/status"],
		},
	})
	found := false
	for _, op := range statusOps {
		if status, ok := op.(protocol.EntStatus); ok && status.Key == "pod/status" {
			found = true
			if status.Status != "pending" || len(status.Badges) != 1 || status.Badges[0] != "waiting" {
				t.Fatalf("status op = %#v", status)
			}
		}
	}
	if !found {
		t.Fatalf("Diff did not emit status-only ent.status: %#v", statusOps)
	}
}

func TestObservedAdvancesOnlyOnErrorFreeReplies(t *testing.T) {
	rec := New()
	desired := testWorld()

	startup, err := rec.PlanAt(desired, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("PlanAt startup: %v", err)
	}
	if !startup.Resync {
		t.Fatal("first plan is not a full resync")
	}
	if op, ok := startup.Ops[0].(protocol.ResyncBegin); !ok || op.Generation != 1 {
		t.Fatalf("first op = %#v, want resync.begin generation 1", startup.Ops[0])
	}
	if op, ok := startup.Ops[len(startup.Ops)-1].(protocol.ResyncEnd); !ok || op.Generation != 1 {
		t.Fatalf("last op = %#v, want resync.end generation 1", startup.Ops[len(startup.Ops)-1])
	}
	okExec := &recordingExecutor{}
	if result, err := rec.Apply(context.Background(), okExec, startup); err != nil || !result.OK() {
		t.Fatalf("startup Apply = %+v, %v", result, err)
	}
	if rec.NeedsResync("kind-dev") {
		t.Fatal("successful startup resync still needs resync")
	}
	if got := rec.ObservedSnapshot("kind-dev"); !observedMatches(got, desired) {
		t.Fatalf("observed after startup = %+v, want desired", got)
	}
	steady, err := rec.PlanAt(desired, time.Unix(1, 0))
	if err != nil {
		t.Fatalf("steady PlanAt: %v", err)
	}
	if !steady.Empty() {
		t.Fatalf("steady plan has %d ops, want none", len(steady.Ops))
	}

	changed := testWorld()
	changed.Zones[0].Label = "changed"
	changed.Entities = changed.Entities[:1]
	normal, err := rec.PlanAt(changed, time.Unix(2, 0))
	if err != nil {
		t.Fatalf("changed PlanAt: %v", err)
	}
	if normal.Resync {
		t.Fatal("normal plan unexpectedly became a resync")
	}
	before := rec.ObservedSnapshot("kind-dev")

	failing := &recordingExecutor{failAt: 0, applyErrors: []protocol.ApplyError{{Op: 1, Message: "boom"}}}
	result, err := rec.Apply(context.Background(), failing, normal)
	if !errors.Is(err, ErrApplyReply) {
		t.Fatalf("Apply error = %v, want ErrApplyReply", err)
	}
	if result.OK() || len(result.Errors) != 1 {
		t.Fatalf("Apply result = %+v, want one op error", result)
	}
	if !rec.NeedsResync("kind-dev") {
		t.Fatal("apply reply with errors did not request a resync")
	}
	after := rec.ObservedSnapshot("kind-dev")
	if after.Zones["namespace/a"].Label != before.Zones["namespace/a"].Label {
		t.Fatal("failed reply advanced the observed zone")
	}
	if _, exists := after.Entities["pod/b"]; !exists {
		t.Fatal("failed reply advanced the observed removals")
	}

	resync, err := rec.PlanAt(changed, time.Unix(3, 0))
	if err != nil {
		t.Fatalf("resync PlanAt: %v", err)
	}
	if !resync.Resync {
		t.Fatal("plan after errors is not a full resync")
	}
	if op, ok := resync.Ops[0].(protocol.ResyncBegin); !ok || op.Generation != 2 {
		t.Fatalf("resync first op = %#v, want generation 2", resync.Ops[0])
	}
	if result, err := rec.Apply(context.Background(), &recordingExecutor{}, resync); err != nil || !result.OK() {
		t.Fatalf("recovery Apply = %+v, %v", result, err)
	}
	if !observedMatches(rec.ObservedSnapshot("kind-dev"), changed) {
		t.Fatal("successful full resync did not replace observed with desired")
	}
}

func TestStatusDebounceIsTrailingAndPerEntity(t *testing.T) {
	rec := New()
	desired := testWorld()
	syncObserved(t, rec, desired)
	base := time.Unix(100, 0)

	pending := testWorld()
	pending.Entities[0].Status = "pending"
	pending.Entities[0].Badges = []string{"waiting"}
	plan, err := rec.PlanAt(pending, base)
	if err != nil {
		t.Fatalf("PlanAt pending: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("status change was not debounced: %#v", plan.Ops)
	}
	if deadline, ok := rec.NextStatusDeadline("kind-dev"); !ok || !deadline.Equal(base.Add(DefaultStatusDebounce)) {
		t.Fatalf("deadline = %v, %v, want %v", deadline, ok, base.Add(DefaultStatusDebounce))
	}

	failed := cloneWorld(pending)
	failed.Entities[0].Status = "failed"
	failed.Entities[0].Badges = []string{"error"}
	plan, err = rec.PlanAt(failed, base.Add(100*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt failed: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("rapid status flap was not coalesced: %#v", plan.Ops)
	}
	wantDeadline := base.Add(100*time.Millisecond + DefaultStatusDebounce)
	if deadline, _ := rec.NextStatusDeadline("kind-dev"); !deadline.Equal(wantDeadline) {
		t.Fatalf("deadline after flap = %v, want %v", deadline, wantDeadline)
	}

	// Repeating the same desired status must not extend the timer.
	plan, err = rec.PlanAt(failed, base.Add(150*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt repeated: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("repeated status became an op: %#v", plan.Ops)
	}
	if deadline, _ := rec.NextStatusDeadline("kind-dev"); !deadline.Equal(wantDeadline) {
		t.Fatalf("repeated status moved deadline to %v, want %v", deadline, wantDeadline)
	}

	plan, err = rec.PlanAt(failed, base.Add(299*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt before deadline: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("status fired before deadline: %#v", plan.Ops)
	}
	plan, err = rec.PlanAt(failed, base.Add(300*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt at deadline: %v", err)
	}
	assertOnlyStatus(t, plan, "pod/a", "failed")
	if result, err := rec.Apply(context.Background(), &recordingExecutor{}, plan); err != nil || !result.OK() {
		t.Fatalf("status Apply = %+v, %v", result, err)
	}
	if _, ok := rec.NextStatusDeadline("kind-dev"); ok {
		t.Fatal("acknowledged status stayed pending")
	}

	// A second entity has an independent deadline.
	second := cloneWorld(failed)
	second.Entities[1].Status = "pending"
	second.Entities[1].Badges = []string{"waiting"}
	plan, err = rec.PlanAt(second, base.Add(350*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt second entity: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("second status was not debounced: %#v", plan.Ops)
	}
	plan, err = rec.PlanAt(second, base.Add(550*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt second deadline: %v", err)
	}
	assertOnlyStatus(t, plan, "pod/b", "pending")
	if result, err := rec.Apply(context.Background(), &recordingExecutor{}, plan); err != nil || !result.OK() {
		t.Fatalf("second status Apply = %+v, %v", result, err)
	}

	// Flapping back to the acknowledged status cancels the pending update.
	flap := cloneWorld(second)
	flap.Entities[0].Status = "running"
	flap.Entities[0].Badges = []string{}
	plan, err = rec.PlanAt(flap, base.Add(600*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt flap: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("flap did not start debounced: %#v", plan.Ops)
	}
	back := cloneWorld(flap)
	back.Entities[0].Status = "failed"
	back.Entities[0].Badges = []string{"error"}
	plan, err = rec.PlanAt(back, base.Add(650*time.Millisecond))
	if err != nil {
		t.Fatalf("PlanAt flap back: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("status equal to observed produced an op: %#v", plan.Ops)
	}
	if _, ok := rec.NextStatusDeadline("kind-dev"); ok {
		t.Fatal("status that returned to observed stayed pending")
	}
}

func TestStructuralChangeIncludesStatusImmediately(t *testing.T) {
	rec := New()
	desired := testWorld()
	syncObserved(t, rec, desired)

	changed := cloneWorld(desired)
	changed.Entities[0].Label = "Pod A on node-a"
	changed.Entities[0].Status = "pending"
	plan, err := rec.PlanAt(changed, time.Unix(10, 0))
	if err != nil {
		t.Fatalf("PlanAt: %v", err)
	}
	if len(plan.Ops) != 1 {
		t.Fatalf("ops = %d, want one structural upsert", len(plan.Ops))
	}
	op, ok := plan.Ops[0].(protocol.EntUpsert)
	if !ok || op.Key != "pod/a" || op.Status != "pending" {
		t.Fatalf("op = %#v, want ent.upsert carrying current status", plan.Ops[0])
	}
}

func TestSetGenerationContinuesAfterModGeneration(t *testing.T) {
	rec := New()
	rec.SetGeneration("kind-dev", 7)
	plan, err := rec.PlanAt(testWorld(), time.Unix(0, 0))
	if err != nil {
		t.Fatalf("PlanAt: %v", err)
	}
	if !plan.Resync || plan.Generation != 8 {
		t.Fatalf("plan generation = %d (resync %v), want 8", plan.Generation, plan.Resync)
	}
}

func syncObserved(t *testing.T, rec *Reconciler, desired render.World) {
	t.Helper()
	plan, err := rec.PlanAt(desired, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("sync PlanAt: %v", err)
	}
	if result, err := rec.Apply(context.Background(), &recordingExecutor{}, plan); err != nil || !result.OK() {
		t.Fatalf("sync Apply = %+v, %v", result, err)
	}
}

func assertOnlyStatus(t *testing.T, plan Plan, key, status string) {
	t.Helper()
	if len(plan.Ops) != 1 {
		t.Fatalf("ops = %d, want one status op: %#v", len(plan.Ops), plan.Ops)
	}
	op, ok := plan.Ops[0].(protocol.EntStatus)
	if !ok || op.Key != key || op.Status != status {
		t.Fatalf("op = %#v, want ent.status %s=%s", plan.Ops[0], key, status)
	}
}

func observedMatches(observed Observed, desired render.World) bool {
	if !observed.SurfaceKnown || observed.Ctx != desired.Ctx || observed.SurfaceLabel != desired.Label {
		return false
	}
	if len(observed.Zones) != len(desired.Zones) || len(observed.Entities) != len(desired.Entities) {
		return false
	}
	for _, zone := range desired.Zones {
		current, ok := observed.Zones[zone.ID]
		if !ok || !zoneEqual(current, zone) {
			return false
		}
	}
	for _, entity := range desired.Entities {
		current, ok := observed.Entities[entity.Key]
		if !ok || !entityShapeEqual(current, entity) || !entityStatusEqual(current, entity) {
			return false
		}
	}
	return true
}

func zoneMap(zones []protocol.ZoneUpsert) map[string]protocol.ZoneUpsert {
	out := make(map[string]protocol.ZoneUpsert, len(zones))
	for _, zone := range zones {
		out[zone.ID] = zone
	}
	return out
}

func testWorld() render.World {
	return render.World{
		Ctx:   "kind-dev",
		Label: "Kind Dev",
		Zones: []protocol.ZoneUpsert{
			{Ctx: "kind-dev", ID: "namespace/a", Kind: "namespace", Label: "a", Flags: []string{"kt-namespace-seen"}},
		},
		Entities: []protocol.EntUpsert{
			{Ctx: "kind-dev", Key: "pod/a", Proto: "kt-pod-1", Label: "Pod A", Status: "running", Badges: []string{}, Tags: map[string]string{"namespace": "a"}},
			{Ctx: "kind-dev", Key: "pod/b", Proto: "kt-pod-2", Label: "Pod B", Status: "running", Badges: []string{}, Tags: map[string]string{"namespace": "a"}},
		},
	}
}

type recordingExecutor struct {
	commands     []string
	failAt       int
	applyErrors  []protocol.ApplyError
	transportErr error
}

func (r *recordingExecutor) Execute(command string) (string, error) {
	index := len(r.commands)
	r.commands = append(r.commands, command)
	if index == r.failAt && r.transportErr != nil {
		return "", r.transportErr
	}
	envelope, err := protocol.Decode(strings.TrimPrefix(command, ApplyCommand+" "))
	if err != nil {
		return "", err
	}
	reply := protocol.ApplyReply{Seq: envelope.Seq, Applied: len(envelope.Ops)}
	if index == r.failAt && len(r.applyErrors) > 0 {
		reply.Applied--
		reply.Errors = r.applyErrors
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func TestBeltLoadsFollowDesired(t *testing.T) {
	rec := New()
	belt := func(key string) protocol.EntUpsert {
		return protocol.EntUpsert{Ctx: "kind-dev", Key: key, Proto: "kt-belt"}
	}
	load := func(key string, items ...string) protocol.BeltLoad {
		return protocol.BeltLoad{Ctx: "kind-dev", Key: key, Items: items}
	}
	desired := testWorld()
	desired.Entities = append(desired.Entities, belt("belt/a"), belt("belt/b"))
	desired.Loads = []protocol.BeltLoad{load("belt/a", "coal"), load("belt/b")}

	// step plans, applies and returns the belt.load ops of one change.
	step := func(wantOps int) []protocol.BeltLoad {
		t.Helper()
		plan, err := rec.PlanAt(desired, time.Unix(0, 0))
		if err != nil {
			t.Fatalf("PlanAt: %v", err)
		}
		if len(plan.Ops) != wantOps {
			t.Fatalf("ops = %d, want %d: %#v", len(plan.Ops), wantOps, plan.Ops)
		}
		if result, err := rec.Apply(context.Background(), &recordingExecutor{}, plan); err != nil || !result.OK() {
			t.Fatalf("Apply = %+v, %v", result, err)
		}
		var loads []protocol.BeltLoad
		for i, op := range plan.Ops {
			if load, ok := op.(protocol.BeltLoad); ok {
				loads = append(loads, load)
			} else if len(loads) > 0 && i != len(plan.Ops)-1 {
				t.Fatalf("op %d = %#v comes after a belt.load", i, op)
			}
		}
		return loads
	}

	// A resync sends the empty load too: the save may still hold items.
	if got := step(10); len(got) != 2 || len(got[1].Items) != 0 {
		t.Fatalf("resync loads = %+v, want both belts", got)
	}
	step(0)

	desired.Loads = []protocol.BeltLoad{load("belt/a"), load("belt/b", "coal", "coal")}
	if got := step(2); len(got) != 2 || len(got[0].Items) != 0 || len(got[1].Items) != 2 {
		t.Fatalf("changed loads = %+v", got)
	}
	step(0)

	// A removed belt takes its items along, so a new one is loaded again.
	entities, loads := desired.Entities, desired.Loads
	desired.Entities, desired.Loads = entities[:3], loads[:1]
	step(1)
	desired.Entities, desired.Loads = entities, loads
	if got := step(2); len(got) != 1 || got[0].Key != "belt/b" {
		t.Fatalf("loads after the belt came back = %+v", got)
	}
}
