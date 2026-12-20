// Package model derives the bridge's in-memory resource graph from a
// snapshot of the informer cache. It owns Kubernetes relationships only;
// layout and rendering live in their own packages.
package model

import (
	"sort"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Resource kinds used by the M2 graph.
const (
	KindNamespace   = "Namespace"
	KindNode        = "Node"
	KindPod         = "Pod"
	KindDeployment  = "Deployment"
	KindReplicaSet  = "ReplicaSet"
	KindStatefulSet = "StatefulSet"
	KindDaemonSet   = "DaemonSet"
	KindJob         = "Job"
	KindCronJob     = "CronJob"
)

const (
	deploymentRevisionAnnotation = "deployment.kubernetes.io/revision"
	maxOwnerChainDepth           = 16
)

// ResourceRef identifies one object in the graph. Namespace is empty for
// cluster-scoped resources such as Nodes.
type ResourceRef struct {
	Kind      string
	Namespace string
	Name      string
	UID       types.UID
}

// NamespacedName returns namespace/name, or name for a cluster-scoped object.
func (r ResourceRef) NamespacedName() string {
	if r.Namespace == "" {
		return r.Name
	}
	return r.Namespace + "/" + r.Name
}

// String returns a compact, human-readable identity.
func (r ResourceRef) String() string {
	if r.Kind == "" {
		return r.NamespacedName()
	}
	return r.Kind + "/" + r.NamespacedName()
}

// Input is one context's resource snapshot. The slices may come from the
// informer listers; NewGraph does not mutate them.
type Input struct {
	Namespaces   []*corev1.Namespace
	Nodes        []*corev1.Node
	Pods         []*corev1.Pod
	Deployments  []*appsv1.Deployment
	ReplicaSets  []*appsv1.ReplicaSet
	StatefulSets []*appsv1.StatefulSet
	DaemonSets   []*appsv1.DaemonSet
	Jobs         []*batchv1.Job
	CronJobs     []*batchv1.CronJob
}

// Pod is the graph's derived view of a pod. ResourceRef is the pod's own
// identity, also present as OwnerChain[0].
type Pod struct {
	ResourceRef
	Object *corev1.Pod

	// OwnerChain is Pod -> controller -> ... -> top-level workload. It always
	// starts with the pod itself. An owner reference whose target is absent
	// from Input still appears, so a missing informer object does not make a
	// managed pod look bare.
	OwnerChain []ResourceRef

	// Node is nil while the pod is unscheduled. When the node object is not in
	// Input, the ref still carries the name from pod.Spec.NodeName.
	Node *ResourceRef

	// Bare is true when the pod has no controlling owner.
	Bare bool

	// RolloutRevision is the pod's template revision. CurrentRevision is the
	// owner's current (new) revision when the API exposes it. IsNewRevision is
	// true when both are known and equal; it is false for bare pods and Jobs.
	RolloutRevision string
	CurrentRevision string
	IsNewRevision   bool
}

// Owners returns the owner portion of OwnerChain, excluding the pod itself.
func (p *Pod) Owners() []ResourceRef {
	if p == nil || len(p.OwnerChain) <= 1 {
		return nil
	}
	return append([]ResourceRef(nil), p.OwnerChain[1:]...)
}

// Graph is a derived, read-only view of one Input. Pods and BarePods are
// sorted by namespace then name so rendering and tests are deterministic.
type Graph struct {
	// Pods contains every non-nil input pod.
	Pods []*Pod
	// BarePods is the subset of Pods with no controlling owner.
	BarePods []*Pod

	byPod map[string]*Pod
	byUID map[types.UID]*Pod
}

// NewGraph builds the resource graph for one context. It does not mutate the
// input objects or slices.
func NewGraph(input Input) *Graph {
	index := newResourceIndex()
	for _, obj := range input.Namespaces {
		if obj != nil {
			index.add(KindNamespace, obj)
		}
	}
	for _, obj := range input.Nodes {
		if obj != nil {
			index.add(KindNode, obj)
		}
	}
	for _, obj := range input.Pods {
		if obj != nil {
			index.add(KindPod, obj)
		}
	}
	for _, obj := range input.Deployments {
		if obj != nil {
			index.add(KindDeployment, obj)
		}
	}
	for _, obj := range input.ReplicaSets {
		if obj != nil {
			index.add(KindReplicaSet, obj)
		}
	}
	for _, obj := range input.StatefulSets {
		if obj != nil {
			index.add(KindStatefulSet, obj)
		}
	}
	for _, obj := range input.DaemonSets {
		if obj != nil {
			index.add(KindDaemonSet, obj)
		}
	}
	for _, obj := range input.Jobs {
		if obj != nil {
			index.add(KindJob, obj)
		}
	}
	for _, obj := range input.CronJobs {
		if obj != nil {
			index.add(KindCronJob, obj)
		}
	}
	index.indexLatestPodRevisions()

	graph := &Graph{
		byPod: make(map[string]*Pod, len(input.Pods)),
		byUID: make(map[types.UID]*Pod, len(input.Pods)),
	}
	for _, pod := range input.Pods {
		if pod == nil {
			continue
		}
		chain := index.ownerChain(pod)
		revision, current, isNew := index.rolloutFor(pod, chain)
		derived := &Pod{
			ResourceRef:     resourceRef(KindPod, pod),
			Object:          pod,
			OwnerChain:      chain,
			Node:            index.nodeFor(pod),
			Bare:            len(chain) == 1,
			RolloutRevision: revision,
			CurrentRevision: current,
			IsNewRevision:   isNew,
		}
		graph.Pods = append(graph.Pods, derived)
	}

	sort.Slice(graph.Pods, func(i, j int) bool {
		a, b := graph.Pods[i], graph.Pods[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.UID < b.UID
	})
	for _, pod := range graph.Pods {
		key := namespacedKey(pod.Namespace, pod.Name)
		if _, exists := graph.byPod[key]; !exists {
			graph.byPod[key] = pod
		}
		if pod.UID != "" {
			if _, exists := graph.byUID[pod.UID]; !exists {
				graph.byUID[pod.UID] = pod
			}
		}
		if pod.Bare {
			graph.BarePods = append(graph.BarePods, pod)
		}
	}
	return graph
}

// Pod returns the derived pod with the given namespace and name.
func (g *Graph) Pod(namespace, name string) (*Pod, bool) {
	if g == nil {
		return nil, false
	}
	pod, ok := g.byPod[namespacedKey(namespace, name)]
	return pod, ok
}

// PodByUID returns the derived pod with the given UID. It returns false for
// an empty UID.
func (g *Graph) PodByUID(uid types.UID) (*Pod, bool) {
	if g == nil || uid == "" {
		return nil, false
	}
	pod, ok := g.byUID[uid]
	return pod, ok
}

// OwnerChain returns a copy of the pod's chain, including the pod at index 0.
func (g *Graph) OwnerChain(namespace, name string) ([]ResourceRef, bool) {
	pod, ok := g.Pod(namespace, name)
	if !ok {
		return nil, false
	}
	return append([]ResourceRef(nil), pod.OwnerChain...), true
}

// NodeForPod returns the pod's scheduled node. The boolean is false for an
// unknown pod or an unscheduled pod.
func (g *Graph) NodeForPod(namespace, name string) (*ResourceRef, bool) {
	pod, ok := g.Pod(namespace, name)
	if !ok || pod.Node == nil {
		return nil, false
	}
	node := *pod.Node
	return &node, true
}

type indexEntry struct {
	ref    ResourceRef
	object metav1.Object
}

type resourceIndex struct {
	byUID           map[types.UID]indexEntry
	byName          map[string]indexEntry
	byKind          map[string][]indexEntry
	latestRevisions map[string]string
}

func newResourceIndex() *resourceIndex {
	return &resourceIndex{
		byUID:           make(map[types.UID]indexEntry),
		byName:          make(map[string]indexEntry),
		byKind:          make(map[string][]indexEntry),
		latestRevisions: make(map[string]string),
	}
}

func (ix *resourceIndex) add(kind string, object metav1.Object) {
	ref := resourceRef(kind, object)
	entry := indexEntry{ref: ref, object: object}
	ix.byName[resourceKey(ref.Kind, ref.Namespace, ref.Name)] = entry
	if ref.UID != "" {
		if _, exists := ix.byUID[ref.UID]; !exists {
			ix.byUID[ref.UID] = entry
		}
	}
	ix.byKind[kind] = append(ix.byKind[kind], entry)
}

func (ix *resourceIndex) resolve(owner *metav1.OwnerReference, ownerNamespace string) (ResourceRef, indexEntry, bool) {
	namespace := ownerNamespace
	if owner.Kind == KindNode || owner.Kind == KindNamespace {
		namespace = ""
	}
	fallback := ResourceRef{
		Kind:      owner.Kind,
		Namespace: namespace,
		Name:      owner.Name,
		UID:       owner.UID,
	}

	if owner.UID != "" {
		if entry, ok := ix.byUID[owner.UID]; ok && entry.ref.Kind == owner.Kind {
			return entry.ref, entry, true
		}
	}
	if entry, ok := ix.byName[resourceKey(owner.Kind, namespace, owner.Name)]; ok {
		// A UID mismatch means the reference points at a previous incarnation
		// of the same name. Do not attach the new object to the old chain.
		if owner.UID == "" || entry.ref.UID == "" || entry.ref.UID == owner.UID {
			return entry.ref, entry, true
		}
		return fallback, indexEntry{}, false
	}
	return fallback, indexEntry{}, false
}

func (ix *resourceIndex) lookup(ref ResourceRef) (indexEntry, bool) {
	if ref.UID != "" {
		if entry, ok := ix.byUID[ref.UID]; ok && entry.ref.Kind == ref.Kind {
			return entry, true
		}
	}
	if entry, ok := ix.byName[resourceKey(ref.Kind, ref.Namespace, ref.Name)]; ok {
		if ref.UID == "" || entry.ref.UID == "" || entry.ref.UID == ref.UID {
			return entry, true
		}
	}
	return indexEntry{}, false
}

func (ix *resourceIndex) ownerChain(pod *corev1.Pod) []ResourceRef {
	chain := []ResourceRef{resourceRef(KindPod, pod)}
	seen := map[string]struct{}{refIdentity(chain[0]): {}}

	current := metav1.Object(pod)
	parentKind := KindPod
	for depth := 0; depth < maxOwnerChainDepth; depth++ {
		owner := controllingOwner(current)
		if owner == nil {
			break
		}
		ref, entry, found := ix.resolve(owner, current.GetNamespace())
		identity := refIdentity(ref)
		if _, exists := seen[identity]; exists {
			break
		}
		seen[identity] = struct{}{}
		chain = append(chain, ref)

		if !found || !followOwner(parentKind, ref.Kind) {
			break
		}
		current = entry.object
		parentKind = ref.Kind
	}
	return chain
}

func (ix *resourceIndex) nodeFor(pod *corev1.Pod) *ResourceRef {
	name := pod.Spec.NodeName
	if name == "" {
		return nil
	}
	if entry, ok := ix.byName[resourceKey(KindNode, "", name)]; ok {
		ref := entry.ref
		return &ref
	}
	return &ResourceRef{Kind: KindNode, Name: name}
}

func (ix *resourceIndex) rolloutFor(pod *corev1.Pod, chain []ResourceRef) (revision, current string, isNew bool) {
	if len(chain) < 2 {
		return "", "", false
	}

	switch chain[1].Kind {
	case KindReplicaSet:
		if entry, ok := ix.lookup(chain[1]); ok {
			if rs, ok := entry.object.(*appsv1.ReplicaSet); ok {
				revision = rs.Annotations[deploymentRevisionAnnotation]
			}
		}
		if len(chain) >= 3 && chain[2].Kind == KindDeployment {
			current = ix.deploymentRevision(chain[2])
		}
	case KindStatefulSet:
		revision = pod.Labels[appsv1.StatefulSetRevisionLabel]
		current = ix.statefulSetRevision(chain[1])
	case KindDaemonSet:
		revision = pod.Labels[appsv1.ControllerRevisionHashLabelKey]
		current = ix.daemonSetRevision(chain[1])
	}

	return revision, current, revision != "" && current != "" && revision == current
}

func (ix *resourceIndex) deploymentRevision(ref ResourceRef) string {
	entry, ok := ix.lookup(ref)
	if !ok {
		return ""
	}
	deployment, ok := entry.object.(*appsv1.Deployment)
	if !ok {
		return ""
	}
	if revision := deployment.Annotations[deploymentRevisionAnnotation]; revision != "" {
		return revision
	}

	// The annotation is normally always present. If it is missing, the
	// highest revision among the Deployment's ReplicaSets is the best
	// available indication of the current revision.
	best := ""
	for _, rsEntry := range ix.byKind[KindReplicaSet] {
		rs, ok := rsEntry.object.(*appsv1.ReplicaSet)
		if !ok || rs.Namespace != deployment.Namespace {
			continue
		}
		owner := controllingOwner(rs)
		if owner == nil || owner.Kind != KindDeployment {
			continue
		}
		ownerRef, _, found := ix.resolve(owner, rs.Namespace)
		if !found || !sameResource(ownerRef, entry.ref) {
			continue
		}
		revision := rs.Annotations[deploymentRevisionAnnotation]
		if revision != "" && (best == "" || revisionGreater(revision, best)) {
			best = revision
		}
	}
	return best
}

func (ix *resourceIndex) statefulSetRevision(ref ResourceRef) string {
	entry, ok := ix.lookup(ref)
	if ok {
		if statefulSet, ok := entry.object.(*appsv1.StatefulSet); ok {
			if revision := statefulSet.Status.UpdateRevision; revision != "" {
				return revision
			}
			if revision := statefulSet.Status.CurrentRevision; revision != "" {
				return revision
			}
		}
	}
	return ix.latestPodRevision(ref)
}

func (ix *resourceIndex) daemonSetRevision(ref ResourceRef) string {
	// DaemonSet status does not expose the current ControllerRevision name,
	// so use the revision on the newest pod as a best effort.
	return ix.latestPodRevision(ref)
}

func (ix *resourceIndex) latestPodRevision(ownerRef ResourceRef) string {
	return ix.latestRevisions[refIdentity(ownerRef)]
}

// indexLatestPodRevisions computes the newest pod revision per direct owner
// in one pass. DaemonSets do not expose a current revision in status, so this
// avoids scanning all pods once per pod when a large DaemonSet is built.
func (ix *resourceIndex) indexLatestPodRevisions() {
	type latest struct {
		pod      *corev1.Pod
		revision string
	}
	latestByOwner := make(map[string]latest)
	for _, entry := range ix.byKind[KindPod] {
		pod, ok := entry.object.(*corev1.Pod)
		if !ok {
			continue
		}
		owner := controllingOwner(pod)
		if owner == nil {
			continue
		}
		revision := pod.Labels[appsv1.ControllerRevisionHashLabelKey]
		if revision == "" {
			continue
		}
		ownerRef, _, _ := ix.resolve(owner, pod.Namespace)
		key := refIdentity(ownerRef)
		current := latestByOwner[key]
		if current.pod == nil || podNewerThan(pod, revision, current.pod, current.revision) {
			latestByOwner[key] = latest{pod: pod, revision: revision}
		}
	}
	for key, current := range latestByOwner {
		ix.latestRevisions[key] = current.revision
	}
}

func podNewerThan(pod *corev1.Pod, revision string, other *corev1.Pod, otherRevision string) bool {
	if !pod.CreationTimestamp.Equal(&other.CreationTimestamp) {
		return pod.CreationTimestamp.After(other.CreationTimestamp.Time)
	}
	if revision != otherRevision {
		return revisionGreater(revision, otherRevision)
	}
	if pod.Namespace != other.Namespace {
		return pod.Namespace > other.Namespace
	}
	return pod.Name > other.Name
}

func revisionGreater(a, b string) bool {
	aNumber, aErr := strconv.ParseInt(a, 10, 64)
	bNumber, bErr := strconv.ParseInt(b, 10, 64)
	switch {
	case aErr == nil && bErr == nil:
		return aNumber > bNumber
	case aErr == nil:
		return true
	case bErr == nil:
		return false
	default:
		return a > b
	}
}

func controllingOwner(object metav1.Object) *metav1.OwnerReference {
	if object == nil {
		return nil
	}
	if owner := metav1.GetControllerOf(object); owner != nil {
		return owner
	}
	// API-created controller references set Controller explicitly. Accept a
	// single owner with an unspecified controller bit as well, which keeps
	// hand-built and imported object snapshots useful.
	owners := object.GetOwnerReferences()
	if len(owners) == 1 && owners[0].Controller == nil {
		owner := owners[0]
		return &owner
	}
	return nil
}

// followOwner limits the walk to the relationships that have meaning in the
// world model. Pod -> ReplicaSet -> Deployment and Pod -> Job -> CronJob
// need one intermediate hop; StatefulSet and DaemonSet are direct pod owners.
func followOwner(parentKind, childKind string) bool {
	if parentKind != KindPod {
		return false
	}
	return childKind == KindReplicaSet || childKind == KindJob
}

func resourceRef(kind string, object metav1.Object) ResourceRef {
	return ResourceRef{
		Kind:      kind,
		Namespace: object.GetNamespace(),
		Name:      object.GetName(),
		UID:       object.GetUID(),
	}
}

func resourceKey(kind, namespace, name string) string {
	return kind + "\x00" + namespace + "\x00" + name
}

func namespacedKey(namespace, name string) string {
	return namespace + "\x00" + name
}

func refIdentity(ref ResourceRef) string {
	return resourceKey(ref.Kind, ref.Namespace, ref.Name) + "\x00" + string(ref.UID)
}

func sameResource(a, b ResourceRef) bool {
	if a.Kind != b.Kind || a.Namespace != b.Namespace || a.Name != b.Name {
		return false
	}
	if a.UID != "" && b.UID != "" {
		return a.UID == b.UID
	}
	return true
}
