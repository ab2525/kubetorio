package layout

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
)

// RebuildFromDump reconstructs an engine from a complete /kt-dump snapshot.
// It is the recovery path when the bbolt layout store is lost but the
// Factorio save still exists.
//
// The dump is the rendered world, so the reconstruction uses the same layout
// geometry as the renderer: namespace zones give the plot rectangles, kt-node
// entities give yard slots, kt-workload-header entities give row ownership,
// and kt-pod entities give pod slots. Identity comes from the entity tags
// (namespace, role, workload, pod, node, pool) with fallbacks to the
// conventional key/label forms used by the fixture and renderer. Every
// observed object keeps its current position. Allocation history that is not
// represented in the world (abandoned shelves/rows and exact first-seen
// sequence numbers) is re-derived deterministically; future allocations still
// avoid every observed object.
func RebuildFromDump(snapshot oracle.Snapshot, config Config, opts ...Option) (*Engine, error) {
	engine, err := New(config, opts...)
	if err != nil {
		return nil, err
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if err := engine.rebuildFromDumpLocked(snapshot); err != nil {
		return nil, err
	}
	return engine, nil
}

// Optional zone flags that carry the namespace-seen bit through /kt-dump.
// A zone is the rendering of a district, but a district can be auto-created by
// a pod before its Namespace object arrives. The renderer should pass one of
// these flags so a rebuild can preserve that distinction.
const (
	ZoneFlagNamespaceSeen   = "kt-namespace-seen"
	ZoneFlagNamespaceUnseen = "kt-namespace-unseen"
)

type districtZone struct {
	namespace     string
	system        bool
	namespaceSeen bool
	class         PlotClass
	rect          Rect
}

type observedEntity struct {
	role         string
	namespace    string
	name         string
	workload     string
	workloadKind string
	node         string
	pool         string
	uid          string
	ordinal      *int
	pos          oracle.Position
}

type observedPod struct {
	namespace    string
	name         string
	uid          string
	workloadName string
	workloadKind string
	node         string
	ordinal      *int
	pos          oracle.Position
}

type observedNode struct {
	name string
	pool string
	pos  oracle.Position
}

func (e *Engine) rebuildFromDumpLocked(snapshot oracle.Snapshot) error {
	zones, err := e.districtZonesFromDump(snapshot)
	if err != nil {
		return err
	}

	// Keep the fixed geometry New computed from config, but discard all
	// allocation state.
	districtPacker := newShelfPacker(
		e.districtPacker.originX, e.districtPacker.originY,
		e.districtPacker.width, e.districtPacker.street)
	systemPacker := newShelfPacker(
		e.systemPacker.originX, e.systemPacker.originY,
		e.systemPacker.width, e.systemPacker.street)
	yard := &yardState{
		right:     e.yard.right,
		top:       e.yard.top,
		width:     e.yard.width,
		footprint: e.yard.footprint,
		gap:       e.yard.gap,
		pools:     make(map[string]*poolState),
		nodes:     make(map[string]*nodeState),
	}
	e.districtPacker = districtPacker
	e.systemPacker = systemPacker
	e.yard = yard
	e.districts = make(map[string]*districtState, len(zones))
	e.pods = make(map[string]*podState)
	e.events = nil
	e.nextOrder = 0

	for name, zone := range zones {
		d := &districtState{
			name:          name,
			system:        zone.system,
			namespaceSeen: zone.namespaceSeen,
			class:         zone.class,
			rect:          zone.rect,
			rows:          make([]rowState, e.cfg.PlotRows(zone.class)),
			workloads:     make(map[string]*workloadState),
		}
		e.districts[name] = d
	}

	entities, nodes, err := e.observeDumpEntities(snapshot)
	if err != nil {
		return err
	}

	// The packers must know about every observed plot so future allocations
	// append after them instead of overlapping them.
	e.districtPacker.shelves = rebuildShelves(e.districtPacker, e.districtRectsLocked(false))
	e.systemPacker.shelves = rebuildShelves(e.systemPacker, e.districtRectsLocked(true))

	if err := e.rebuildYardLocked(nodes); err != nil {
		return err
	}
	if err := e.rebuildWorkloadsAndPodsLocked(entities); err != nil {
		return err
	}
	e.assignRebuiltFirstSeenLocked()
	return nil
}

func (e *Engine) districtRectsLocked(system bool) []Rect {
	var rects []Rect
	for _, d := range e.districts {
		if d.system == system {
			rects = append(rects, d.rect)
		}
	}
	return rects
}

// rebuildShelves re-creates the next-fit shelf state from the plots that are
// still present. Shelves are ordered by y; within a shelf plots are ordered by
// x. nextX is the first free position after the rightmost observed plot.
func rebuildShelves(packer *shelfPacker, rects []Rect) []*shelf {
	if len(rects) == 0 {
		return nil
	}
	byY := make(map[int][]Rect)
	for _, rect := range rects {
		byY[rect.Y] = append(byY[rect.Y], rect)
	}
	ys := make([]int, 0, len(byY))
	for y := range byY {
		ys = append(ys, y)
	}
	sort.Ints(ys)

	shelves := make([]*shelf, 0, len(ys))
	for _, y := range ys {
		row := byY[y]
		sort.Slice(row, func(i, j int) bool { return row[i].X < row[j].X })
		shelf := &shelf{y: y, width: packer.width}
		right := packer.originX
		for _, rect := range row {
			if rect.H > shelf.height {
				shelf.height = rect.H
			}
			if rect.W > shelf.width {
				shelf.width = rect.W
			}
			if r := rect.Right() + packer.street; r > right {
				right = r
			}
		}
		shelf.nextX = right
		shelves = append(shelves, shelf)
	}
	return shelves
}

func (e *Engine) districtZonesFromDump(snapshot oracle.Snapshot) (map[string]districtZone, error) {
	zones := make(map[string]districtZone)
	ids := make([]string, 0, len(snapshot.Zones))
	for id := range snapshot.Zones {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		zone := snapshot.Zones[id]
		name, system, ok := districtZoneIdentity(zone)
		if !ok {
			continue
		}
		rect, err := rectFromOracle(zone.Rect)
		if err != nil {
			return nil, fmt.Errorf("layout: zone %q: %w", id, err)
		}
		class, ok := e.cfg.plotClassForRect(rect)
		if !ok {
			return nil, fmt.Errorf("layout: zone %q rect %v does not match a configured plot class", id, rect)
		}
		if _, exists := zones[name]; exists {
			return nil, fmt.Errorf("layout: duplicate district zone for namespace %q", name)
		}
		zones[name] = districtZone{
			namespace:     name,
			system:        system || e.cfg.IsSystemNamespace(name),
			namespaceSeen: zoneNamespaceSeen(zone.Flags),
			class:         class,
			rect:          rect,
		}
	}
	return zones, nil
}

func districtZoneIdentity(zone oracle.Zone) (name string, system, ok bool) {
	kind := strings.ToLower(strings.TrimSpace(zone.Kind))
	id := zone.ID
	if id == "" {
		id = zone.Key
	}
	districtKind := kind == "namespace" || kind == "district" ||
		kind == "system" || kind == "namespace-district"
	switch {
	case strings.HasPrefix(id, "namespace/"):
		name = strings.TrimPrefix(id, "namespace/")
	case strings.HasPrefix(id, "district/"):
		name = strings.TrimPrefix(id, "district/")
	case strings.HasPrefix(id, "system/"):
		name = strings.TrimPrefix(id, "system/")
		system = true
	case districtKind:
		name = id
	default:
		return "", false, false
	}
	// The renderer keys zones by the Kubernetes UID (namespace/<uid>) while
	// entity tags carry the namespace name. The zone label is the name, so
	// use it when the id suffix is a UID. Hand-written fixtures whose id
	// already ends in the name keep using that suffix.
	if looksLikeUID(name) && strings.TrimSpace(zone.Label) != "" {
		name = strings.TrimSpace(zone.Label)
	}
	if name == "" {
		return "", false, false
	}
	return name, system || kind == "system", true
}

func looksLikeUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := 0; i < len(value); i++ {
		switch i {
		case 8, 13, 18, 23:
			if value[i] != '-' {
				return false
			}
		default:
			c := value[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

// zoneNamespaceSeen defaults to true because a namespace zone normally means
// the Namespace object was observed. The explicit unseen flag is what a
// renderer uses for a district that a pod or workload auto-created first.
func zoneNamespaceSeen(flags []string) bool {
	seen, unseen := false, false
	for _, flag := range flags {
		switch flag {
		case ZoneFlagNamespaceSeen:
			seen = true
		case ZoneFlagNamespaceUnseen:
			unseen = true
		}
	}
	if unseen && !seen {
		return false
	}
	return true
}

func (c Config) plotClassForRect(rect Rect) (PlotClass, bool) {
	for _, spec := range c.PlotClasses {
		side := c.PlotSideTiles(spec.Class)
		if rect.W == side && rect.H == side {
			return spec.Class, true
		}
	}
	return "", false
}

func rectFromOracle(rect oracle.Rect) (Rect, error) {
	values := []float64{rect.X, rect.Y, rect.W, rect.H}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value-math.Round(value)) > 1e-6 {
			return Rect{}, fmt.Errorf("rect %+v is not in whole tiles", rect)
		}
	}
	return Rect{
		X: int(math.Round(rect.X)),
		Y: int(math.Round(rect.Y)),
		W: int(math.Round(rect.W)),
		H: int(math.Round(rect.H)),
	}, nil
}

func (e *Engine) observeDumpEntities(snapshot oracle.Snapshot) ([]observedEntity, []observedNode, error) {
	keys := make([]string, 0, len(snapshot.Entities))
	for key := range snapshot.Entities {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var entities []observedEntity
	var nodes []observedNode
	for _, key := range keys {
		entity := snapshot.Entities[key]
		observed := identifyDumpedEntity(entity)
		switch observed.role {
		case "node":
			if observed.name == "" {
				return nil, nil, fmt.Errorf("layout: node entity %q has no node name", key)
			}
			nodes = append(nodes, observedNode{
				name: observed.name,
				pool: observed.pool,
				pos:  entity.Position,
			})
		case "pod", "workload":
			if observed.namespace == "" {
				if len(e.districts) == 1 {
					for name := range e.districts {
						observed.namespace = name
					}
				} else if district := e.districtAtPosition(entity.Position); district != nil {
					observed.namespace = district.name
				} else {
					return nil, nil, fmt.Errorf("layout: %s entity %q has no namespace tag and is outside every district", observed.role, key)
				}
			}
			if e.districts[observed.namespace] == nil {
				return nil, nil, fmt.Errorf("layout: %s entity %q references namespace %q with no district zone", observed.role, key, observed.namespace)
			}
			entities = append(entities, observed)
		}
	}
	return entities, nodes, nil
}

func (e *Engine) districtAtPosition(pos oracle.Position) *districtState {
	for _, district := range e.districts {
		if positionInRect(pos, district.rect) {
			return district
		}
	}
	return nil
}

// identifyDumpedEntity maps the renderer's opaque entity tags back to layout
// identities. The renderer writes namespace, role, workload, pod, node and
// pool tags; the key and label fallbacks keep older fixtures usable.
func identifyDumpedEntity(entity oracle.Entity) observedEntity {
	tags := entity.Tags
	tag := func(keys ...string) string {
		for _, key := range keys {
			if value := strings.TrimSpace(tags[key]); value != "" {
				return value
			}
		}
		return ""
	}
	key := entity.Key
	suffix := key
	if index := strings.IndexByte(key, '/'); index >= 0 {
		suffix = key[index+1:]
	}
	labelFirst, labelSecond := splitLabel(entity.Label)

	observed := observedEntity{
		role:         tag("role"),
		namespace:    tag("namespace", "ns"),
		workload:     tag("workload", "workload_name"),
		workloadKind: tag("workload_kind", "workload-kind"),
		node:         tag("node", "node_name"),
		pool:         tag("pool", "node_pool"),
		uid:          tag("uid", "pod_uid", "node_uid"),
		pos:          entity.Position,
	}
	if observed.role == "" {
		switch {
		case entity.Proto == "kt-pod" || strings.HasPrefix(key, "pod/"):
			observed.role = "pod"
		case entity.Proto == "kt-node" || strings.HasPrefix(key, "node/"):
			observed.role = "node"
		case entity.Proto == "kt-workload-header" || strings.HasPrefix(key, "workload/"):
			observed.role = "workload"
		}
	}
	switch observed.role {
	case "workload-header", "workload_header", "header":
		observed.role = "workload"
	}
	switch observed.role {
	case "pod":
		observed.name = tag("pod", "pod_name", "name")
		if observed.name == "" {
			observed.name = labelSecond
		}
		if observed.name == "" {
			observed.name = suffix
		}
		if observed.workloadKind == "" {
			observed.workloadKind = tag("kind")
		}
		if observed.workload == "" {
			observed.workload = tag("owner")
		}
		if ordinal := tag("ordinal"); ordinal != "" {
			if value, err := strconv.Atoi(ordinal); err == nil && value >= 0 {
				observed.ordinal = &value
			}
		}
	case "node":
		observed.name = tag("node", "node_name", "name")
		if observed.name == "" {
			observed.name = labelSecond
		}
		if observed.name == "" {
			observed.name = suffix
		}
	case "workload":
		observed.name = tag("workload", "workload_name", "name")
		if observed.name == "" {
			observed.name = labelSecond
		}
		if observed.name == "" {
			observed.name = suffix
		}
		if observed.workloadKind == "" {
			observed.workloadKind = labelFirst
		}
		if observed.workloadKind == "" {
			observed.workloadKind = tag("kind")
		}
	}
	if observed.uid == "" && suffix != "" && suffix != observed.name &&
		(strings.HasPrefix(key, observed.role+"/") || observed.role == "pod" || observed.role == "node") {
		observed.uid = suffix
	}
	return observed
}

func splitLabel(label string) (string, string) {
	if index := strings.IndexByte(label, '/'); index >= 0 {
		return label[:index], label[index+1:]
	}
	return "", label
}

func (e *Engine) rebuildYardLocked(nodes []observedNode) error {
	type placement struct {
		node      observedNode
		row, col  int
		yardIndex int
	}
	placements := make([]placement, 0, len(nodes))
	maxRow := -1
	for _, node := range nodes {
		row, column, ok := e.yardSlotForPosition(node.pos)
		if !ok {
			return fmt.Errorf("layout: node %q position %+v is outside the Node Yard", node.name, node.pos)
		}
		if row > maxRow {
			maxRow = row
		}
		placements = append(placements, placement{
			node:      node,
			row:       row,
			col:       column,
			yardIndex: row*e.yard.rowCapacity() + column,
		})
	}

	capacity := e.yard.rowCapacity()
	for row := 0; row <= maxRow; row++ {
		e.yard.rows = append(e.yard.rows, &yardRow{
			index:  row,
			owners: make([]string, capacity),
		})
	}
	poolRows := make(map[string]map[int]bool)
	for _, placement := range placements {
		pool := placement.node.pool
		if pool == "" {
			pool = "default"
		}
		if e.yard.rows[placement.row].pool == "" {
			e.yard.rows[placement.row].pool = pool
		} else if e.yard.rows[placement.row].pool != pool {
			return fmt.Errorf("layout: yard row %d has nodes from pools %q and %q",
				placement.row, e.yard.rows[placement.row].pool, pool)
		}
		if e.yard.rows[placement.row].owners[placement.col] != "" {
			return fmt.Errorf("layout: nodes %q and %q share yard slot %d/%d",
				e.yard.rows[placement.row].owners[placement.col], placement.node.name,
				placement.row, placement.col)
		}
		e.yard.rows[placement.row].owners[placement.col] = placement.node.name
		if poolRows[pool] == nil {
			poolRows[pool] = make(map[int]bool)
		}
		poolRows[pool][placement.row] = true
		e.yard.nodes[placement.node.name] = &nodeState{
			name:      placement.node.name,
			pool:      pool,
			row:       placement.row,
			column:    placement.col,
			yardIndex: placement.yardIndex,
		}
	}

	poolNames := make([]string, 0, len(poolRows))
	for pool := range poolRows {
		poolNames = append(poolNames, pool)
	}
	sort.Slice(poolNames, func(i, j int) bool {
		a, b := poolRows[poolNames[i]], poolRows[poolNames[j]]
		aMin, bMin := minIntKey(a), minIntKey(b)
		if aMin != bMin {
			return aMin < bMin
		}
		return poolNames[i] < poolNames[j]
	})
	for _, pool := range poolNames {
		rows := intSetSorted(poolRows[pool])
		e.yard.poolOrder = append(e.yard.poolOrder, pool)
		e.yard.pools[pool] = &poolState{name: pool, rows: rows}
	}
	return nil
}

func (e *Engine) yardSlotForPosition(pos oracle.Position) (int, int, bool) {
	yard := e.yard
	capacity := yard.rowCapacity()
	if capacity <= 0 {
		return 0, 0, false
	}
	row := int(math.Floor((pos.Y - float64(yard.top)) / float64(yard.footprint+yard.gap)))
	column := int(math.Floor((float64(yard.right) - pos.X) / float64(yard.footprint+yard.gap)))
	if row < 0 || column < 0 || column >= capacity {
		return 0, 0, false
	}
	rect := e.nodeRectFor(row, column)
	if !positionInRect(pos, rect) {
		return 0, 0, false
	}
	return row, column, true
}

func (e *Engine) nodeRectFor(row, column int) Rect {
	x := e.yard.right - e.yard.footprint - column*(e.yard.footprint+e.yard.gap)
	y := rowY(e.yard, row)
	return Rect{X: x, Y: y, W: e.yard.footprint, H: e.yard.footprint}
}

func positionInRect(pos oracle.Position, rect Rect) bool {
	const epsilon = 1e-6
	return pos.X >= float64(rect.X)-epsilon && pos.X <= float64(rect.Right())+epsilon &&
		pos.Y >= float64(rect.Y)-epsilon && pos.Y <= float64(rect.Bottom())+epsilon
}

func minIntKey(values map[int]bool) int {
	min := 0
	first := true
	for value := range values {
		if first || value < min {
			min = value
			first = false
		}
	}
	return min
}

func intSetSorted(values map[int]bool) []int {
	out := make([]int, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Ints(out)
	return out
}

func (e *Engine) rebuildWorkloadsAndPodsLocked(entities []observedEntity) error {
	workloads := make(map[string]*workloadBuilder)
	var pods []observedPod

	for _, entity := range entities {
		switch entity.role {
		case "workload":
			if entity.name == "" {
				return fmt.Errorf("layout: workload entity in namespace %q has no workload name", entity.namespace)
			}
			kind := entity.workloadKind
			if kind == "" {
				kind = "Deployment"
			}
			key := entity.namespace + "\x00" + kind + "\x00" + entity.name
			builder := workloads[key]
			if builder == nil {
				builder = &workloadBuilder{
					namespace: entity.namespace,
					kind:      kind,
					name:      entity.name,
					rows:      make(map[int]bool),
				}
				workloads[key] = builder
			}
			d := e.districts[entity.namespace]
			row, ok := e.rowForPosition(d, entity.pos)
			if !ok {
				return fmt.Errorf("layout: workload %s/%s header position %+v is outside its district",
					entity.namespace, entity.name, entity.pos)
			}
			builder.rows[row] = true
		case "pod":
			if entity.name == "" {
				return fmt.Errorf("layout: pod entity in namespace %q has no pod name", entity.namespace)
			}
			pods = append(pods, observedPod{
				namespace:    entity.namespace,
				name:         entity.name,
				uid:          entity.uid,
				workloadName: entity.workload,
				workloadKind: entity.workloadKind,
				node:         entity.node,
				ordinal:      entity.ordinal,
				pos:          entity.pos,
			})
		}
	}

	// Resolve pod workload kinds after all headers have been seen. A pod may
	// share a workload name with a header whose kind is only on the header.
	workloadsByName := make(map[string][]*workloadBuilder)
	headerByRow := make(map[string]map[int]*workloadBuilder)
	for _, workload := range workloads {
		key := workload.namespace + "\x00" + workload.name
		workloadsByName[key] = append(workloadsByName[key], workload)
		if headerByRow[workload.namespace] == nil {
			headerByRow[workload.namespace] = make(map[int]*workloadBuilder)
		}
		for row := range workload.rows {
			headerByRow[workload.namespace][row] = workload
		}
	}
	for _, pod := range pods {
		d := e.districts[pod.namespace]
		row, column, ok := e.slotForPosition(d, pod.pos)
		if !ok {
			return fmt.Errorf("layout: pod %s/%s position %+v is outside its district slots",
				pod.namespace, pod.name, pod.pos)
		}

		name := pod.workloadName
		kind := pod.workloadKind
		if name == "" {
			if owner := headerByRow[pod.namespace][row]; owner != nil {
				name, kind = owner.name, owner.kind
			} else {
				ref := looseWorkloadRef(pod.namespace)
				name, kind = ref.Name, ref.Kind
			}
		} else if kind == "" {
			candidates := workloadsByName[pod.namespace+"\x00"+name]
			if len(candidates) == 1 {
				kind = candidates[0].kind
			} else {
				kind = "Deployment"
			}
		}
		key := pod.namespace + "\x00" + kind + "\x00" + name
		builder := workloads[key]
		if builder == nil {
			builder = &workloadBuilder{
				namespace: pod.namespace,
				kind:      kind,
				name:      name,
				rows:      make(map[int]bool),
			}
			workloads[key] = builder
			workloadsByName[pod.namespace+"\x00"+name] = append(
				workloadsByName[pod.namespace+"\x00"+name], builder)
		}
		builder.rows[row] = true

		workloadRef := WorkloadRef{Namespace: pod.namespace, Kind: kind, Name: name}
		workloadKey := workloadRef.Key()
		if d.rows[row].owner != "" && d.rows[row].owner != workloadKey {
			return fmt.Errorf("layout: row %d in namespace %q is claimed by both %q and %q",
				row, pod.namespace, d.rows[row].owner, workloadKey)
		}
		d.rows[row].owner = workloadKey

		podRef := PodRef{Namespace: pod.namespace, Name: pod.name, UID: pod.uid}
		podState := &podState{
			ref:      podRef,
			workload: workloadKey,
			node:     pod.node,
			row:      row,
			column:   column,
			placed:   true,
		}
		if pod.ordinal != nil {
			ordinal := *pod.ordinal
			podState.ordinal = &ordinal
		}
		if kind == "StatefulSet" && podState.ordinal == nil {
			if ordinal, ok := podOrdinal(pod.name, nil); ok {
				podState.ordinal = &ordinal
			}
		}
		if _, exists := e.pods[podRef.Key()]; exists {
			return fmt.Errorf("layout: duplicate pod %s/%s in dump", pod.namespace, pod.name)
		}
		e.pods[podRef.Key()] = podState
		builder.pods = append(builder.pods, podState)
	}

	// Materialise workload state and row claims.
	for _, builder := range workloads {
		d := e.districts[builder.namespace]
		workload := &workloadState{
			ref: WorkloadRef{
				Namespace: builder.namespace,
				Kind:      builder.kind,
				Name:      builder.name,
			},
			rows:  e.rebuiltWorkloadRows(d, builder),
			pods:  make(map[string]*podState, len(builder.pods)),
			slots: make(map[int64]string),
		}
		for _, row := range workload.rows {
			if d.rows[row].owner != "" && d.rows[row].owner != workload.ref.Key() {
				return fmt.Errorf("layout: row %d in namespace %q is claimed by both %q and %q",
					row, d.name, d.rows[row].owner, workload.ref.Key())
			}
			d.rows[row].owner = workload.ref.Key()
		}
		if workload.ref.Kind == "DaemonSet" {
			// A daemon pod's slot index is its node's yard index. Its
			// district row is workload.rows[index/slots], so recover the
			// node from the row's position within the workload, not from
			// the absolute district row.
			slots := e.cfg.RowSlots(d.class)
			for _, pod := range builder.pods {
				if pod.node != "" {
					continue
				}
				rowPosition := indexOfInt(workload.rows, pod.row)
				if rowPosition < 0 {
					continue
				}
				if node := e.nodeByYardIndex(rowPosition*slots + pod.column); node != nil {
					pod.node = node.name
				}
			}
		}
		for _, pod := range builder.pods {
			workload.pods[pod.ref.Key()] = pod
			if pod.placed {
				workload.slots[slotKey(pod.row, pod.column)] = pod.ref.Key()
			}
		}
		if _, exists := d.workloads[workload.ref.Key()]; exists {
			return fmt.Errorf("layout: duplicate workload %q in dump", workload.ref.Key())
		}
		d.workloads[workload.ref.Key()] = workload
	}
	return nil
}

type workloadBuilder struct {
	namespace string
	kind      string
	name      string
	rows      map[int]bool
	pods      []*podState
}

// rebuiltWorkloadRows returns claimed rows in allocation order. StatefulSet
// and DaemonSet rows must follow their indexed slot positions; regular
// workloads use ascending row order, which is also the order lowest-free
// allocation scans.
func indexOfInt(values []int, target int) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return -1
}

func (e *Engine) rebuiltWorkloadRows(d *districtState, builder *workloadBuilder) []int {
	rows := intSetSorted(builder.rows)
	if len(rows) == 0 {
		return nil
	}
	slots := e.cfg.RowSlots(d.class)
	if slots <= 0 || (builder.kind != "StatefulSet" && builder.kind != "DaemonSet") {
		return rows
	}

	claim := make([]int, len(rows))
	for i := range claim {
		claim[i] = -1
	}
	used := make(map[int]bool)
	for _, pod := range builder.pods {
		index, ok := e.rebuiltPodIndex(builder.kind, pod)
		if !ok {
			continue
		}
		position := index / slots
		if position < 0 || position >= len(claim) {
			continue
		}
		if claim[position] == -1 {
			claim[position] = pod.row
			used[pod.row] = true
		}
	}
	remaining := make([]int, 0, len(rows))
	for _, row := range rows {
		if !used[row] {
			remaining = append(remaining, row)
		}
	}
	next := 0
	for i := range claim {
		if claim[i] != -1 {
			continue
		}
		if next < len(remaining) {
			claim[i] = remaining[next]
			next++
		}
	}
	// Defensive fallback; normal dumps fill every position above.
	for i := range claim {
		if claim[i] == -1 {
			claim[i] = rows[i]
		}
	}
	return claim
}

func (e *Engine) rebuiltPodIndex(kind string, pod *podState) (int, bool) {
	switch kind {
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

func (e *Engine) nodeByYardIndex(yardIndex int) *nodeState {
	for _, node := range e.yard.nodes {
		if node.yardIndex == yardIndex {
			return node
		}
	}
	return nil
}

func (e *Engine) rowForPosition(d *districtState, pos oracle.Position) (int, bool) {
	inner := e.innerRectLocked(d.rect)
	if pos.Y < float64(inner.Y) || pos.Y >= float64(inner.Bottom()) {
		return 0, false
	}
	row := int(math.Floor((pos.Y - float64(inner.Y)) / float64(e.cfg.RowDepthTiles)))
	if row < 0 || row >= len(d.rows) {
		return 0, false
	}
	return row, true
}

func (e *Engine) slotForPosition(d *districtState, pos oracle.Position) (int, int, bool) {
	inner := e.innerRectLocked(d.rect)
	slots := e.cfg.RowSlots(d.class)
	if slots <= 0 {
		return 0, 0, false
	}
	row, ok := e.rowForPosition(d, pos)
	if !ok {
		return 0, 0, false
	}
	slotStart := inner.X + e.cfg.RowHeaderTiles
	if pos.X < float64(slotStart) || pos.X >= float64(slotStart+slots*e.cfg.PodSlotTiles) {
		return 0, 0, false
	}
	column := int(math.Floor((pos.X - float64(slotStart)) / float64(e.cfg.PodSlotTiles)))
	if column < 0 || column >= slots {
		return 0, 0, false
	}
	return row, column, true
}

func (e *Engine) assignRebuiltFirstSeenLocked() {
	next := uint64(0)
	nextSeen := func() uint64 {
		next++
		return next
	}

	districts := make([]*districtState, 0, len(e.districts))
	for _, d := range e.districts {
		districts = append(districts, d)
	}
	sort.Slice(districts, func(i, j int) bool {
		if districts[i].rect.Y != districts[j].rect.Y {
			return districts[i].rect.Y < districts[j].rect.Y
		}
		if districts[i].rect.X != districts[j].rect.X {
			return districts[i].rect.X < districts[j].rect.X
		}
		return districts[i].name < districts[j].name
	})
	for _, d := range districts {
		d.firstSeen = nextSeen()
	}

	for _, d := range e.sortedDistrictsLocked() {
		workloads := e.sortedWorkloadsLocked(d)
		for _, workload := range workloads {
			workload.firstSeen = nextSeen()
			pods := sortedPods(workload)
			for _, pod := range pods {
				pod.firstSeen = nextSeen()
			}
		}
	}

	nodes := make([]*nodeState, 0, len(e.yard.nodes))
	for _, node := range e.yard.nodes {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].row != nodes[j].row {
			return nodes[i].row < nodes[j].row
		}
		if nodes[i].column != nodes[j].column {
			return nodes[i].column < nodes[j].column
		}
		return nodes[i].name < nodes[j].name
	})
	for _, node := range nodes {
		node.firstSeen = nextSeen()
	}
	for _, pool := range e.yard.pools {
		pool.firstSeen = 0
		for _, node := range nodes {
			if node.pool == pool.name {
				pool.firstSeen = node.firstSeen
				break
			}
		}
	}
	e.nextOrder = next
}
