package layout

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Persistence format version. Bump it when the on-disk State shape changes in
// a way older code cannot read.
const stateVersion = 1

var layoutBucket = []byte("layout-v1")

// ErrConfigMismatch reports that a persisted layout was written with a
// different geometry configuration. Restoring it could move or overlap
// existing objects, so the caller must rebuild instead.
var ErrConfigMismatch = errors.New("layout: persisted state config does not match")

// State is the complete allocator state needed to resume a layout without
// moving anything. It is deliberately not the read-model Snapshot: shelf
// holes, first-seen sequences, row claims, node/pool rows, migration times and
// pending records are all allocation state and must survive a restart.
type State struct {
	Version   int    `json:"version"`
	Config    Config `json:"config"`
	NextOrder uint64 `json:"next_order"`

	DistrictPacker PackerState     `json:"district_packer"`
	SystemPacker   PackerState     `json:"system_packer"`
	Yard           YardState       `json:"yard"`
	Districts      []DistrictState `json:"districts"`
	Events         []Event         `json:"events"`
}

// PackerState is the serializable form of one shelf packer.
type PackerState struct {
	OriginX int          `json:"origin_x"`
	OriginY int          `json:"origin_y"`
	Width   int          `json:"width"`
	Street  int          `json:"street"`
	Shelves []ShelfState `json:"shelves"`
}

// ShelfState is one shelf. Empty shelves are never removed, so holes left by
// deleted plots stay visible to future allocations.
type ShelfState struct {
	Y      int `json:"y"`
	Height int `json:"height"`
	Width  int `json:"width"`
	NextX  int `json:"next_x"`
}

// RowState is one district row's owner. An empty owner means free.
type RowState struct {
	Owner string `json:"owner,omitempty"`
}

// SlotState maps a row/column slot to its pod key.
type SlotState struct {
	Row    int    `json:"row"`
	Column int    `json:"column"`
	Pod    string `json:"pod"`
}

// PendingState is the serializable form of a deferred overflow migration.
type PendingState struct {
	Since   time.Time `json:"since"`
	Reason  string    `json:"reason"`
	RetryAt time.Time `json:"retry_at,omitempty"`
}

// PodState is one pod assignment.
type PodState struct {
	Ref       PodRef `json:"ref"`
	FirstSeen uint64 `json:"first_seen"`
	Workload  string `json:"workload"`
	Node      string `json:"node,omitempty"`
	Ordinal   *int   `json:"ordinal,omitempty"`
	Row       int    `json:"row"`
	Column    int    `json:"column"`
	Placed    bool   `json:"placed"`
	Reason    string `json:"reason,omitempty"`
}

// WorkloadState is one workload's claimed rows and pod slots.
type WorkloadState struct {
	Ref       WorkloadRef `json:"ref"`
	FirstSeen uint64      `json:"first_seen"`
	Rows      []int       `json:"rows"`
	Pods      []PodState  `json:"pods"`
	Slots     []SlotState `json:"slots"`
}

// DistrictState is one namespace's complete allocator state.
type DistrictState struct {
	Name          string          `json:"name"`
	System        bool            `json:"system"`
	NamespaceSeen bool            `json:"namespace_seen"`
	Class         PlotClass       `json:"class"`
	Rect          Rect            `json:"rect"`
	ObjectCount   int             `json:"object_count"`
	FirstSeen     uint64          `json:"first_seen"`
	Rows          []RowState      `json:"rows"`
	Workloads     []WorkloadState `json:"workloads"`
	LastMigration time.Time       `json:"last_migration,omitempty"`
	HasMigrated   bool            `json:"has_migrated"`
	Pending       *PendingState   `json:"pending,omitempty"`
}

// YardRowState is one Node Yard row and its slot owners.
type YardRowState struct {
	Index  int      `json:"index"`
	Pool   string   `json:"pool"`
	Owners []string `json:"owners"`
}

// PoolState is one node pool's reserved rows.
type PoolState struct {
	Name      string `json:"name"`
	FirstSeen uint64 `json:"first_seen"`
	Rows      []int  `json:"rows"`
}

// NodeState is one node's yard assignment.
type NodeState struct {
	Name      string `json:"name"`
	Pool      string `json:"pool"`
	FirstSeen uint64 `json:"first_seen"`
	Row       int    `json:"row"`
	Column    int    `json:"column"`
	YardIndex int    `json:"yard_index"`
}

