package render

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ab2525/kubetorio/bridge/internal/layout"
	"github.com/ab2525/kubetorio/bridge/internal/model"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Prototypes used by the desired world. The mod owns the actual graphics;
// render only chooses between them.
const (
	ProtoNode           = "kt-node"
	ProtoWorkloadHeader = "kt-workload-header"
	ProtoJob            = "kt-job"
	ProtoCronJobHeader  = "kt-cronjob-header"
	ProtoPodTier1       = "kt-pod-1"
	ProtoPodTier2       = "kt-pod-2"
	ProtoPodTier3       = "kt-pod-3"
)

// LoosePodsKind is the synthetic layout workload used for bare pods. It has
// no header; only its pods are drawn.
const LoosePodsKind = "LoosePods"

// Input is one context's model snapshot and its layout at the same point in
// time. Model is the raw resource snapshot (model.NewGraph derives the owner
// chains); Layout is the deterministic geometry.
type Input struct {
	Ctx          string
	SurfaceLabel string
	Model        model.Input
	Layout       layout.Snapshot
}

// World is the desired state for one context. Zones and Entities are sorted
// and contain no duplicates, so a caller can diff them against an observed
// mirror. Ctx and Label describe the surface the world belongs to.
type World struct {
	Ctx      string                `json:"ctx"`
	Label    string                `json:"label"`
	Zones    []protocol.ZoneUpsert `json:"zones"`
	Entities []protocol.EntUpsert  `json:"entities"`
	// Loads is what rides on the kt-belt entities. A belt left out keeps
	// whatever it carries, so give an empty belt an empty load.
	Loads []protocol.BeltLoad `json:"loads,omitempty"`
}

