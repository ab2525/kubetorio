package kube

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	appsinformers "k8s.io/client-go/informers/apps/v1"
	batchinformers "k8s.io/client-go/informers/batch/v1"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// Informer kinds recorded in first-seen order.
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

// Set is one context's shared informer set. It owns exactly one
// SharedInformerFactory for the M2 core workload kinds (spec 8.2).
type Set struct {
	factory informers.SharedInformerFactory

	Namespaces   coreinformers.NamespaceInformer
	Nodes        coreinformers.NodeInformer
	Pods         coreinformers.PodInformer
	Deployments  appsinformers.DeploymentInformer
	ReplicaSets  appsinformers.ReplicaSetInformer
	StatefulSets appsinformers.StatefulSetInformer
	DaemonSets   appsinformers.DaemonSetInformer
	Jobs         batchinformers.JobInformer
	CronJobs     batchinformers.CronJobInformer

	// FirstSeen records initial-list and later arrivals for spec 5.3.
	FirstSeen *FirstSeen
}

// NewSet builds the shared informer factory and all nine M2 informers.
// No periodic resync is requested: layout order comes from add events, and
// an informer resync would only re-deliver updates, not new first sightings.
func NewSet(client kubernetes.Interface) *Set {
	factory := informers.NewSharedInformerFactory(client, 0)
	set := &Set{
		factory:      factory,
		Namespaces:   factory.Core().V1().Namespaces(),
		Nodes:        factory.Core().V1().Nodes(),
		Pods:         factory.Core().V1().Pods(),
		Deployments:  factory.Apps().V1().Deployments(),
		ReplicaSets:  factory.Apps().V1().ReplicaSets(),
		StatefulSets: factory.Apps().V1().StatefulSets(),
		DaemonSets:   factory.Apps().V1().DaemonSets(),
		Jobs:         factory.Batch().V1().Jobs(),
		CronJobs:     factory.Batch().V1().CronJobs(),
		FirstSeen:    NewFirstSeen(),
	}
	set.recordFirstSeen(KindNamespace, set.Namespaces.Informer())
	set.recordFirstSeen(KindNode, set.Nodes.Informer())
	set.recordFirstSeen(KindPod, set.Pods.Informer())
	set.recordFirstSeen(KindDeployment, set.Deployments.Informer())
	set.recordFirstSeen(KindReplicaSet, set.ReplicaSets.Informer())
	set.recordFirstSeen(KindStatefulSet, set.StatefulSets.Informer())
	set.recordFirstSeen(KindDaemonSet, set.DaemonSets.Informer())
	set.recordFirstSeen(KindJob, set.Jobs.Informer())
	set.recordFirstSeen(KindCronJob, set.CronJobs.Informer())
	return set
}

// Factory exposes the one shared informer factory.
func (s *Set) Factory() informers.SharedInformerFactory {
	if s == nil {
		return nil
	}
	return s.factory
}

// Start launches all informers. It returns immediately; call
// WaitForCacheSync before reading listers.
func (s *Set) Start(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.factory.Start(ctx.Done())
}

// WaitForCacheSync waits for every informer's initial list. It returns an
// error if ctx ends before all caches are synced.
func (s *Set) WaitForCacheSync(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	synced := s.factory.WaitForCacheSync(ctx.Done())
	var unsynced []string
	for informerType, ok := range synced {
		if !ok {
			unsynced = append(unsynced, fmt.Sprintf("%v", informerType))
		}
	}
	if len(unsynced) > 0 {
		sort.Strings(unsynced)
		return fmt.Errorf("kube: informer caches not synced: %s", strings.Join(unsynced, ", "))
	}
	return nil
}

func (s *Set) recordFirstSeen(kind string, informer cache.SharedIndexInformer) {
	handler := firstSeenHandler{kind: kind, tracker: s.FirstSeen}
	_, _ = informer.AddEventHandler(handler)
}

type firstSeenHandler struct {
	kind    string
	tracker *FirstSeen
}

func (h firstSeenHandler) OnAdd(obj interface{}, isInInitialList bool) {
	if object, err := meta.Accessor(obj); err == nil {
		h.tracker.Record(h.kind, object, isInInitialList)
	}
}

func (firstSeenHandler) OnUpdate(oldObj, newObj interface{}) {}

func (h firstSeenHandler) OnDelete(obj interface{}) {
	if object, ok := deletedObject(obj); ok {
		h.tracker.Forget(h.kind, object)
	}
}

func deletedObject(obj interface{}) (metav1.Object, bool) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	} else if tombstone, ok := obj.(*cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	object, err := meta.Accessor(obj)
	if err != nil {
		return nil, false
	}
	return object, true
}

var _ cache.ResourceEventHandler = firstSeenHandler{}