// YardState is the complete Node Yard allocator state.
type YardState struct {
	Right     int            `json:"right"`
	Top       int            `json:"top"`
	Width     int            `json:"width"`
	Footprint int            `json:"footprint"`
	Gap       int            `json:"gap"`
	Rows      []YardRowState `json:"rows"`
	Pools     []PoolState    `json:"pools"`
	PoolOrder []string       `json:"pool_order"`
	Nodes     []NodeState    `json:"nodes"`
}

// Store is a single-file embedded layout store. One bbolt file holds one
// state value per kube context.
type Store struct {
	db *bolt.DB
}

// OpenStore opens or creates the bbolt file at path. The parent directory is
// created when needed. The file is locked for the lifetime of the Store.
func OpenStore(path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("layout: store path is required")
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("layout: create store directory: %w", err)
		}
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("layout: open store: %w", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(layoutBucket)
		return err
	}); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("layout: initialise store: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the store file lock.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Save writes state for context in one transaction.
func (s *Store) Save(context string, state State) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("layout: store is not open")
	}
	key, err := contextKey(context)
	if err != nil {
		return err
	}
	state.Version = stateVersion
	payload, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("layout: encode state: %w", err)
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(layoutBucket).Put(key, payload)
	})
}

// Load reads the state for context. found is false when the store has no
// entry, which is the signal to rebuild from /kt-dump.
func (s *Store) Load(context string) (state State, found bool, err error) {
	if s == nil || s.db == nil {
		return State{}, false, fmt.Errorf("layout: store is not open")
	}
	key, err := contextKey(context)
	if err != nil {
		return State{}, false, err
	}
	err = s.db.View(func(tx *bolt.Tx) error {
		value := tx.Bucket(layoutBucket).Get(key)
		if value == nil {
			return nil
		}
		found = true
		if err := json.Unmarshal(value, &state); err != nil {
			return fmt.Errorf("layout: decode state for context %q: %w", context, err)
		}
		return nil
	})
	if err != nil {
		return State{}, false, err
	}
	if found && state.Version != stateVersion {
		return State{}, true, fmt.Errorf("layout: unsupported state version %d", state.Version)
	}
	return state, found, nil
}

// Delete removes one context's state. It is safe to call for a missing
// context and is used by the lost-store recovery path and by tests.
func (s *Store) Delete(context string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("layout: store is not open")
	}
	key, err := contextKey(context)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(layoutBucket).Delete(key)
	})
}

func contextKey(context string) ([]byte, error) {
	if context == "" {
		return nil, fmt.Errorf("layout: context name is required")
	}
	return []byte(context), nil
}

// Export returns a deep, serializable copy of the engine's allocation state.
func (e *Engine) Export() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exportLocked()
}

// Save exports the engine and writes it to store for context. Concurrent
// saves are serialised so the last write is never an older export.
func (e *Engine) Save(store *Store, context string) error {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	return store.Save(context, e.Export())
}

// Load restores an engine from store. found is false when no state was
// persisted for context; the caller should cold-start or rebuild from
// /kt-dump in that case.
func Load(store *Store, context string, config Config, opts ...Option) (*Engine, bool, error) {
	state, found, err := store.Load(context)
	if err != nil || !found {
		return nil, found, err
	}
	engine, err := NewFromState(config, state, opts...)
	if err != nil {
		return nil, true, err
	}
	return engine, true, nil
}

// NewFromState builds an engine from persisted allocation state. The supplied
// config must match the config the state was exported with; restoring onto a
// different geometry would move objects.
func NewFromState(config Config, state State, opts ...Option) (*Engine, error) {
	cfg := config.withDefaults()
	stored := state.Config.withDefaults()
	if !reflect.DeepEqual(cfg, stored) {
		return nil, fmt.Errorf("%w: stored geometry differs from configured geometry", ErrConfigMismatch)
	}
	engine, err := New(cfg, opts...)
	if err != nil {
		return nil, err
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if err := engine.restoreLocked(state); err != nil {
		return nil, err
	}
	return engine, nil
}

// Restore replaces the engine's allocation state in place. It is atomic: an
// invalid state leaves the engine untouched.
func (e *Engine) Restore(state State) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	candidate, err := NewFromState(e.cfg, state,
		WithClock(e.clock), WithLogger(e.log), WithAnnouncer(e.announce))
	if err != nil {
		return err
	}
	e.nextOrder = candidate.nextOrder
	e.districtPacker = candidate.districtPacker
	e.systemPacker = candidate.systemPacker
	e.yard = candidate.yard
	e.districts = candidate.districts
	e.pods = candidate.pods
	e.events = candidate.events
	return nil
}

