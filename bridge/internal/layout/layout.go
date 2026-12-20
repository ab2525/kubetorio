package layout

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Logger is the minimal logging surface used by the layout engine.
type Logger interface {
	Printf(format string, args ...any)
}

// Announcer receives user-visible layout events. The render layer wires this
// to the in-game announcement path; the layout package itself has no RCON
// dependency.
type Announcer func(Event)

// Option configures an Engine.
type Option func(*Engine)

// WithClock supplies the clock used for overflow rate limiting. Tests use a
// fake clock; production uses time.Now.
func WithClock(clock func() time.Time) Option {
	return func(e *Engine) {
		if clock != nil {
			e.clock = clock
		}
	}
}

// WithLogger sets the logger used for overflow migrations.
func WithLogger(logger Logger) Option {
	return func(e *Engine) {
		if logger != nil {
			e.log = logger
		}
	}
}

// WithAnnouncer sets the callback for user-visible layout events.
func WithAnnouncer(announcer Announcer) Option {
	return func(e *Engine) {
		e.announce = announcer
	}
}

type stdLogger struct{ logger *log.Logger }

func (l stdLogger) Printf(format string, args ...any) { l.logger.Printf(format, args...) }

// Engine is the deterministic, stateful layout engine for one context
// surface. It is safe for concurrent use; callbacks must not call back into
// the engine.
type Engine struct {
	mu sync.Mutex
	// saveMu serialises Save calls so an older export cannot overwrite a
	// newer one when informer goroutines save concurrently.
	saveMu sync.Mutex

	cfg      Config
	clock    func() time.Time
	log      Logger
	announce Announcer

	nextOrder uint64

	plaza          Rect
	street         int
	internetEdge   Rect
	districtPacker *shelfPacker
	systemPacker   *shelfPacker
	yard           *yardState

	districts map[string]*districtState
	pods      map[string]*podState
	events    []Event
}

// New builds an engine. Zero-valued Config fields take the spec defaults.
func New(config Config, opts ...Option) (*Engine, error) {
	cfg := config.withDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	chunk := cfg.ChunkTiles
	street := cfg.StreetChunks * chunk
	plazaSide := cfg.PlazaChunks * chunk
	plaza := Rect{
		X: -plazaSide / 2,
		Y: -plazaSide / 2,
		W: plazaSide,
		H: plazaSide,
	}

	maxPlotSide := 0
	for _, spec := range cfg.PlotClasses {
		maxPlotSide = maxInt(maxPlotSide, spec.Chunks*chunk)
	}

	yardWidth := cfg.NodeYardWidthChunks * chunk
	yardWidth = maxInt(yardWidth, cfg.NodeFootprintTiles+cfg.NodeGapTiles)
	yardRight := plaza.X - street
	yardLeft := yardRight - yardWidth

	districtOriginX := alignUp(plaza.Right()+street, chunk)
	districtOriginY := alignUp(plaza.Y, chunk)
	districtWidth := maxInt(cfg.DistrictFieldWidthChunks*chunk, maxPlotSide)

	systemRight := yardLeft - street
	systemWidth := maxInt(cfg.SystemFieldWidthChunks*chunk, maxPlotSide)
	systemOriginX := alignDown(systemRight-systemWidth, chunk)
	systemOriginY := alignUp(plaza.Bottom()+street, chunk)

	edgeDepth := cfg.InternetEdgeDepthChunks * chunk
	edge := Rect{
		X: alignDown(plaza.X, chunk),
		Y: alignDown(plaza.Y-street-edgeDepth, chunk),
		H: edgeDepth,
	}
	edge.W = districtOriginX + districtWidth - edge.X
	if edge.W < 0 {
		edge.W = 0
	}

	engine := &Engine{
		cfg:            cfg,
		clock:          time.Now,
		log:            stdLogger{log.New(os.Stderr, "kubetorio-layout ", log.LstdFlags)},
		plaza:          plaza,
		street:         street,
		internetEdge:   edge,
		districtPacker: newShelfPacker(districtOriginX, districtOriginY, districtWidth, street),
		systemPacker:   newShelfPacker(systemOriginX, systemOriginY, systemWidth, street),
		yard: &yardState{
			right:     yardRight,
			top:       plaza.Y,
			width:     yardWidth,
			footprint: cfg.NodeFootprintTiles,
			gap:       cfg.NodeGapTiles,
			pools:     make(map[string]*poolState),
			nodes:     make(map[string]*nodeState),
		},
		districts: make(map[string]*districtState),
		pods:      make(map[string]*podState),
	}
	for _, opt := range opts {
		opt(engine)
	}
	return engine, nil
}

