package world

import (
	"fmt"
	"sort"

	"github.com/ab2525/kubetorio/bridge/internal/layout"
	"github.com/ab2525/kubetorio/bridge/internal/model"
	"github.com/ab2525/kubetorio/bridge/internal/render"
	corev1 "k8s.io/api/core/v1"
)

// FirstSeenObject is the part of an informer first-seen record that the
// model-to-layout projection needs. Kind uses model.Kind* values.
type FirstSeenObject struct {
	Kind      string
	Namespace string
	Name      string
	UID       string
}

// Projector wires the model snapshot through layout into the desired world.
type Projector struct {
	Ctx          string
	SurfaceLabel string
	Layout       *layout.Engine
}

// NewProjector builds a projector for one context.
func NewProjector(ctx, surfaceLabel string, engine *layout.Engine) *Projector {
	return &Projector{Ctx: ctx, SurfaceLabel: surfaceLabel, Layout: engine}
}

// Project synchronises the layout with the model and renders the desired
// world. firstSeen supplies the informer first-seen order; objects missing
// from it are appended deterministically by kind and name.
func (p *Projector) Project(input model.Input, firstSeen []FirstSeenObject) (render.World, error) {
	if p == nil || p.Layout == nil {
		return render.World{}, fmt.Errorf("world: layout engine is required")
	}
	if err := SyncLayout(input, firstSeen, p.Layout); err != nil {
		return render.World{}, err
	}
	return render.Build(render.Input{
		Ctx:          p.Ctx,
		SurfaceLabel: p.SurfaceLabel,
		Model:        input,
		Layout:       p.Layout.Snapshot(),
	})
}

type layoutPlan struct {
	namespaces map[string]*corev1.Namespace
	nodes      map[string]*corev1.Node
	workloads  map[string]layout.WorkloadRef
	pods       map[string]*model.Pod

	podWorkloads   map[string]layout.WorkloadRef
	nodeNames      map[string]bool
	namespaceInUse map[string]bool
	namespaceCount map[string]int
	looseInUse     map[string]bool
}

func newLayoutPlan(input model.Input) *layoutPlan {
	plan := &layoutPlan{
		namespaces:     make(map[string]*corev1.Namespace, len(input.Namespaces)),
		nodes:          make(map[string]*corev1.Node, len(input.Nodes)),
		workloads:      make(map[string]layout.WorkloadRef),
		pods:           make(map[string]*model.Pod),
		podWorkloads:   make(map[string]layout.WorkloadRef),
		nodeNames:      make(map[string]bool),
		namespaceInUse: make(map[string]bool),
		namespaceCount: make(map[string]int),
		looseInUse:     make(map[string]bool),
	}

	for _, namespace := range input.Namespaces {
		if namespace == nil {
			continue
		}
		plan.namespaces[namespace.Name] = namespace
		plan.namespaceInUse[namespace.Name] = true
	}
	for _, node := range input.Nodes {
		if node == nil {
			continue
		}
		plan.nodes[node.Name] = node
		plan.nodeNames[node.Name] = true
	}

	addWorkload := func(namespace, kind, name, uid string) {
		if namespace == "" || kind == "" || name == "" {
			return
		}
		ref := layout.WorkloadRef{Namespace: namespace, Kind: kind, Name: name, UID: uid}
		plan.workloads[ref.Key()] = ref
		plan.namespaceInUse[namespace] = true
		plan.namespaceCount[namespace]++
	}
	for _, workload := range input.Deployments {
		if workload != nil {
			addWorkload(workload.Namespace, model.KindDeployment, workload.Name, string(workload.UID))
		}
	}
	for _, workload := range input.StatefulSets {
		if workload != nil {
			addWorkload(workload.Namespace, model.KindStatefulSet, workload.Name, string(workload.UID))
		}
	}
	for _, workload := range input.DaemonSets {
		if workload != nil {
			addWorkload(workload.Namespace, model.KindDaemonSet, workload.Name, string(workload.UID))
		}
	}
	for _, workload := range input.Jobs {
		if workload != nil {
			addWorkload(workload.Namespace, model.KindJob, workload.Name, string(workload.UID))
		}
	}
	for _, workload := range input.CronJobs {
		if workload != nil {
			addWorkload(workload.Namespace, model.KindCronJob, workload.Name, string(workload.UID))
		}
	}

	graph := model.NewGraph(input)
	for _, pod := range graph.Pods {
		key := namespacedName(pod.Namespace, pod.Name)
		plan.pods[key] = pod
		plan.namespaceInUse[pod.Namespace] = true
		plan.namespaceCount[pod.Namespace]++

		nodeName := pod.Object.Spec.NodeName
		if pod.Node != nil && pod.Node.Name != "" {
			nodeName = pod.Node.Name
		}
		if nodeName != "" {
			plan.nodeNames[nodeName] = true
		}

		ref := layoutWorkloadForPod(pod)
		if ref.IsZero() {
			plan.looseInUse[pod.Namespace] = true
			continue
		}
		plan.podWorkloads[key] = ref
		// A pod's controller may not be in the informer snapshot (for
		// example a Deployment observed through its ReplicaSet). Its row
		// still has to exist for the pod to be placed. If the informer did
		// provide the controller, its canonical ref wins over a stale UID
		// in an old pod's owner chain.
		if _, exists := plan.workloads[ref.Key()]; !exists {
			plan.workloads[ref.Key()] = ref
		}
		plan.podWorkloads[key] = plan.workloads[ref.Key()]
	}
	return plan
}

