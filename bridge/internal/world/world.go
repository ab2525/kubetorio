// Package world reconciles the desired render.World toward the Factorio
// world. The observed mirror is advanced only by error-free /kt-apply
// acknowledgements, so a failed command cannot make the bridge believe a
// change was drawn.
package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
	"github.com/ab2525/kubetorio/bridge/internal/render"
)

const (
	// DefaultStatusDebounce is the spec 8.3 per-entity status debounce.
	DefaultStatusDebounce = 200 * time.Millisecond
	// DefaultDebounce is an alias for DefaultStatusDebounce.
	DefaultDebounce = DefaultStatusDebounce
	// ApplyCommand is the mod command that applies an encoded envelope.
	ApplyCommand = "/kt-apply"
)

// ErrApplyReply marks a successful RCON exchange whose /kt-apply reply
// rejected one or more ops. The apply result carries the per-op details.
var ErrApplyReply = errors.New("world: /kt-apply reply contains errors")

// Executor is the RCON command surface used by Apply.
type Executor interface {
	Execute(command string) (string, error)
}

// Option configures a Reconciler.
type Option func(*Reconciler)

// WithStatusDebounce sets the trailing per-entity status debounce. Zero
// disables waiting; a negative value is treated as zero.
func WithStatusDebounce(d time.Duration) Option {
	return func(r *Reconciler) {
		r.debounce = d
		r.debounceSet = true
	}
}

// WithDebounce is an alias for WithStatusDebounce.
func WithDebounce(d time.Duration) Option { return WithStatusDebounce(d) }

// WithClock supplies the clock used by Plan. Tests use a fake clock;
// production uses time.Now.
func WithClock(now func() time.Time) Option {
	return func(r *Reconciler) {
		if now != nil {
			r.now = now
		}
	}
}

// WithMaxCommandBytes caps an encoded /kt-apply payload.
func WithMaxCommandBytes(n int) Option {
	return func(r *Reconciler) {
		if n > 0 {
			r.maxCommandBytes = n
		}
	}
}

// WithSequence sets the first /kt-apply sequence number.
func WithSequence(seq uint64) Option {
	return func(r *Reconciler) {
		r.nextSeq = seq
	}
}

// Observed is the bridge's acknowledged mirror of one context's world. It is
// deliberately made of the protocol upserts, so diffing does not need to know
// how the mod renders an object.
type Observed struct {
	Ctx          string
	SurfaceKnown bool
	SurfaceLabel string
	Zones        map[string]protocol.ZoneUpsert
	Entities     map[string]protocol.EntUpsert
	Loads        map[string][]string // item names by belt key
	Generation   uint64
}

// ObservedWorld is an alias for Observed.
type ObservedWorld = Observed

type pendingStatus struct {
	status   string
	badges   []string
	deadline time.Time
}

func (p pendingStatus) sameStatus(other pendingStatus) bool {
	return p.status == other.status && equalStrings(p.badges, other.badges)
}

type contextState struct {
	observed       Observed
	pending        map[string]pendingStatus
	initialized    bool
	forceResync    bool
	lastGeneration uint64
}

// Reconciler owns observed state and status debouncing. Its methods are safe
// for concurrent use.
type Reconciler struct {
	mu      sync.Mutex
	applyMu sync.Mutex

	debounce        time.Duration
	debounceSet     bool
	now             func() time.Time
	maxCommandBytes int
	nextSeq         uint64
	contexts        map[string]*contextState
}

// New builds a Reconciler with the spec defaults.
func New(opts ...Option) *Reconciler {
	r := &Reconciler{}
	for _, opt := range opts {
		opt(r)
	}
	r.ensureDefaults()
	return r
}

// NewReconciler is an alias for New.
func NewReconciler(opts ...Option) *Reconciler { return New(opts...) }

func (r *Reconciler) ensureDefaults() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
}