// Config returns a copy of the effective configuration.
func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

func (e *Engine) now() time.Time { return e.clock() }

func (e *Engine) nextSeen() uint64 {
	e.nextOrder++
	return e.nextOrder
}

// EnsureNamespace creates a namespace's district on first sight. Later calls
// update the object count used for overflow sizing but never change the
// class: the class is fixed at first sight.
func (e *Engine) EnsureNamespace(spec NamespaceSpec) error {
	if strings.TrimSpace(spec.Name) == "" {
		return fmt.Errorf("layout: namespace name is required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureNamespaceLocked(spec)
	return nil
}

// RemoveNamespace removes a district and everything in it. Other districts do
// not move; the abandoned plot stays as a hole in the shelf packing.
func (e *Engine) RemoveNamespace(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.districts[name]
	if d == nil {
		return
	}
	for _, workload := range d.workloads {
		for key := range workload.pods {
			delete(e.pods, key)
		}
	}
	delete(e.districts, name)
}

// EnsureWorkload claims a row for a workload. Existing workloads keep their
// rows.
func (e *Engine) EnsureWorkload(spec WorkloadSpec) error {
	if strings.TrimSpace(spec.Namespace) == "" || strings.TrimSpace(spec.Name) == "" || strings.TrimSpace(spec.Kind) == "" {
		return fmt.Errorf("layout: workload namespace, kind and name are required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureDistrictLocked(spec.Namespace, 0, false)
	_, err := e.ensureWorkloadLocked(spec.Ref(), e.now())
	return err
}

// RemoveWorkload removes a workload and frees its rows. Other workloads keep
// their rows; freed rows are reused by later workloads.
func (e *Engine) RemoveWorkload(ref WorkloadRef) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.districts[ref.Namespace]
	if d == nil {
		return
	}
	key := ref.Key()
	workload := d.workloads[key]
	if workload == nil {
		return
	}
	for _, row := range workload.rows {
		if row >= 0 && row < len(d.rows) && d.rows[row].owner == key {
			d.rows[row].owner = ""
		}
	}
	for podKey := range workload.pods {
		delete(e.pods, podKey)
	}
	delete(d.workloads, key)
	e.clearPendingIfResolvedLocked(d)
}

// PlacePod assigns a pod to the lowest free slot in its workload's rows, or
// to the loose-pods row for a bare pod. The returned placement has Placed
// false when an overflow migration is deferred.
func (e *Engine) PlacePod(spec PodSpec) (PodPlacement, error) {
	if strings.TrimSpace(spec.Namespace) == "" || strings.TrimSpace(spec.Name) == "" {
		return PodPlacement{}, fmt.Errorf("layout: pod namespace and name are required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.now()
	d := e.ensureDistrictLocked(spec.Namespace, 0, false)
	workloadRef := spec.Workload
	if workloadRef.IsZero() {
		workloadRef = looseWorkloadRef(spec.Namespace)
	} else {
		workloadRef.Namespace = spec.Namespace
		if workloadRef.Name == "" || workloadRef.Kind == "" {
			return PodPlacement{}, fmt.Errorf("layout: pod %s/%s has an incomplete workload ref", spec.Namespace, spec.Name)
		}
	}
	workload, err := e.ensureWorkloadLocked(workloadRef, now)
	if err != nil {
		return PodPlacement{}, err
	}

	key := spec.Ref().Key()
	var firstSeen uint64
	if old := e.pods[key]; old != nil {
		firstSeen = old.firstSeen
		if old.ref.UID != spec.UID {
			firstSeen = e.nextSeen()
		}
		e.removePodLocked(old)
	} else {
		firstSeen = e.nextSeen()
	}

	pod := &podState{
		ref:       spec.Ref(),
		firstSeen: firstSeen,
		workload:  workloadRef.Key(),
		node:      spec.Node,
	}
	if spec.Ordinal != nil {
		ordinal := *spec.Ordinal
		pod.ordinal = &ordinal
	}
	workload.pods[key] = pod
	e.pods[key] = pod
	e.assignPodLocked(d, workload, pod, now)
	return e.podPlacementLocked(d, workload, pod), nil
}

// RemovePod removes a pod and frees its slot. Other pods never move; the
// lowest free slot is reused by the next pod.
func (e *Engine) RemovePod(namespace, name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	pod := e.pods[namespace+"\x00"+name]
	if pod == nil {
		return
	}
	e.removePodLocked(pod)
	if d := e.districts[namespace]; d != nil {
		e.clearPendingIfResolvedLocked(d)
	}
}

// EnsureNode places a node in its pool's rows in the Node Yard.
func (e *Engine) EnsureNode(spec NodeSpec) (NodePlacement, error) {
	if strings.TrimSpace(spec.Name) == "" {
		return NodePlacement{}, fmt.Errorf("layout: node name is required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	oldIndex := -1
	if old := e.yard.nodes[spec.Name]; old != nil {
		oldIndex = old.yardIndex
	}
	node := e.ensureNodeLocked(spec)
	if oldIndex >= 0 && node.yardIndex != oldIndex {
		e.reindexDaemonPodsForNodeLocked(spec.Name, node.yardIndex, e.now())
	}
	return e.nodePlacementLocked(node), nil
}

// RemoveNode removes a node and frees its yard slot. Other nodes keep their
// positions.
func (e *Engine) RemoveNode(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	node := e.yard.nodes[name]
	if node == nil {
		return
	}
	e.removeNodeLocked(node)
}

// Tick retries overflow migrations whose rate-limit window has elapsed. It is
// safe to call periodically; the returned events are those produced by the
// tick.
func (e *Engine) Tick(now time.Time) []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.IsZero() {
		now = e.now()
	}
	start := len(e.events)
	for _, d := range e.sortedDistrictsLocked() {
		if d.pending == nil {
			continue
		}
		e.retryPendingLocked(d, now)
	}
	out := append([]Event(nil), e.events[start:]...)
	return out
}

// Snapshot returns a deep, deterministic copy of the layout.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

// District returns one district layout.
func (e *Engine) District(namespace string) (DistrictLayout, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.districts[namespace]
	if d == nil {
		return DistrictLayout{}, false
	}
	return e.districtLayoutLocked(d), true
}

// Pod returns one pod placement.
func (e *Engine) Pod(namespace, name string) (PodPlacement, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	pod := e.pods[namespace+"\x00"+name]
	if pod == nil {
		return PodPlacement{}, false
	}
	d := e.districts[namespace]
	if d == nil {
		return PodPlacement{}, false
	}
	workload := d.workload(pod.workload)
	if workload == nil {
		return PodPlacement{}, false
	}
	return e.podPlacementLocked(d, workload, pod), true
}

// Node returns one node placement.
func (e *Engine) Node(name string) (NodePlacement, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	node := e.yard.nodes[name]
	if node == nil {
		return NodePlacement{}, false
	}
	return e.nodePlacementLocked(node), true
}

func looseWorkloadRef(namespace string) WorkloadRef {
	return WorkloadRef{Namespace: namespace, Kind: "LoosePods", Name: "loose-pods"}
}

func (e *Engine) ensureDistrictLocked(name string, objectCount int, system bool) *districtState {
	if objectCount < 0 {
		objectCount = 0
	}
	if d := e.districts[name]; d != nil {
		return d
	}
	return e.createDistrictLocked(name, e.cfg.PlotClassForObjects(objectCount), objectCount, system, false)
}

func (e *Engine) ensureNamespaceLocked(spec NamespaceSpec) *districtState {
	objectCount := spec.ObjectCount
	if objectCount < 0 {
		objectCount = 0
	}
	isSystem := spec.System || e.cfg.IsSystemNamespace(spec.Name)
	if d := e.districts[spec.Name]; d != nil {
		d.objectCount = objectCount
		if !d.namespaceSeen {
			d.namespaceSeen = true
			e.reclassifyDistrictLocked(d, e.cfg.PlotClassForObjects(objectCount), isSystem)
		}
		return d
	}
	return e.createDistrictLocked(spec.Name, e.cfg.PlotClassForObjects(objectCount), objectCount, isSystem, true)
}

func (e *Engine) createDistrictLocked(name string, class PlotClass, objectCount int, system, namespaceSeen bool) *districtState {
	side := e.cfg.PlotSideTiles(class)
	isSystem := system || e.cfg.IsSystemNamespace(name)
	packer := e.districtPacker
	if isSystem {
		packer = e.systemPacker
	}
	d := &districtState{
		name:          name,
		system:        isSystem,
		namespaceSeen: namespaceSeen,
		class:         class,
		rect:          packer.allocate(side, side),
		objectCount:   objectCount,
		firstSeen:     e.nextSeen(),
		rows:          make([]rowState, e.cfg.PlotRows(class)),
		workloads:     make(map[string]*workloadState),
	}
	e.districts[name] = d
	return d
}

// reclassifyDistrictLocked handles a namespace object arriving after one of
// its pods or workloads auto-created the district. It only ever grows or
// relocates that namespace's plot; other districts are untouched.
func (e *Engine) reclassifyDistrictLocked(d *districtState, desired PlotClass, system bool) {
	if desired == "" {
		desired = d.class
	}
	if e.cfg.plotIndex(desired) < e.cfg.plotIndex(d.class) {
		desired = d.class // never shrink an already-used plot
	}
	if desired == d.class && system == d.system {
		return
	}
	packer := e.districtPacker
	if system {
		packer = e.systemPacker
	}
	oldRows := d.rows
	d.class = desired
	d.system = system
	d.rect = packer.allocate(e.cfg.PlotSideTiles(desired), e.cfg.PlotSideTiles(desired))
	d.rows = make([]rowState, e.cfg.PlotRows(desired))
	copy(d.rows, oldRows)
	e.reindexIndexedWorkloadsLocked(d)
}

func (e *Engine) ensureWorkloadLocked(ref WorkloadRef, now time.Time) (*workloadState, error) {
	d := e.districts[ref.Namespace]
	if d == nil {
		return nil, fmt.Errorf("layout: district %q does not exist", ref.Namespace)
	}
	key := ref.Key()
	if workload := d.workloads[key]; workload != nil {
		if ref.UID != "" {
			workload.ref.UID = ref.UID
		}
		return workload, nil
	}
	workload := &workloadState{
		ref:       ref,
		firstSeen: e.nextSeen(),
		pods:      make(map[string]*podState),
	}
	d.workloads[key] = workload
	workload.slots = make(map[int64]string)
	e.ensureRowsLocked(d, workload, 1, now, "workload needs a row")
	return workload, nil
}

func (e *Engine) removePodLocked(pod *podState) {
	d := e.districts[pod.ref.Namespace]
	if d == nil {
		return
	}
	workload := d.workloads[pod.workload]
	if workload == nil {
		delete(e.pods, pod.ref.Key())
		return
	}
	if pod.placed {
		delete(workload.slots, slotKey(pod.row, pod.column))
	}
	delete(workload.pods, pod.ref.Key())
	delete(e.pods, pod.ref.Key())
}

func slotKey(row, column int) int64 {
	return int64(row)<<32 | int64(uint32(column))
}

func (e *Engine) assignPodLocked(d *districtState, workload *workloadState, pod *podState, now time.Time) {
	slots := e.cfg.RowSlots(d.class)
	if slots <= 0 {
		pod.placed = false
		pod.reason = "district plot has no pod slots"
		e.markPendingLocked(d, pod.reason, now)
		return
	}

	switch workload.ref.Kind {
	case "StatefulSet":
		ordinal, ok := podOrdinal(pod.ref.Name, pod.ordinal)
		if !ok {
			e.assignRegularPodLocked(d, workload, pod, now)
			return
		}
		e.assignIndexedPodLocked(d, workload, pod, ordinal, now)
	case "DaemonSet":
		if pod.node == "" {
			pod.placed = false
			pod.reason = "daemon pod has no assigned node"
			return
		}
		node := e.ensureNodeLocked(NodeSpec{Name: pod.node})
		e.assignIndexedPodLocked(d, workload, pod, node.yardIndex, now)
	default:
		e.assignRegularPodLocked(d, workload, pod, now)
	}
}

func podOrdinal(name string, override *int) (int, bool) {
	if override != nil {
		if *override < 0 {
			return 0, false
		}
		return *override, true
	}
	dash := strings.LastIndexByte(name, '-')
	if dash < 0 || dash == len(name)-1 {
		return 0, false
	}
	ordinal := 0
	for _, r := range name[dash+1:] {
		if r < '0' || r > '9' {
			return 0, false
		}
		ordinal = ordinal*10 + int(r-'0')
	}
	return ordinal, true
}

func (e *Engine) assignRegularPodLocked(d *districtState, workload *workloadState, pod *podState, now time.Time) {
	if len(workload.rows) == 0 {
		if !e.ensureRowsLocked(d, workload, 1, now, "workload needs a row") {
			pod.placed = false
			pod.reason = "overflow migration pending"
			return
		}
	}
	if row, column, ok := e.lowestFreeSlotLocked(d, workload); ok {
		e.occupyPodSlotLocked(workload, pod, row, column)
		return
	}
	if !e.ensureRowsLocked(d, workload, len(workload.rows)+1, now, "workload needs another row") {
		pod.placed = false
		pod.reason = "overflow migration pending"
		return
	}
	if row, column, ok := e.lowestFreeSlotLocked(d, workload); ok {
		e.occupyPodSlotLocked(workload, pod, row, column)
		return
	}
	pod.placed = false
	pod.reason = "no free pod slot"
	e.markPendingLocked(d, pod.reason, now)
}

func (e *Engine) assignIndexedPodLocked(d *districtState, workload *workloadState, pod *podState, index int, now time.Time) {
	slots := e.cfg.RowSlots(d.class)
	if slots <= 0 {
		pod.placed = false
		pod.reason = "district plot has no pod slots"
		e.markPendingLocked(d, pod.reason, now)
		return
	}
	neededRows := index/slots + 1
	if !e.ensureRowsLocked(d, workload, neededRows, now, "workload needs rows for indexed slots") {
		pod.placed = false
		pod.reason = "overflow migration pending"
		return
	}
	slots = e.cfg.RowSlots(d.class)
	rowPosition := index / slots
	if rowPosition >= len(workload.rows) {
		pod.placed = false
		pod.reason = "indexed slot is outside the workload's rows"
		e.markPendingLocked(d, pod.reason, now)
		return
	}
	row := workload.rows[rowPosition]
	column := index % slots
	if owner := workload.slots[slotKey(row, column)]; owner != "" && owner != pod.ref.Key() {
		pod.placed = false
		pod.reason = "indexed slot is already occupied"
		e.markPendingLocked(d, pod.reason, now)
		return
	}
	e.occupyPodSlotLocked(workload, pod, row, column)
}

func (e *Engine) lowestFreeSlotLocked(d *districtState, workload *workloadState) (int, int, bool) {
	slots := e.cfg.RowSlots(d.class)
	rows := append([]int(nil), workload.rows...)
	sort.Ints(rows)
	for _, row := range rows {
		for column := 0; column < slots; column++ {
			if workload.slots[slotKey(row, column)] == "" {
				return row, column, true
			}
		}
	}
	return 0, 0, false
}

func (e *Engine) occupyPodSlotLocked(workload *workloadState, pod *podState, row, column int) {
	if pod.placed {
		delete(workload.slots, slotKey(pod.row, pod.column))
	}
	pod.row = row
	pod.column = column
	pod.placed = true
	pod.reason = ""
	workload.slots[slotKey(row, column)] = pod.ref.Key()
}

func (e *Engine) ensureRowsLocked(d *districtState, workload *workloadState, needed int, now time.Time, reason string) bool {
	if needed < 1 {
		needed = 1
	}
	for len(workload.rows) < needed {
		missing := needed - len(workload.rows)
		free := d.freeRows()
		if free > 0 {
			take := minInt(free, missing)
			for i := 0; i < take; i++ {
				row := e.lowestFreeRowLocked(d)
				if row < 0 {
					break
				}
				d.rows[row].owner = workload.ref.Key()
				workload.rows = append(workload.rows, row)
			}
			continue
		}

		neededTotal := d.usedRows() + (needed - len(workload.rows))
		if !e.overflowLocked(d, neededTotal, now, reason) {
			return false
		}
	}
	return true
}

func (e *Engine) lowestFreeRowLocked(d *districtState) int {
	for i := range d.rows {
		if d.rows[i].owner == "" {
			return i
		}
	}
	return -1
}

func (e *Engine) overflowLocked(d *districtState, neededRows int, now time.Time, reason string) bool {
	target, ok := e.targetClassLocked(d, neededRows)
	if !ok {
		e.markPendingLocked(d, "district is already at the largest plot class", now)
		return false
	}

	cooldown := e.cfg.OverflowCooldown
	if d.hasMigrated && cooldown >= 0 && now.Before(d.lastMigration.Add(cooldown)) {
		e.markPendingLocked(d, reason, now)
		return false
	}

	oldClass := d.class
	oldRows := d.rows
	packer := e.districtPacker
	if d.system {
		packer = e.systemPacker
	}

	d.class = target
	d.rect = packer.allocate(e.cfg.PlotSideTiles(target), e.cfg.PlotSideTiles(target))
	d.rows = make([]rowState, e.cfg.PlotRows(target))
	copy(d.rows, oldRows)
	d.lastMigration = now
	d.hasMigrated = true
	d.pending = nil
	e.reindexIndexedWorkloadsLocked(d)

	event := Event{
		Kind:      EventOverflow,
		Namespace: d.name,
		From:      oldClass,
		To:        target,
		Reason:    reason,
		At:        now,
		Message: fmt.Sprintf("District %q outgrew plot %s; migrated to %s.",
			d.name, oldClass, target),
	}
	e.events = append(e.events, event)
	e.log.Printf("layout: overflow namespace=%s plot=%s->%s reason=%q", d.name, oldClass, target, reason)
	if e.announce != nil {
		e.announce(event)
	}
	return true
}

// targetClassLocked picks the smallest larger class that fits both the
// required rows and the 2x object headroom. If no class fits, the largest
// larger class is returned so the district still moves once.
func (e *Engine) targetClassLocked(d *districtState, neededRows int) (PlotClass, bool) {
	index := e.cfg.plotIndex(d.class)
	if index < 0 || index+1 >= len(e.cfg.PlotClasses) {
		return "", false
	}
	var largest PlotClass
	for _, spec := range e.cfg.PlotClasses[index+1:] {
		largest = spec.Class
		requiredObjects := 2 * d.objectCount
		if requiredObjects < d.objectCount {
			requiredObjects = int(^uint(0) >> 1)
		}
		if e.cfg.PlotRows(spec.Class) >= neededRows && e.cfg.PlotCapacity(spec.Class) >= requiredObjects {
			return spec.Class, true
		}
	}
	return largest, true
}

func (e *Engine) reindexIndexedWorkloadsLocked(d *districtState) {
	slots := e.cfg.RowSlots(d.class)
	if slots <= 0 {
		return
	}
	for _, workload := range d.workloads {
		if workload.ref.Kind != "StatefulSet" && workload.ref.Kind != "DaemonSet" {
			continue
		}
		type indexedPod struct {
			pod   *podState
			index int
		}
		var indexed []indexedPod
		for _, pod := range e.sortedPodsLocked(workload) {
			index, ok := e.indexedPodSlotLocked(workload, pod)
			if !ok {
				continue
			}
			delete(workload.slots, slotKey(pod.row, pod.column))
			indexed = append(indexed, indexedPod{pod: pod, index: index})
		}
		for _, item := range indexed {
			pod := item.pod
			rowPosition := item.index / slots
			if rowPosition >= len(workload.rows) {
				pod.placed = false
				pod.reason = "indexed slot is outside the workload's rows after migration"
				continue
			}
			row := workload.rows[rowPosition]
			column := item.index % slots
			if owner := workload.slots[slotKey(row, column)]; owner != "" && owner != pod.ref.Key() {
				pod.placed = false
				pod.reason = "indexed slot is already occupied after migration"
				continue
			}
			pod.row = row
			pod.column = column
			pod.placed = true
			pod.reason = ""
			workload.slots[slotKey(row, column)] = pod.ref.Key()
		}
	}
}

func (e *Engine) indexedPodSlotLocked(workload *workloadState, pod *podState) (int, bool) {
	switch workload.ref.Kind {
	case "StatefulSet":
		return podOrdinal(pod.ref.Name, pod.ordinal)
	case "DaemonSet":
		if pod.node == "" {
			return 0, false
		}
		node := e.yard.nodes[pod.node]
		if node == nil {
			return 0, false
		}
		return node.yardIndex, true
	}
	return 0, false
}

func (e *Engine) markPendingLocked(d *districtState, reason string, now time.Time) {
	if d.pending == nil {
		d.pending = &pendingState{since: now, reason: reason}
	} else if d.pending.reason == "" {
		d.pending.reason = reason
	}
	if d.hasMigrated && e.cfg.OverflowCooldown >= 0 {
		d.pending.retryAt = d.lastMigration.Add(e.cfg.OverflowCooldown)
	}
}

func (e *Engine) clearPendingIfResolvedLocked(d *districtState) {
	if d.pending == nil {
		return
	}
	for _, workload := range d.workloads {
		if len(workload.rows) == 0 {
			return
		}
		for _, pod := range workload.pods {
			if !pod.placed {
				return
			}
		}
	}
	d.pending = nil
}

func (e *Engine) retryPendingLocked(d *districtState, now time.Time) {
	for _, workload := range e.sortedWorkloadsLocked(d) {
		if len(workload.rows) == 0 {
			e.ensureRowsLocked(d, workload, 1, now, "retrying deferred workload row")
		}
		for _, pod := range e.sortedPodsLocked(workload) {
			if !pod.placed {
				e.assignPodLocked(d, workload, pod, now)
			}
		}
	}
	e.clearPendingIfResolvedLocked(d)
}

func (e *Engine) ensureNodeLocked(spec NodeSpec) *nodeState {
	poolName := spec.Pool
	if poolName == "" {
		poolName = e.cfg.NodePoolFromLabels(spec.Labels)
	}
	if poolName == "" {
		poolName = "default"
	}
	if existing := e.yard.nodes[spec.Name]; existing != nil {
		if existing.pool == poolName {
			return existing
		}
		e.removeNodeLocked(existing)
	}

	pool := e.yard.pools[poolName]
	if pool == nil {
		pool = &poolState{name: poolName, firstSeen: e.nextSeen()}
		e.yard.pools[poolName] = pool
		e.yard.poolOrder = append(e.yard.poolOrder, poolName)
	}

	row, column := e.allocateNodeSlotLocked(pool)
	node := &nodeState{
		name:      spec.Name,
		pool:      poolName,
		firstSeen: e.nextSeen(),
		row:       row,
		column:    column,
		yardIndex: row*e.yard.rowCapacity() + column,
	}
	e.yard.nodes[spec.Name] = node
	e.yard.rows[row].owners[column] = spec.Name
	return node
}

func (e *Engine) reindexDaemonPodsForNodeLocked(nodeName string, yardIndex int, now time.Time) {
	for _, d := range e.sortedDistrictsLocked() {
		for _, workload := range e.sortedWorkloadsLocked(d) {
			if workload.ref.Kind != "DaemonSet" {
				continue
			}
			for _, pod := range e.sortedPodsLocked(workload) {
				if pod.node == nodeName {
					e.assignIndexedPodLocked(d, workload, pod, yardIndex, now)
				}
			}
		}
	}
}

func (e *Engine) removeNodeLocked(node *nodeState) {
	if row := e.yardRow(node.row); row != nil && node.column >= 0 && node.column < len(row.owners) {
		if row.owners[node.column] == node.name {
			row.owners[node.column] = ""
		}
	}
	delete(e.yard.nodes, node.name)
}

func (e *Engine) yardRow(index int) *yardRow {
	if index < 0 || index >= len(e.yard.rows) {
		return nil
	}
	return e.yard.rows[index]
}

func (e *Engine) allocateNodeSlotLocked(pool *poolState) (int, int) {
	capacity := e.yard.rowCapacity()
	for _, rowIndex := range pool.rows {
		row := e.yardRow(rowIndex)
		if row == nil {
			continue
		}
		for column := 0; column < len(row.owners); column++ {
			if row.owners[column] == "" {
				return rowIndex, column
			}
		}
	}
	rowIndex := len(e.yard.rows)
	row := &yardRow{
		index:  rowIndex,
		pool:   pool.name,
		owners: make([]string, capacity),
	}
	e.yard.rows = append(e.yard.rows, row)
	pool.rows = append(pool.rows, rowIndex)
	return rowIndex, 0
}

func (e *Engine) sortedDistrictsLocked() []*districtState {
	out := make([]*districtState, 0, len(e.districts))
	for _, d := range e.districts {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].firstSeen != out[j].firstSeen {
			return out[i].firstSeen < out[j].firstSeen
		}
		return out[i].name < out[j].name
	})
	return out
}

func (e *Engine) sortedWorkloadsLocked(d *districtState) []*workloadState {
	out := make([]*workloadState, 0, len(d.workloads))
	for _, workload := range d.workloads {
		out = append(out, workload)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].firstSeen != out[j].firstSeen {
			return out[i].firstSeen < out[j].firstSeen
		}
		return out[i].ref.Key() < out[j].ref.Key()
	})
	return out
}

func (e *Engine) sortedPodsLocked(workload *workloadState) []*podState {
	out := make([]*podState, 0, len(workload.pods))
	for _, pod := range workload.pods {
		out = append(out, pod)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].firstSeen != out[j].firstSeen {
			return out[i].firstSeen < out[j].firstSeen
		}
		return out[i].ref.Key() < out[j].ref.Key()
	})
	return out
}