func layoutWorkloadForPod(pod *model.Pod) layout.WorkloadRef {
	if pod == nil || len(pod.OwnerChain) <= 1 {
		return layout.WorkloadRef{}
	}
	ref := pod.OwnerChain[1]
	if ref.Kind == model.KindReplicaSet {
		if len(pod.OwnerChain) < 3 {
			return layout.WorkloadRef{}
		}
		ref = pod.OwnerChain[2]
	}
	if ref.Namespace == "" {
		ref.Namespace = pod.Namespace
	}
	switch ref.Kind {
	case model.KindDeployment, model.KindStatefulSet, model.KindDaemonSet, model.KindJob, model.KindCronJob:
		return layout.WorkloadRef{
			Namespace: ref.Namespace,
			Kind:      ref.Kind,
			Name:      ref.Name,
			UID:       string(ref.UID),
		}
	default:
		// ReplicaSets and unknown controllers are not drawn as rows.
		return layout.WorkloadRef{}
	}
}

func namespacedName(namespace, name string) string {
	return namespace + "\x00" + name
}

func objectKey(kind, namespace, name string) string {
	return kind + "\x00" + namespace + "\x00" + name
}

// SyncLayout brings a layout engine to the model's current object set. It
// preserves existing assignments and uses firstSeen order for new ones.
func SyncLayout(input model.Input, firstSeen []FirstSeenObject, engine *layout.Engine) error {
	if engine == nil {
		return fmt.Errorf("world: layout engine is required")
	}
	plan := newLayoutPlan(input)
	snapshot := engine.Snapshot()

	// Remove pods first, then workloads, nodes and districts. This order
	// avoids fighting the layout engine's cascading removals.
	removedPods := make(map[string]bool)
	for _, district := range snapshot.Districts {
		for _, workload := range district.Workloads {
			for _, pod := range workload.Pods {
				key := namespacedName(pod.Namespace, pod.Name)
				if _, exists := plan.pods[key]; exists || removedPods[key] {
					continue
				}
				engine.RemovePod(pod.Namespace, pod.Name)
				removedPods[key] = true
			}
		}
	}
	for _, district := range snapshot.Districts {
		for _, workload := range district.Workloads {
			ref := workload.Ref
			if ref.Kind == render.LoosePodsKind {
				if !plan.looseInUse[district.Namespace] {
					engine.RemoveWorkload(ref)
				}
				continue
			}
			if _, exists := plan.workloads[ref.Key()]; !exists {
				engine.RemoveWorkload(ref)
			}
		}
	}
	for _, node := range snapshot.Nodes {
		if !plan.nodeNames[node.Name] {
			engine.RemoveNode(node.Name)
		}
	}
	for _, district := range snapshot.Districts {
		if !plan.namespaceInUse[district.Namespace] {
			engine.RemoveNamespace(district.Namespace)
		}
	}

	processed := make(map[string]bool)
	ensureNamespace := func(name string) error {
		if _, exists := plan.namespaces[name]; !exists {
			return nil
		}
		key := objectKey(model.KindNamespace, "", name)
		if processed[key] {
			return nil
		}
		processed[key] = true
		return engine.EnsureNamespace(layout.NamespaceSpec{
			Name:        name,
			ObjectCount: plan.namespaceCount[name],
		})
	}
	ensureNode := func(name string) error {
		if !plan.nodeNames[name] {
			return nil
		}
		key := objectKey(model.KindNode, "", name)
		if processed[key] {
			return nil
		}
		processed[key] = true
		spec := layout.NodeSpec{Name: name}
		if node := plan.nodes[name]; node != nil {
			spec.Labels = node.Labels
		}
		_, err := engine.EnsureNode(spec)
		return err
	}
	ensureWorkload := func(ref layout.WorkloadRef) error {
		if ref.IsZero() {
			return nil
		}
		if _, exists := plan.workloads[ref.Key()]; !exists {
			return nil
		}
		key := objectKey(ref.Kind, ref.Namespace, ref.Name)
		if processed[key] {
			return nil
		}
		processed[key] = true
		return engine.EnsureWorkload(layout.WorkloadSpec{
			Namespace: ref.Namespace,
			Kind:      ref.Kind,
			Name:      ref.Name,
			UID:       ref.UID,
		})
	}
	placePod := func(pod *model.Pod) error {
		key := objectKey(model.KindPod, pod.Namespace, pod.Name)
		if processed[key] {
			return nil
		}
		processed[key] = true
		nodeName := pod.Object.Spec.NodeName
		if pod.Node != nil && pod.Node.Name != "" {
			nodeName = pod.Node.Name
		}
		workload := plan.podWorkloads[namespacedName(pod.Namespace, pod.Name)]
		if canonical, exists := plan.workloads[workload.Key()]; exists {
			workload = canonical
		}
		spec := layout.PodSpec{
			Namespace: pod.Namespace,
			Name:      pod.Name,
			UID:       string(pod.UID),
			Workload:  workload,
			Node:      nodeName,
		}
		if current, ok := engine.Pod(pod.Namespace, pod.Name); ok && podPlacementMatches(current, spec) {
			return nil
		}
		_, err := engine.PlacePod(spec)
		return err
	}

	for _, seen := range firstSeen {
		switch seen.Kind {
		case model.KindNamespace:
			if err := ensureNamespace(seen.Name); err != nil {
				return fmt.Errorf("world: ensure namespace %s: %w", seen.Name, err)
			}
		case model.KindNode:
			if err := ensureNode(seen.Name); err != nil {
				return fmt.Errorf("world: ensure node %s: %w", seen.Name, err)
			}
		case model.KindDeployment, model.KindStatefulSet, model.KindDaemonSet, model.KindJob, model.KindCronJob:
			ref := layout.WorkloadRef{
				Namespace: seen.Namespace,
				Kind:      seen.Kind,
				Name:      seen.Name,
				UID:       seen.UID,
			}
			if err := ensureWorkload(ref); err != nil {
				return fmt.Errorf("world: ensure workload %s/%s: %w", seen.Namespace, seen.Name, err)
			}
		case model.KindPod:
			if pod := plan.pods[namespacedName(seen.Namespace, seen.Name)]; pod != nil {
				if err := placePod(pod); err != nil {
					return fmt.Errorf("world: place pod %s/%s: %w", seen.Namespace, seen.Name, err)
				}
			}
		}
	}

	// Fake clients and hand-built snapshots may not have informer first-seen
	// records. Deterministic fallback order keeps their layout reproducible.
	for _, name := range sortedKeys(plan.namespaces) {
		if err := ensureNamespace(name); err != nil {
			return fmt.Errorf("world: ensure namespace %s: %w", name, err)
		}
	}
	for _, name := range sortedBoolKeys(plan.nodeNames) {
		if err := ensureNode(name); err != nil {
			return fmt.Errorf("world: ensure node %s: %w", name, err)
		}
	}
	workloadKeys := sortedKeys(plan.workloads)
	for _, key := range workloadKeys {
		if err := ensureWorkload(plan.workloads[key]); err != nil {
			ref := plan.workloads[key]
			return fmt.Errorf("world: ensure workload %s/%s: %w", ref.Namespace, ref.Name, err)
		}
	}
	for _, key := range sortedKeys(plan.pods) {
		if err := placePod(plan.pods[key]); err != nil {
			pod := plan.pods[key]
			return fmt.Errorf("world: place pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}
	}
	return nil
}

func podPlacementMatches(current layout.PodPlacement, desired layout.PodSpec) bool {
	if !current.Placed {
		return false
	}
	if current.UID != desired.UID || current.Node != desired.Node {
		return false
	}
	expected := desired.Workload
	if expected.IsZero() {
		expected = layout.WorkloadRef{
			Namespace: desired.Namespace,
			Kind:      render.LoosePodsKind,
			Name:      "loose-pods",
		}
	}
	actual := current.Workload
	return actual.Namespace == expected.Namespace &&
		actual.Kind == expected.Kind && actual.Name == expected.Name
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedBoolKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