func (e *Engine) exportLocked() State {
	state := State{
		Version:        stateVersion,
		Config:         cloneConfig(e.cfg),
		NextOrder:      e.nextOrder,
		DistrictPacker: exportPacker(e.districtPacker),
		SystemPacker:   exportPacker(e.systemPacker),
		Events:         append([]Event(nil), e.events...),
	}
	state.Yard = e.exportYardLocked()
	for _, d := range e.sortedDistrictsLocked() {
		state.Districts = append(state.Districts, e.exportDistrictLocked(d))
	}
	return state
}

func cloneConfig(config Config) Config {
	if config.PlotClasses != nil {
		config.PlotClasses = append([]PlotClassSpec{}, config.PlotClasses...)
	}
	if config.SystemNamespaces != nil {
		config.SystemNamespaces = append([]string{}, config.SystemNamespaces...)
	}
	if config.NodePoolLabels != nil {
		config.NodePoolLabels = append([]string{}, config.NodePoolLabels...)
	}
	return config
}

func exportPacker(packer *shelfPacker) PackerState {
	state := PackerState{}
	if packer == nil {
		return state
	}
	state.OriginX = packer.originX
	state.OriginY = packer.originY
	state.Width = packer.width
	state.Street = packer.street
	for _, shelf := range packer.shelves {
		state.Shelves = append(state.Shelves, ShelfState{
			Y:      shelf.y,
			Height: shelf.height,
			Width:  shelf.width,
			NextX:  shelf.nextX,
		})
	}
	return state
}

func (e *Engine) exportYardLocked() YardState {
	yard := e.yard
	state := YardState{
		Right:     yard.right,
		Top:       yard.top,
		Width:     yard.width,
		Footprint: yard.footprint,
		Gap:       yard.gap,
		PoolOrder: append([]string(nil), yard.poolOrder...),
	}
	for _, row := range yard.rows {
		state.Rows = append(state.Rows, YardRowState{
			Index:  row.index,
			Pool:   row.pool,
			Owners: append([]string(nil), row.owners...),
		})
	}
	for _, name := range yard.poolOrder {
		if pool := yard.pools[name]; pool != nil {
			state.Pools = append(state.Pools, PoolState{
				Name:      pool.name,
				FirstSeen: pool.firstSeen,
				Rows:      append([]int(nil), pool.rows...),
			})
		}
	}
	// Keep a corrupt/hand-built order from dropping pools.
	if len(state.Pools) != len(yard.pools) {
		seen := make(map[string]bool, len(state.Pools))
		for _, pool := range state.Pools {
			seen[pool.Name] = true
		}
		var extra []*poolState
		for name, pool := range yard.pools {
			if !seen[name] {
				extra = append(extra, pool)
			}
		}
		sort.Slice(extra, func(i, j int) bool {
			if extra[i].firstSeen != extra[j].firstSeen {
				return extra[i].firstSeen < extra[j].firstSeen
			}
			return extra[i].name < extra[j].name
		})
		for _, pool := range extra {
			state.Pools = append(state.Pools, PoolState{
				Name:      pool.name,
				FirstSeen: pool.firstSeen,
				Rows:      append([]int(nil), pool.rows...),
			})
		}
	}
	nodes := make([]*nodeState, 0, len(yard.nodes))
	for _, node := range yard.nodes {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].firstSeen != nodes[j].firstSeen {
			return nodes[i].firstSeen < nodes[j].firstSeen
		}
		return nodes[i].name < nodes[j].name
	})
	for _, node := range nodes {
		state.Nodes = append(state.Nodes, NodeState{
			Name:      node.name,
			Pool:      node.pool,
			FirstSeen: node.firstSeen,
			Row:       node.row,
			Column:    node.column,
			YardIndex: node.yardIndex,
		})
	}
	return state
}