func (e *Engine) snapshotLocked() Snapshot {
	snapshot := Snapshot{
		Geography: e.geographyLocked(),
		Events:    append([]Event(nil), e.events...),
	}
	for _, d := range e.sortedDistrictsLocked() {
		snapshot.Districts = append(snapshot.Districts, e.districtLayoutLocked(d))
	}
	nodes := make([]*nodeState, 0, len(e.yard.nodes))
	for _, node := range e.yard.nodes {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].firstSeen != nodes[j].firstSeen {
			return nodes[i].firstSeen < nodes[j].firstSeen
		}
		return nodes[i].name < nodes[j].name
	})
	for _, node := range nodes {
		snapshot.Nodes = append(snapshot.Nodes, e.nodePlacementLocked(node))
	}
	return snapshot
}

func (e *Engine) districtLayoutLocked(d *districtState) DistrictLayout {
	inner := e.innerRectLocked(d.rect)
	layout := DistrictLayout{
		Namespace:     d.name,
		System:        d.system,
		NamespaceSeen: d.namespaceSeen,
		Class:         d.class,
		Rect:          d.rect,
		Inner:         inner,
		Warehouse:     e.warehouseRectLocked(d.rect),
		ObjectCount:   d.objectCount,
		FirstSeen:     d.firstSeen,
	}
	if d.hasMigrated {
		migration := d.lastMigration
		layout.LastMigration = &migration
	}
	if d.pending != nil {
		pending := Pending{
			Namespace: d.name,
			Reason:    d.pending.reason,
			Since:     d.pending.since,
			RetryAt:   d.pending.retryAt,
		}
		layout.Pending = &pending
	}
	slots := e.cfg.RowSlots(d.class)
	for i, row := range d.rows {
		rowRect := Rect{
			X: inner.X,
			Y: inner.Y + i*e.cfg.RowDepthTiles,
			W: inner.W,
			H: e.cfg.RowDepthTiles,
		}
		headerWidth := minInt(e.cfg.RowHeaderTiles, inner.W)
		layout.Rows = append(layout.Rows, RowLayout{
			Index:    i,
			Rect:     rowRect,
			Header:   Rect{X: inner.X, Y: rowRect.Y, W: headerWidth, H: e.cfg.RowDepthTiles},
			Slots:    slots,
			Workload: row.owner,
		})
	}
	for _, workload := range e.sortedWorkloadsLocked(d) {
		workloadLayout := WorkloadLayout{
			Ref:       workload.ref,
			FirstSeen: workload.firstSeen,
			Rows:      append([]int(nil), workload.rows...),
		}
		for _, pod := range e.sortedPodsLocked(workload) {
			workloadLayout.Pods = append(workloadLayout.Pods, e.podPlacementLocked(d, workload, pod))
		}
		layout.Workloads = append(layout.Workloads, workloadLayout)
	}
	return layout
}