// Build derives the desired world. It does not mutate the model objects or
// the layout snapshot.
func Build(in Input) (World, error) {
	ctx := strings.TrimSpace(in.Ctx)
	if ctx == "" {
		return World{}, fmt.Errorf("render: ctx is required")
	}
	label := in.SurfaceLabel
	if strings.TrimSpace(label) == "" {
		label = ctx
	}

	index := newModelIndex(in.Model)
	world := World{
		Ctx:      ctx,
		Label:    label,
		Zones:    make([]protocol.ZoneUpsert, 0, len(in.Layout.Districts)),
		Entities: make([]protocol.EntUpsert, 0),
	}

	zoneIDs := make(map[string]struct{}, len(in.Layout.Districts))
	for _, district := range in.Layout.Districts {
		zone, err := renderDistrict(ctx, district, index)
		if err != nil {
			return World{}, err
		}
		if _, exists := zoneIDs[zone.ID]; exists {
			return World{}, fmt.Errorf("render: duplicate zone id %q", zone.ID)
		}
		zoneIDs[zone.ID] = struct{}{}
		world.Zones = append(world.Zones, zone)
	}

	entityKeys := make(map[string]struct{})
	add := func(entity protocol.EntUpsert) error {
		if _, exists := entityKeys[entity.Key]; exists {
			return fmt.Errorf("render: duplicate entity key %q", entity.Key)
		}
		entityKeys[entity.Key] = struct{}{}
		world.Entities = append(world.Entities, entity)
		return nil
	}

	for _, district := range in.Layout.Districts {
		for _, workload := range district.Workloads {
			if workload.Ref.Kind == LoosePodsKind {
				continue
			}
			entity, ok, err := renderWorkload(ctx, district, workload, index)
			if err != nil {
				return World{}, err
			}
			if ok {
				if err := add(entity); err != nil {
					return World{}, err
				}
			}
		}
		for _, workload := range district.Workloads {
			for _, placement := range workload.Pods {
				entity, ok, err := renderPod(ctx, placement, index)
				if err != nil {
					return World{}, err
				}
				if ok {
					if err := add(entity); err != nil {
						return World{}, err
					}
				}
			}
		}
	}

	for _, node := range in.Layout.Nodes {
		entity := renderNode(ctx, node, index)
		if err := add(entity); err != nil {
			return World{}, err
		}
	}

	sort.Slice(world.Zones, func(i, j int) bool { return world.Zones[i].ID < world.Zones[j].ID })
	sort.Slice(world.Entities, func(i, j int) bool {
		a, b := world.Entities[i], world.Entities[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.Proto != b.Proto {
			return a.Proto < b.Proto
		}
		return a.Label < b.Label
	})
	return world, nil
}

// New is an alias for Build.
func New(in Input) (World, error) { return Build(in) }

// Ops returns the desired world as an ordered protocol op sequence. The
// surface comes first, then zones, entities and belt loads. Callers that need a full
// resync add resync.begin/end around this slice.
func (w World) Ops() []protocol.Op {
	ops := make([]protocol.Op, 0, 1+len(w.Zones)+len(w.Entities)+len(w.Loads))
	ops = append(ops, protocol.SurfaceEnsure{Ctx: w.Ctx, Label: w.Label})
	for _, zone := range w.Zones {
		ops = append(ops, zone)
	}
	for _, entity := range w.Entities {
		ops = append(ops, entity)
	}
	for _, load := range w.Loads {
		ops = append(ops, load)
	}
	return ops
}

func renderDistrict(ctx string, district layout.DistrictLayout, index *modelIndex) (protocol.ZoneUpsert, error) {
	name := strings.TrimSpace(district.Namespace)
	if name == "" {
		return protocol.ZoneUpsert{}, fmt.Errorf("render: district namespace is required")
	}
	uid := types.UID("")
	if namespace, ok := index.namespaces[name]; ok {
		uid = namespace.UID
	}
	flags := []string{layout.ZoneFlagNamespaceSeen}
	if !district.NamespaceSeen {
		flags[0] = layout.ZoneFlagNamespaceUnseen
	}
	return protocol.ZoneUpsert{
		Ctx:   ctx,
		ID:    keyFor(model.KindNamespace, uid, "", name),
		Kind:  "namespace",
		Rect:  protocol.Rect{X: float64(district.Rect.X), Y: float64(district.Rect.Y), W: float64(district.Rect.W), H: float64(district.Rect.H)},
		Label: name,
		Tint:  tintFor(name),
		Flags: flags,
	}, nil
}

func renderWorkload(ctx string, district layout.DistrictLayout, workload layout.WorkloadLayout, index *modelIndex) (protocol.EntUpsert, bool, error) {
	ref := workload.Ref
	if ref.Kind == LoosePodsKind {
		return protocol.EntUpsert{}, false, nil
	}
	if ref.Namespace == "" || ref.Name == "" || ref.Kind == "" {
		return protocol.EntUpsert{}, false, fmt.Errorf("render: incomplete workload ref %+v", ref)
	}

	position, ok := headerPosition(district, workload.Rows)
	if !ok {
		// A workload with no row has nowhere to put its header; its pods (if
		// any) are still rendered from their own placements.
		return protocol.EntUpsert{}, false, nil
	}

	data := index.workload(ref)
	if data == nil {
		// The layout may still hold a workload that has been deleted or
		// replaced in the cluster. The model is the source of truth, so do
		// not draw a stale header.
		return protocol.EntUpsert{}, false, nil
	}

	entity := protocol.EntUpsert{
		Ctx:    ctx,
		Key:    keyFor(data.kind, data.uid, ref.Namespace, ref.Name),
		Proto:  data.proto,
		Pos:    protocol.Position{X: position.X, Y: position.Y},
		Dir:    4,
		Label:  data.label,
		Status: data.status,
		Badges: append([]string(nil), data.badges...),
		Tags: map[string]string{
			"kind":          data.kind,
			"namespace":     ref.Namespace,
			"role":          "workload",
			"uid":           string(data.uid),
			"workload":      ref.Name,
			"workload_kind": data.kind,
		},
	}
	for key, value := range data.tags {
		entity.Tags[key] = value
	}
	return entity, true, nil
}

func headerPosition(district layout.DistrictLayout, rows []int) (layout.Position, bool) {
	if len(rows) == 0 {
		return layout.Position{}, false
	}
	first := rows[0]
	for _, row := range district.Rows {
		if row.Index == first {
			return row.Header.Center(), true
		}
	}
	return layout.Position{}, false
}

func renderPod(ctx string, placement layout.PodPlacement, index *modelIndex) (protocol.EntUpsert, bool, error) {
	if !placement.Placed {
		return protocol.EntUpsert{}, false, nil
	}
	pod := index.pod(placement)
	if pod == nil {
		// The layout is allowed to lag the model briefly. Never draw a pod
		// that the cluster no longer has.
		return protocol.EntUpsert{}, false, nil
	}

	name := pod.Name
	uid := pod.UID
	if uid == "" {
		uid = types.UID(placement.UID)
	}
	node := placement.Node
	if node == "" {
		node = pod.Spec.NodeName
	}

	label := "Pod/" + name
	if node != "" {
		label += " @ " + node
	}
	tier := podTier(pod)
	newRevision := index.isNewRevision(pod)
	status, stateBadges := podAppearance(pod, newRevision)
	badges := make([]string, 0, len(stateBadges)+1)
	badges = append(badges, stateBadges...)
	if count := len(pod.Spec.Containers); count > 1 {
		badges = append(badges, containerBadge(count))
	}
	tags := map[string]string{
		"namespace":         pod.Namespace,
		"pod":               name,
		"role":              "pod",
		"uid":               string(uid),
		"containers":        fmt.Sprintf("%d", len(pod.Spec.Containers)),
		"cpu_request_milli": fmt.Sprintf("%d", effectiveCPUMilli(pod)),
		"tier":              fmt.Sprintf("%d", tier),
	}
	if !placement.Workload.IsZero() && placement.Workload.Kind != LoosePodsKind {
		tags["workload"] = placement.Workload.Name
		tags["workload_kind"] = placement.Workload.Kind
	}
	if node != "" {
		tags["node"] = node
	}
	return protocol.EntUpsert{
		Ctx:    ctx,
		Key:    keyFor(model.KindPod, uid, pod.Namespace, name),
		Proto:  podProto(tier),
		Pos:    protocol.Position{X: placement.Pos.X, Y: placement.Pos.Y},
		Dir:    0,
		Label:  label,
		Status: status,
		Badges: badges,
		Tags:   tags,
	}, true, nil
}

func renderNode(ctx string, placement layout.NodePlacement, index *modelIndex) protocol.EntUpsert {
	uid := types.UID("")
	if node, ok := index.nodes[placement.Name]; ok {
		uid = node.UID
	}
	tags := map[string]string{"node": placement.Name, "role": "node"}
	if uid != "" {
		tags["uid"] = string(uid)
	}
	if placement.Pool != "" {
		tags["pool"] = placement.Pool
	}
	return protocol.EntUpsert{
		Ctx:    ctx,
		Key:    keyFor(model.KindNode, uid, "", placement.Name),
		Proto:  ProtoNode,
		Pos:    protocol.Position{X: placement.Pos.X, Y: placement.Pos.Y},
		Dir:    0,
		Label:  "Node/" + placement.Name,
		Status: "running",
		Badges: []string{},
		Tags:   tags,
	}
}

func keyFor(kind string, uid types.UID, namespace, name string) string {
	kind = strings.ToLower(kind)
	if uid != "" {
		return kind + "/" + string(uid)
	}
	identity := name
	if namespace != "" {
		identity = namespace + "." + name
	}
	return kind + "/" + identity
}

func containerBadge(count int) string {
	return fmt.Sprintf("containers-%d", count)
}

func podProto(tier int) string {
	switch tier {
	case 1:
		return ProtoPodTier1
	case 2:
		return ProtoPodTier2
	default:
		return ProtoPodTier3
	}
}

// podTier maps the pod's effective CPU request to the assembler graphic tier.
// Up to one core is tier 1, up to two cores tier 2, and anything larger tier
// 3. Requests are not limits: the tier describes the machine's requested
// size, not a cap on its use.
func podTier(pod *corev1.Pod) int {
	milli := effectiveCPUMilli(pod)
	switch {
	case milli <= 1000:
		return 1
	case milli <= 2000:
		return 2
	default:
		return 3
	}
}

// effectiveCPUMilli follows the scheduler's pod-level request rule: the
// larger of the sum of regular containers and any single init container,
// plus pod overhead.
func effectiveCPUMilli(pod *corev1.Pod) int64 {
	if pod == nil {
		return 0
	}
	overhead := cpuMilli(pod.Spec.Overhead)
	var containers int64
	for _, container := range pod.Spec.Containers {
		containers += cpuMilli(container.Resources.Requests)
	}
	var maxInit int64
	for _, container := range pod.Spec.InitContainers {
		if request := cpuMilli(container.Resources.Requests); request > maxInit {
			maxInit = request
		}
	}
	if maxInit > containers {
		containers = maxInit
	}
	if containers < 0 {
		containers = 0
	}
	return overhead + containers
}

func cpuMilli(resources corev1.ResourceList) int64 {
	quantity, ok := resources[corev1.ResourceCPU]
	if !ok {
		return 0
	}
	milli := quantity.MilliValue()
	if milli < 0 {
		return 0
	}
	return milli
}