func (e *Engine) exportDistrictLocked(d *districtState) DistrictState {
	state := DistrictState{
		Name:          d.name,
		System:        d.system,
		NamespaceSeen: d.namespaceSeen,
		Class:         d.class,
		Rect:          d.rect,
		ObjectCount:   d.objectCount,
		FirstSeen:     d.firstSeen,
		LastMigration: d.lastMigration,
		HasMigrated:   d.hasMigrated,
	}
	for _, row := range d.rows {
		state.Rows = append(state.Rows, RowState{Owner: row.owner})
	}
	if d.pending != nil {
		state.Pending = &PendingState{
			Since:   d.pending.since,
			Reason:  d.pending.reason,
			RetryAt: d.pending.retryAt,
		}
	}
	for _, workload := range e.sortedWorkloadsLocked(d) {
		state.Workloads = append(state.Workloads, exportWorkload(workload))
	}
	return state
}

func exportWorkload(workload *workloadState) WorkloadState {
	state := WorkloadState{
		Ref:       workload.ref,
		FirstSeen: workload.firstSeen,
		Rows:      append([]int(nil), workload.rows...),
	}
	keys := make([]int64, 0, len(workload.slots))
	for key := range workload.slots {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, key := range keys {
		state.Slots = append(state.Slots, SlotState{
			Row:    int(key >> 32),
			Column: int(uint32(key)),
			Pod:    workload.slots[key],
		})
	}
	for _, pod := range sortedPods(workload) {
		state.Pods = append(state.Pods, exportPod(pod))
	}
	return state
}

func sortedPods(workload *workloadState) []*podState {
	pods := make([]*podState, 0, len(workload.pods))
	for _, pod := range workload.pods {
		pods = append(pods, pod)
	}
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].firstSeen != pods[j].firstSeen {
			return pods[i].firstSeen < pods[j].firstSeen
		}
		return pods[i].ref.Key() < pods[j].ref.Key()
	})
	return pods
}

func exportPod(pod *podState) PodState {
	state := PodState{
		Ref:       pod.ref,
		FirstSeen: pod.firstSeen,
		Workload:  pod.workload,
		Node:      pod.node,
		Row:       pod.row,
		Column:    pod.column,
		Placed:    pod.placed,
		Reason:    pod.reason,
	}
	if pod.ordinal != nil {
		ordinal := *pod.ordinal
		state.Ordinal = &ordinal
	}
	return state
}

func (e *Engine) restoreLocked(state State) error {
	if state.Version != 0 && state.Version != stateVersion {
		return fmt.Errorf("layout: unsupported state version %d", state.Version)
	}
	e.nextOrder = state.NextOrder

	districtPacker, err := importPacker(state.DistrictPacker)
	if err != nil {
		return fmt.Errorf("layout: district packer: %w", err)
	}
	systemPacker, err := importPacker(state.SystemPacker)
	if err != nil {
		return fmt.Errorf("layout: system packer: %w", err)
	}
	e.districtPacker = districtPacker
	e.systemPacker = systemPacker

	yard, err := importYard(state.Yard)
	if err != nil {
		return fmt.Errorf("layout: yard: %w", err)
	}
	e.yard = yard
	e.districts = make(map[string]*districtState, len(state.Districts))
	e.pods = make(map[string]*podState)
	e.events = append([]Event(nil), state.Events...)

	maxFirstSeen := e.nextOrder
	for _, districtState := range state.Districts {
		d, err := e.importDistrict(districtState)
		if err != nil {
			return err
		}
		if _, exists := e.districts[d.name]; exists {
			return fmt.Errorf("layout: duplicate district %q in state", d.name)
		}
		e.districts[d.name] = d
		if d.firstSeen > maxFirstSeen {
			maxFirstSeen = d.firstSeen
		}
		for _, workload := range d.workloads {
			if workload.firstSeen > maxFirstSeen {
				maxFirstSeen = workload.firstSeen
			}
			for _, pod := range workload.pods {
				if pod.firstSeen > maxFirstSeen {
					maxFirstSeen = pod.firstSeen
				}
			}
		}
	}
	for _, node := range e.yard.nodes {
		if node.firstSeen > maxFirstSeen {
			maxFirstSeen = node.firstSeen
		}
	}
	if maxFirstSeen > e.nextOrder {
		e.nextOrder = maxFirstSeen
	}
	return nil
}