func (e *Engine) podPlacementLocked(d *districtState, workload *workloadState, pod *podState) PodPlacement {
	placement := PodPlacement{
		Namespace: pod.ref.Namespace,
		Name:      pod.ref.Name,
		UID:       pod.ref.UID,
		Workload:  workload.ref,
		Node:      pod.node,
		Placed:    pod.placed,
		Reason:    pod.reason,
	}
	if !pod.placed {
		return placement
	}
	inner := e.innerRectLocked(d.rect)
	slotX := inner.X + e.cfg.RowHeaderTiles + pod.column*e.cfg.PodSlotTiles
	rowY := inner.Y + pod.row*e.cfg.RowDepthTiles
	footprint := Rect{
		X: slotX,
		Y: rowY + 2, // belt 1 + inserter 1
		W: 3,
		H: 3,
	}
	placement.Row = pod.row
	placement.Column = pod.column
	placement.Rect = footprint
	placement.Pos = footprint.Center()
	return placement
}

func (e *Engine) nodePlacementLocked(node *nodeState) NodePlacement {
	x := e.yard.right - e.yard.footprint - node.column*(e.yard.footprint+e.yard.gap)
	y := rowY(e.yard, node.row)
	rect := Rect{X: x, Y: y, W: e.yard.footprint, H: e.yard.footprint}
	return NodePlacement{
		Name:      node.name,
		Pool:      node.pool,
		FirstSeen: node.firstSeen,
		Row:       node.row,
		Column:    node.column,
		YardIndex: node.yardIndex,
		Rect:      rect,
		Pos:       rect.Center(),
	}
}