func (r *Reconciler) ensureDefaultsLocked() {
	if !r.debounceSet {
		r.debounce = DefaultStatusDebounce
		r.debounceSet = true
	}
	if r.debounce < 0 {
		r.debounce = 0
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.maxCommandBytes <= 0 {
		r.maxCommandBytes = protocol.DefaultMaxCommandBytes
	}
	if r.nextSeq == 0 {
		r.nextSeq = 1
	}
	if r.contexts == nil {
		r.contexts = make(map[string]*contextState)
	}
}

func (r *Reconciler) stateLocked(ctx string) *contextState {
	state := r.contexts[ctx]
	if state == nil {
		state = &contextState{pending: make(map[string]pendingStatus)}
		r.contexts[ctx] = state
	}
	if state.pending == nil {
		state.pending = make(map[string]pendingStatus)
	}
	return state
}

// Plan is a complete unit of reconciliation. For a full resync Ops begins
// with resync.begin and ends with resync.end. Desired is the snapshot the
// plan was built from and is retained for acknowledgement accounting.
type Plan struct {
	Ctx        string
	Resync     bool
	Generation uint64
	Ops        []protocol.Op
	Desired    render.World
}

// Empty reports whether the plan has no operations to send.
func (p Plan) Empty() bool { return len(p.Ops) == 0 }

// ApplyResult describes one Apply call. Apply replies with per-op errors
// have a successful RCON exchange but are reported in Errors, returned as
// ErrApplyReply, and cause the context to require a full resync.
type ApplyResult struct {
	Resync   bool
	Commands int
	Applied  int
	Replies  []protocol.ApplyReply
	Errors   []protocol.ApplyError
	Complete bool
}

// OK reports whether every command completed with an error-free reply.
func (r ApplyResult) OK() bool { return r.Complete && len(r.Errors) == 0 }

// Diff computes the immediate operations needed to move observed toward
// desired. It is the non-debounced core used by Reconciler; status-only
// changes are emitted as ent.status. The result is deterministic.
func Diff(desired render.World, observed Observed) []protocol.Op {
	return diffWorld(desired, observed).ops()
}

type diffSet struct {
	surface     []protocol.SurfaceEnsure
	zoneUpserts []protocol.ZoneUpsert
	zoneRemoves []protocol.ZoneRemove
	entUpserts  []protocol.EntUpsert
	entStatuses []protocol.EntStatus
	entRemoves  []protocol.EntRemove
	beltLoads   []protocol.BeltLoad
}

func (d diffSet) ops() []protocol.Op {
	ops := make([]protocol.Op, 0, len(d.surface)+len(d.zoneUpserts)+len(d.zoneRemoves)+len(d.entUpserts)+len(d.entStatuses)+len(d.entRemoves)+len(d.beltLoads))
	for _, op := range d.surface {
		ops = append(ops, op)
	}
	for _, op := range d.zoneUpserts {
		ops = append(ops, op)
	}
	for _, op := range d.zoneRemoves {
		ops = append(ops, op)
	}
	for _, op := range d.entUpserts {
		ops = append(ops, op)
	}
	for _, op := range d.entStatuses {
		ops = append(ops, op)
	}
	for _, op := range d.entRemoves {
		ops = append(ops, op)
	}
	for _, op := range d.beltLoads {
		ops = append(ops, op)
	}
	return ops
}

// structuralOps omits status-only updates. The reconciler schedules those
// through its per-entity debounce state.
func (d diffSet) structuralOps() []protocol.Op {
	ops := make([]protocol.Op, 0, len(d.surface)+len(d.zoneUpserts)+len(d.zoneRemoves)+len(d.entUpserts)+len(d.entRemoves)+len(d.beltLoads))
	for _, op := range d.surface {
		ops = append(ops, op)
	}
	for _, op := range d.zoneUpserts {
		ops = append(ops, op)
	}
	for _, op := range d.zoneRemoves {
		ops = append(ops, op)
	}
	for _, op := range d.entUpserts {
		ops = append(ops, op)
	}
	for _, op := range d.entRemoves {
		ops = append(ops, op)
	}
	for _, op := range d.beltLoads {
		ops = append(ops, op)
	}
	return ops
}

func diffWorld(desired render.World, observed Observed) diffSet {
	var diff diffSet
	if !observed.SurfaceKnown || observed.Ctx != desired.Ctx || observed.SurfaceLabel != desired.Label {
		diff.surface = append(diff.surface, protocol.SurfaceEnsure{Ctx: desired.Ctx, Label: desired.Label})
	}

	desiredZones := make(map[string]protocol.ZoneUpsert, len(desired.Zones))
	zoneIDs := make([]string, 0, len(desired.Zones))
	for _, zone := range desired.Zones {
		if _, exists := desiredZones[zone.ID]; exists {
			continue
		}
		desiredZones[zone.ID] = zone
		zoneIDs = append(zoneIDs, zone.ID)
	}
	sort.Strings(zoneIDs)
	for _, id := range zoneIDs {
		zone := desiredZones[id]
		current, exists := observed.Zones[id]
		if !exists || !zoneEqual(current, zone) {
			diff.zoneUpserts = append(diff.zoneUpserts, cloneZone(zone))
		}
	}

	observedZoneIDs := make([]string, 0, len(observed.Zones))
	for id := range observed.Zones {
		if _, exists := desiredZones[id]; !exists {
			observedZoneIDs = append(observedZoneIDs, id)
		}
	}
	sort.Strings(observedZoneIDs)
	for _, id := range observedZoneIDs {
		diff.zoneRemoves = append(diff.zoneRemoves, protocol.ZoneRemove{Ctx: desired.Ctx, ID: id})
	}

	desiredEntities := make(map[string]protocol.EntUpsert, len(desired.Entities))
	entityKeys := make([]string, 0, len(desired.Entities))
	for _, entity := range desired.Entities {
		if _, exists := desiredEntities[entity.Key]; exists {
			continue
		}
		desiredEntities[entity.Key] = entity
		entityKeys = append(entityKeys, entity.Key)
	}
	sort.Strings(entityKeys)
	for _, key := range entityKeys {
		entity := desiredEntities[key]
		current, exists := observed.Entities[key]
		switch {
		case !exists:
			diff.entUpserts = append(diff.entUpserts, cloneEntity(entity))
		case !entityShapeEqual(current, entity):
			diff.entUpserts = append(diff.entUpserts, cloneEntity(entity))
		case !entityStatusEqual(current, entity):
			diff.entStatuses = append(diff.entStatuses, protocol.EntStatus{
				Ctx:    entity.Ctx,
				Key:    entity.Key,
				Status: entity.Status,
				Badges: cloneStrings(entity.Badges),
			})
		}
	}

	observedEntityKeys := make([]string, 0, len(observed.Entities))
	for key := range observed.Entities {
		if _, exists := desiredEntities[key]; !exists {
			observedEntityKeys = append(observedEntityKeys, key)
		}
	}
	sort.Strings(observedEntityKeys)
	for _, key := range observedEntityKeys {
		diff.entRemoves = append(diff.entRemoves, protocol.EntRemove{Ctx: desired.Ctx, Key: key})
	}

	// A belt the mod has just created is empty, the same as one not observed.
	for _, load := range desired.Loads {
		if !equalStrings(observed.Loads[load.Key], load.Items) {
			diff.beltLoads = append(diff.beltLoads, cloneLoad(load))
		}
	}
	return diff
}

// PlanAt is Plan with an explicit clock reading.
func (r *Reconciler) PlanAt(desired render.World, now time.Time) (Plan, error) {
	if desired.Ctx == "" {
		return Plan{}, fmt.Errorf("world: desired ctx is required")
	}
	target := cloneWorld(desired)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(target.Ctx)

	if state.forceResync || !state.initialized {
		return r.planResyncLocked(state, target), nil
	}

	diff := diffWorld(target, state.observed)
	ops := diff.structuralOps()

	// Upserts and removes carry the current status (or remove the entity),
	// so an older pending status must not fire after them.
	for _, op := range diff.entUpserts {
		delete(state.pending, op.Key)
	}
	for _, op := range diff.entRemoves {
		delete(state.pending, op.Key)
	}

	desiredEntities := make(map[string]protocol.EntUpsert, len(target.Entities))
	for _, entity := range target.Entities {
		desiredEntities[entity.Key] = entity
	}
	observedEntities := state.observed.Entities

	// Reconcile existing timers against the latest desired state. Repeating
	// the same desired status does not extend a timer; only a real flap does.
	for key, pending := range state.pending {
		desiredEntity, desiredOK := desiredEntities[key]
		observedEntity, observedOK := observedEntities[key]
		if !desiredOK || !observedOK || !entityShapeEqual(desiredEntity, observedEntity) || entityStatusEqual(desiredEntity, observedEntity) {
			delete(state.pending, key)
			continue
		}
		want := pendingStatus{
			status: desiredEntity.Status,
			badges: cloneStrings(desiredEntity.Badges),
		}
		if !pending.sameStatus(want) {
			pending.status = want.status
			pending.badges = want.badges
			pending.deadline = now.Add(r.debounce)
			state.pending[key] = pending
		}
	}

	// New status-only differences start their own per-entity timer.
	for _, status := range diff.entStatuses {
		if _, exists := state.pending[status.Key]; exists {
			continue
		}
		state.pending[status.Key] = pendingStatus{
			status:   status.Status,
			badges:   cloneStrings(status.Badges),
			deadline: now.Add(r.debounce),
		}
	}

	// Emit due statuses in stable order. They stay pending until an
	// error-free reply acknowledges them.
	dueKeys := make([]string, 0)
	for key, pending := range state.pending {
		if pending.deadline.After(now) {
			continue
		}
		desiredEntity, desiredOK := desiredEntities[key]
		if !desiredOK {
			continue
		}
		if observedEntity, ok := observedEntities[key]; !ok || entityStatusEqual(desiredEntity, observedEntity) {
			continue
		}
		dueKeys = append(dueKeys, key)
	}
	sort.Strings(dueKeys)
	for _, key := range dueKeys {
		entity := desiredEntities[key]
		ops = append(ops, protocol.EntStatus{
			Ctx:    entity.Ctx,
			Key:    entity.Key,
			Status: entity.Status,
			Badges: cloneStrings(entity.Badges),
		})
	}

	return Plan{Ctx: target.Ctx, Ops: ops, Desired: target}, nil
}

// Plan builds a reconciliation plan using the configured clock.
func (r *Reconciler) Plan(desired render.World) (Plan, error) {
	r.ensureDefaults()
	r.mu.Lock()
	clock := r.now
	r.mu.Unlock()
	return r.PlanAt(desired, clock())
}

// Diff returns the immediate, non-debounced ops against the current
// acknowledged mirror for desired.Ctx.
func (r *Reconciler) Diff(desired render.World) []protocol.Op {
	return Diff(desired, r.ObservedSnapshot(desired.Ctx))
}

func (r *Reconciler) planResyncLocked(state *contextState, desired render.World) Plan {
	state.lastGeneration++
	generation := state.lastGeneration

	ops := make([]protocol.Op, 0, 2+1+len(desired.Zones)+len(desired.Entities)+len(desired.Loads))
	ops = append(ops, protocol.ResyncBegin{Ctx: desired.Ctx, Generation: generation})
	ops = append(ops, protocol.SurfaceEnsure{Ctx: desired.Ctx, Label: desired.Label})

	zones := append([]protocol.ZoneUpsert(nil), desired.Zones...)
	sort.Slice(zones, func(i, j int) bool { return zones[i].ID < zones[j].ID })
	for _, zone := range zones {
		ops = append(ops, cloneZone(zone))
	}
	entities := append([]protocol.EntUpsert(nil), desired.Entities...)
	sort.Slice(entities, func(i, j int) bool { return entities[i].Key < entities[j].Key })
	for _, entity := range entities {
		ops = append(ops, cloneEntity(entity))
	}
	for _, load := range desired.Loads {
		ops = append(ops, cloneLoad(load))
	}
	ops = append(ops, protocol.ResyncEnd{Ctx: desired.Ctx, Generation: generation})

	return Plan{
		Ctx:        desired.Ctx,
		Resync:     true,
		Generation: generation,
		Ops:        ops,
		Desired:    desired,
	}
}

// Apply sends the plan through /kt-apply, splitting it into bounded envelopes.
// For a normal plan each error-free reply advances the observed mirror. A
// full resync advances it only after every command in the resync succeeds.
func (r *Reconciler) Apply(ctx context.Context, executor Executor, plan Plan) (ApplyResult, error) {
	r.applyMu.Lock()
	defer r.applyMu.Unlock()

	result := ApplyResult{Resync: plan.Resync}
	if executor == nil {
		return result, fmt.Errorf("world: no RCON executor")
	}
	if plan.Ctx == "" {
		return result, fmt.Errorf("world: plan ctx is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.Lock()
	r.ensureDefaultsLocked()
	seq := r.nextSeq
	maxBytes := r.maxCommandBytes
	r.mu.Unlock()

	commands, err := rcon.EncodeApplyCommands(seq, plan.Ops, maxBytes)
	if err != nil {
		return result, err
	}
	if len(commands) > 0 {
		r.mu.Lock()
		if r.nextSeq < commands[len(commands)-1].Seq+1 {
			r.nextSeq = commands[len(commands)-1].Seq + 1
		}
		r.mu.Unlock()
	}

	for _, command := range commands {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		raw, err := executor.Execute(ApplyCommand + " " + command.Payload)
		if err != nil {
			r.RequestResync(plan.Ctx)
			return result, fmt.Errorf("world: %s seq %d: %w", ApplyCommand, command.Seq, err)
		}
		reply, err := protocol.ParseApplyReply(raw)
		if err != nil {
			r.RequestResync(plan.Ctx)
			return result, err
		}
		result.Replies = append(result.Replies, reply)
		result.Commands++
		result.Applied += reply.Applied

		if reply.Seq != command.Seq {
			r.RequestResync(plan.Ctx)
			return result, fmt.Errorf("world: /kt-apply reply seq %d, want %d", reply.Seq, command.Seq)
		}
		if len(reply.Errors) > 0 {
			result.Errors = append(result.Errors, reply.Errors...)
			r.RequestResync(plan.Ctx)
			return result, fmt.Errorf("%w: seq %d", ErrApplyReply, command.Seq)
		}
		if reply.Applied != len(command.Ops) {
			r.RequestResync(plan.Ctx)
			return result, fmt.Errorf("world: /kt-apply seq %d applied %d ops, want %d", command.Seq, reply.Applied, len(command.Ops))
		}

		if !plan.Resync {
			r.acknowledge(plan.Ctx, command.Ops)
		}
	}

	if plan.Resync {
		r.completeResync(plan)
	}
	result.Complete = true
	return result, nil
}

func (r *Reconciler) acknowledge(ctx string, ops []protocol.Op) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(ctx)

	for _, raw := range ops {
		switch op := raw.(type) {
		case protocol.SurfaceEnsure:
			state.observed.Ctx = op.Ctx
			state.observed.SurfaceKnown = true
			state.observed.SurfaceLabel = op.Label
		case *protocol.SurfaceEnsure:
			state.observed.Ctx = op.Ctx
			state.observed.SurfaceKnown = true
			state.observed.SurfaceLabel = op.Label
		case protocol.ZoneUpsert:
			ensureObservedMaps(&state.observed)
			state.observed.Zones[op.ID] = cloneZone(op)
		case *protocol.ZoneUpsert:
			ensureObservedMaps(&state.observed)
			state.observed.Zones[op.ID] = cloneZone(*op)
		case protocol.ZoneRemove:
			delete(state.observed.Zones, op.ID)
		case *protocol.ZoneRemove:
			delete(state.observed.Zones, op.ID)
		case protocol.EntUpsert:
			ensureObservedMaps(&state.observed)
			state.observed.Entities[op.Key] = cloneEntity(op)
			delete(state.pending, op.Key)
		case *protocol.EntUpsert:
			ensureObservedMaps(&state.observed)
			state.observed.Entities[op.Key] = cloneEntity(*op)
			delete(state.pending, op.Key)
		case protocol.EntStatus:
			if entity, exists := state.observed.Entities[op.Key]; exists {
				entity.Status = op.Status
				entity.Badges = cloneStrings(op.Badges)
				state.observed.Entities[op.Key] = entity
			}
			if pending, exists := state.pending[op.Key]; exists &&
				pending.status == op.Status && equalStrings(pending.badges, op.Badges) {
				delete(state.pending, op.Key)
			}
		case *protocol.EntStatus:
			if entity, exists := state.observed.Entities[op.Key]; exists {
				entity.Status = op.Status
				entity.Badges = cloneStrings(op.Badges)
				state.observed.Entities[op.Key] = entity
			}
			if pending, exists := state.pending[op.Key]; exists &&
				pending.status == op.Status && equalStrings(pending.badges, op.Badges) {
				delete(state.pending, op.Key)
			}
		case protocol.BeltLoad:
			ensureObservedMaps(&state.observed)
			state.observed.Loads[op.Key] = cloneStrings(op.Items)
		case *protocol.BeltLoad:
			ensureObservedMaps(&state.observed)
			state.observed.Loads[op.Key] = cloneStrings(op.Items)
		case protocol.EntRemove:
			delete(state.observed.Loads, op.Key)
			delete(state.observed.Entities, op.Key)
			delete(state.pending, op.Key)
		case *protocol.EntRemove:
			delete(state.observed.Loads, op.Key)
			delete(state.observed.Entities, op.Key)
			delete(state.pending, op.Key)
		}
	}
}

func (r *Reconciler) completeResync(plan Plan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(plan.Ctx)
	state.observed = Observed{
		Ctx:          plan.Desired.Ctx,
		SurfaceKnown: true,
		SurfaceLabel: plan.Desired.Label,
		Zones:        make(map[string]protocol.ZoneUpsert, len(plan.Desired.Zones)),
		Entities:     make(map[string]protocol.EntUpsert, len(plan.Desired.Entities)),
		Loads:        make(map[string][]string, len(plan.Desired.Loads)),
		Generation:   plan.Generation,
	}
	for _, zone := range plan.Desired.Zones {
		state.observed.Zones[zone.ID] = cloneZone(zone)
	}
	for _, entity := range plan.Desired.Entities {
		state.observed.Entities[entity.Key] = cloneEntity(entity)
	}
	for _, load := range plan.Desired.Loads {
		state.observed.Loads[load.Key] = cloneStrings(load.Items)
	}
	state.pending = make(map[string]pendingStatus)
	state.initialized = true
	state.forceResync = false
	if state.lastGeneration < plan.Generation {
		state.lastGeneration = plan.Generation
	}
}

// ObservedSnapshot returns a deep copy of the acknowledged mirror for ctx.
func (r *Reconciler) ObservedSnapshot(ctx string) Observed {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(ctx)
	return cloneObserved(state.observed)
}

// Observed is an alias for ObservedSnapshot.
func (r *Reconciler) Observed(ctx string) Observed { return r.ObservedSnapshot(ctx) }

// NeedsResync reports whether the next plan for ctx will be a full resync.
func (r *Reconciler) NeedsResync(ctx string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(ctx)
	return state.forceResync || !state.initialized
}

// RequestResync forces the next plan for ctx to use mark-and-sweep.
func (r *Reconciler) RequestResync(ctx string) {
	if ctx == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(ctx)
	state.forceResync = true
}

// SetGeneration raises the generation counter to at least generation. Call it
// with the value from /kt-hello before the first plan so a bridge restart
// continues above the generation already stored in the save.
func (r *Reconciler) SetGeneration(ctx string, generation uint64) {
	if ctx == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(ctx)
	if state.lastGeneration < generation {
		state.lastGeneration = generation
	}
}

// NextStatusDeadline returns the earliest pending status deadline for ctx.
func (r *Reconciler) NextStatusDeadline(ctx string) (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureDefaultsLocked()
	state := r.stateLocked(ctx)
	var next time.Time
	found := false
	for _, pending := range state.pending {
		if !found || pending.deadline.Before(next) {
			next = pending.deadline
			found = true
		}
	}
	return next, found
}

func ensureObservedMaps(observed *Observed) {
	if observed.Zones == nil {
		observed.Zones = make(map[string]protocol.ZoneUpsert)
	}
	if observed.Entities == nil {
		observed.Entities = make(map[string]protocol.EntUpsert)
	}
	if observed.Loads == nil {
		observed.Loads = make(map[string][]string)
	}
}

func cloneWorld(world render.World) render.World {
	out := world
	out.Zones = make([]protocol.ZoneUpsert, len(world.Zones))
	for i, zone := range world.Zones {
		out.Zones[i] = cloneZone(zone)
	}
	out.Entities = make([]protocol.EntUpsert, len(world.Entities))
	for i, entity := range world.Entities {
		out.Entities[i] = cloneEntity(entity)
	}
	out.Loads = make([]protocol.BeltLoad, len(world.Loads))
	for i, load := range world.Loads {
		out.Loads[i] = cloneLoad(load)
	}
	return out
}

func cloneObserved(observed Observed) Observed {
	out := observed
	out.Zones = make(map[string]protocol.ZoneUpsert, len(observed.Zones))
	for id, zone := range observed.Zones {
		out.Zones[id] = cloneZone(zone)
	}
	out.Entities = make(map[string]protocol.EntUpsert, len(observed.Entities))
	for key, entity := range observed.Entities {
		out.Entities[key] = cloneEntity(entity)
	}
	out.Loads = make(map[string][]string, len(observed.Loads))
	for key, items := range observed.Loads {
		out.Loads[key] = cloneStrings(items)
	}
	return out
}

func cloneZone(zone protocol.ZoneUpsert) protocol.ZoneUpsert {
	zone.Flags = cloneStrings(zone.Flags)
	return zone
}

func cloneEntity(entity protocol.EntUpsert) protocol.EntUpsert {
	entity.Badges = cloneStrings(entity.Badges)
	if entity.Tags != nil {
		tags := make(map[string]string, len(entity.Tags))
		for key, value := range entity.Tags {
			tags[key] = value
		}
		entity.Tags = tags
	}
	return entity
}

func cloneLoad(load protocol.BeltLoad) protocol.BeltLoad {
	load.Items = cloneStrings(load.Items)
	return load
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func zoneEqual(a, b protocol.ZoneUpsert) bool {
	return jsonEqual(a, b)
}

// entityShapeEqual compares everything except status and badges. Those two
// fields use the cheap ent.status op and are debounced separately.
func entityShapeEqual(a, b protocol.EntUpsert) bool {
	a.Status = ""
	a.Badges = nil
	b.Status = ""
	b.Badges = nil
	return jsonEqual(a, b)
}

func entityStatusEqual(a, b protocol.EntUpsert) bool {
	return a.Status == b.Status && equalStrings(a.Badges, b.Badges)
}

func jsonEqual(a, b any) bool {
	aJSON, aErr := json.Marshal(a)
	bJSON, bErr := json.Marshal(b)
	if aErr != nil || bErr != nil {
		return false
	}
	return string(aJSON) == string(bJSON)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