func importPacker(state PackerState) (*shelfPacker, error) {
	packer := &shelfPacker{
		originX: state.OriginX,
		originY: state.OriginY,
		width:   state.Width,
		street:  state.Street,
	}
	if packer.width <= 0 {
		return nil, fmt.Errorf("invalid width %d", packer.width)
	}
	if packer.street < 0 {
		return nil, fmt.Errorf("invalid street %d", packer.street)
	}
	lastY := 0
	for i, savedShelf := range state.Shelves {
		if savedShelf.Height <= 0 || savedShelf.Width <= 0 {
			return nil, fmt.Errorf("shelf %d has non-positive size", i)
		}
		if savedShelf.NextX < packer.originX {
			return nil, fmt.Errorf("shelf %d next x %d precedes origin %d", i, savedShelf.NextX, packer.originX)
		}
		if i > 0 && savedShelf.Y <= lastY {
			return nil, fmt.Errorf("shelf %d y %d is not below previous shelf", i, savedShelf.Y)
		}
		lastY = savedShelf.Y
		packer.shelves = append(packer.shelves, &shelf{
			y:      savedShelf.Y,
			height: savedShelf.Height,
			width:  savedShelf.Width,
			nextX:  savedShelf.NextX,
		})
	}
	return packer, nil
}

func importYard(state YardState) (*yardState, error) {
	if state.Footprint <= 0 {
		return nil, fmt.Errorf("invalid node footprint %d", state.Footprint)
	}
	if state.Gap < 0 {
		return nil, fmt.Errorf("invalid node gap %d", state.Gap)
	}
	yard := &yardState{
		right:     state.Right,
		top:       state.Top,
		width:     state.Width,
		footprint: state.Footprint,
		gap:       state.Gap,
		pools:     make(map[string]*poolState, len(state.Pools)),
		nodes:     make(map[string]*nodeState, len(state.Nodes)),
		poolOrder: append([]string(nil), state.PoolOrder...),
	}
	capacity := yard.rowCapacity()
	if capacity <= 0 {
		return nil, fmt.Errorf("invalid row capacity %d", capacity)
	}
	for _, rowState := range state.Rows {
		if rowState.Index != len(yard.rows) {
			return nil, fmt.Errorf("row index %d, want %d", rowState.Index, len(yard.rows))
		}
		if len(rowState.Owners) != capacity {
			return nil, fmt.Errorf("row %d has %d owners, want %d", rowState.Index, len(rowState.Owners), capacity)
		}
		yard.rows = append(yard.rows, &yardRow{
			index:  rowState.Index,
			pool:   rowState.Pool,
			owners: append([]string(nil), rowState.Owners...),
		})
	}
	for _, savedPool := range state.Pools {
		if _, exists := yard.pools[savedPool.Name]; exists {
			return nil, fmt.Errorf("duplicate pool %q", savedPool.Name)
		}
		yard.pools[savedPool.Name] = &poolState{
			name:      savedPool.Name,
			firstSeen: savedPool.FirstSeen,
			rows:      append([]int(nil), savedPool.Rows...),
		}
	}
	for _, savedNode := range state.Nodes {
		if _, exists := yard.nodes[savedNode.Name]; exists {
			return nil, fmt.Errorf("duplicate node %q", savedNode.Name)
		}
		node := &nodeState{
			name:      savedNode.Name,
			pool:      savedNode.Pool,
			firstSeen: savedNode.FirstSeen,
			row:       savedNode.Row,
			column:    savedNode.Column,
			yardIndex: savedNode.YardIndex,
		}
		yard.nodes[node.name] = node
	}
	return yard, nil
}