func (e *Engine) innerRectLocked(plot Rect) Rect {
	margin := e.cfg.DistrictInnerMarginTiles
	return Rect{
		X: plot.X + margin,
		Y: plot.Y + margin,
		W: maxInt(0, plot.W-2*margin),
		H: maxInt(0, plot.H-2*margin),
	}
}

func (e *Engine) warehouseRectLocked(plot Rect) Rect {
	inner := e.innerRectLocked(plot)
	height := minInt(e.cfg.WarehouseStripTiles, inner.H)
	return Rect{X: inner.X, Y: inner.Bottom() - height, W: inner.W, H: height}
}

func (e *Engine) geographyLocked() Geography {
	yardHeight := maxInt(e.plaza.H, e.yard.bottom()-e.yard.top)
	district := e.districtPacker.usedRect()
	system := e.systemPacker.usedRect()
	return Geography{
		Plaza: e.plaza,
		NodeYard: Rect{
			X: e.yard.right - e.yard.width,
			Y: e.yard.top,
			W: e.yard.width,
			H: yardHeight,
		},
		InternetEdge: e.internetEdge,
		SystemQuarter: Rect{
			X: e.systemPacker.originX,
			Y: e.systemPacker.originY,
			W: maxInt(e.systemPacker.width, system.W),
			H: maxInt(e.plaza.H, system.H),
		},
		DistrictField: Rect{
			X: e.districtPacker.originX,
			Y: e.districtPacker.originY,
			W: maxInt(e.districtPacker.width, district.W),
			H: maxInt(e.plaza.H, district.H),
		},
	}
}