func (e *Engine) importDistrict(state DistrictState) (*districtState, error) {
	if state.Name == "" {
		return nil, fmt.Errorf("layout: district with empty name in state")
	}
	if e.cfg.PlotSideTiles(state.Class) == 0 {
		return nil, fmt.Errorf("layout: district %q has unknown class %q", state.Name, state.Class)
	}
	wantRows := e.cfg.PlotRows(state.Class)
	if len(state.Rows) != wantRows {
		return nil, fmt.Errorf("layout: district %q has %d rows, want %d", state.Name, len(state.Rows), wantRows)
	}
	d := &districtState{
		name:          state.Name,
		system:        state.System,
		namespaceSeen: state.NamespaceSeen,
		class:         state.Class,
		rect:          state.Rect,
		objectCount:   state.ObjectCount,
		firstSeen:     state.FirstSeen,
		lastMigration: state.LastMigration,
		hasMigrated:   state.HasMigrated,
		workloads:     make(map[string]*workloadState, len(state.Workloads)),
	}
	for _, row := range state.Rows {
		d.rows = append(d.rows, rowState{owner: row.Owner})
	}
	if state.Pending != nil {
		d.pending = &pendingState{
			since:   state.Pending.Since,
			reason:  state.Pending.Reason,
			retryAt: state.Pending.RetryAt,
		}
	}
	for _, workloadState := range state.Workloads {
		workload, err := e.importWorkload(d, workloadState)
		if err != nil {
			return nil, fmt.Errorf("layout: district %q: %w", d.name, err)
		}
		if _, exists := d.workloads[workload.ref.Key()]; exists {
			return nil, fmt.Errorf("layout: district %q has duplicate workload %q", d.name, workload.ref.Key())
		}
		d.workloads[workload.ref.Key()] = workload
	}
	for i, row := range d.rows {
		if row.owner == "" {
			continue
		}
		if d.workloads[row.owner] == nil {
			return nil, fmt.Errorf("layout: district %q row %d owned by missing workload %q", d.name, i, row.owner)
		}
	}
	return d, nil
}

func (e *Engine) importWorkload(d *districtState, state WorkloadState) (*workloadState, error) {
	if state.Ref.Namespace == "" || state.Ref.Kind == "" || state.Ref.Name == "" {
		return nil, fmt.Errorf("workload has incomplete ref %+v", state.Ref)
	}
	workload := &workloadState{
		ref:       state.Ref,
		firstSeen: state.FirstSeen,
		rows:      append([]int(nil), state.Rows...),
		pods:      make(map[string]*podState, len(state.Pods)),
		slots:     make(map[int64]string, len(state.Slots)),
	}
	for _, row := range workload.rows {
		if row < 0 || row >= len(d.rows) {
			return nil, fmt.Errorf("workload %q row %d outside district", state.Ref.Key(), row)
		}
	}
	for _, slot := range state.Slots {
		if slot.Row < 0 || slot.Row >= len(d.rows) {
			return nil, fmt.Errorf("workload %q slot row %d outside district", state.Ref.Key(), slot.Row)
		}
		key := slotKey(slot.Row, slot.Column)
		if _, exists := workload.slots[key]; exists {
			return nil, fmt.Errorf("workload %q has duplicate slot %d/%d", state.Ref.Key(), slot.Row, slot.Column)
		}
		workload.slots[key] = slot.Pod
	}
	for _, savedPod := range state.Pods {
		pod := &podState{
			ref:       savedPod.Ref,
			firstSeen: savedPod.FirstSeen,
			workload:  savedPod.Workload,
			node:      savedPod.Node,
			row:       savedPod.Row,
			column:    savedPod.Column,
			placed:    savedPod.Placed,
			reason:    savedPod.Reason,
		}
		if savedPod.Ordinal != nil {
			ordinal := *savedPod.Ordinal
			pod.ordinal = &ordinal
		}
		if pod.workload != state.Ref.Key() {
			return nil, fmt.Errorf("pod %q belongs to workload %q", pod.ref.Key(), pod.workload)
		}
		if _, exists := workload.pods[pod.ref.Key()]; exists {
			return nil, fmt.Errorf("duplicate pod %q", pod.ref.Key())
		}
		if pod.placed {
			if pod.row < 0 || pod.row >= len(d.rows) {
				return nil, fmt.Errorf("pod %q row %d outside district", pod.ref.Key(), pod.row)
			}
			if owner := workload.slots[slotKey(pod.row, pod.column)]; owner != pod.ref.Key() {
				return nil, fmt.Errorf("pod %q placement does not match slot owner %q", pod.ref.Key(), owner)
			}
		}
		workload.pods[pod.ref.Key()] = pod
		e.pods[pod.ref.Key()] = pod
	}
	for key, podKey := range workload.slots {
		pod := workload.pods[podKey]
		if pod == nil {
			return nil, fmt.Errorf("workload %q slot references missing pod %q", state.Ref.Key(), podKey)
		}
		row := int(key >> 32)
		column := int(uint32(key))
		if !pod.placed || pod.row != row || pod.column != column {
			return nil, fmt.Errorf("pod %q slot does not match its placement", podKey)
		}
	}
	return workload, nil
}
