package render

import (
	"fmt"

	"github.com/ab2525/kubetorio/bridge/internal/layout"
	"github.com/ab2525/kubetorio/bridge/internal/model"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

type workloadKey struct {
	namespace string
	kind      string
	name      string
}

type workloadData struct {
	uid    types.UID
	kind   string
	proto  string
	label  string
	status string
	badges []string
	tags   map[string]string
}

type modelIndex struct {
	namespaces       map[string]*corev1.Namespace
	nodes            map[string]*corev1.Node
	workloads        map[workloadKey]workloadData
	podsByUID        map[types.UID]*corev1.Pod
	podsByName       map[string]*corev1.Pod
	graph            *model.Graph
	rolloutRevisions map[workloadKey]map[string]struct{}
}

func newModelIndex(input model.Input) *modelIndex {
	index := &modelIndex{
		namespaces:       make(map[string]*corev1.Namespace, len(input.Namespaces)),
		nodes:            make(map[string]*corev1.Node, len(input.Nodes)),
		workloads:        make(map[workloadKey]workloadData),
		podsByUID:        make(map[types.UID]*corev1.Pod, len(input.Pods)),
		podsByName:       make(map[string]*corev1.Pod, len(input.Pods)),
		rolloutRevisions: make(map[workloadKey]map[string]struct{}),
	}
	for _, namespace := range input.Namespaces {
		if namespace != nil {
			index.namespaces[namespace.Name] = namespace
		}
	}
	for _, node := range input.Nodes {
		if node != nil {
			index.nodes[node.Name] = node
		}
	}
	for _, pod := range input.Pods {
		if pod == nil {
			continue
		}
		if pod.UID != "" {
			index.podsByUID[pod.UID] = pod
		}
		index.podsByName[namespacedName(pod.Namespace, pod.Name)] = pod
	}
	for _, deployment := range input.Deployments {
		if deployment != nil {
			index.addDeployment(deployment)
		}
	}
	for _, statefulSet := range input.StatefulSets {
		if statefulSet != nil {
			index.addStatefulSet(statefulSet)
		}
	}
	for _, daemonSet := range input.DaemonSets {
		if daemonSet != nil {
			index.addDaemonSet(daemonSet)
		}
	}
	for _, job := range input.Jobs {
		if job != nil {
			index.addJob(job)
		}
	}
	for _, cronJob := range input.CronJobs {
		if cronJob != nil {
			index.addCronJob(cronJob)
		}
	}
	index.graph = model.NewGraph(input)
	index.indexRolloutRevisions()
	return index
}

// indexRolloutRevisions records every revision currently present per
// workload. A workload with more than one revision is visibly rolling even
// when its aggregate status has already caught up.
func (ix *modelIndex) indexRolloutRevisions() {
	if ix.graph == nil {
		return
	}
	for _, pod := range ix.graph.Pods {
		if pod.RolloutRevision == "" {
			continue
		}
		key, ok := rolloutWorkload(pod.OwnerChain)
		if !ok {
			continue
		}
		revisions := ix.rolloutRevisions[key]
		if revisions == nil {
			revisions = make(map[string]struct{})
			ix.rolloutRevisions[key] = revisions
		}
		revisions[pod.RolloutRevision] = struct{}{}
	}
}

func rolloutWorkload(chain []model.ResourceRef) (workloadKey, bool) {
	if len(chain) >= 3 && chain[1].Kind == model.KindReplicaSet && chain[2].Kind == model.KindDeployment {
		return workloadKey{namespace: chain[2].Namespace, kind: model.KindDeployment, name: chain[2].Name}, true
	}
	if len(chain) >= 2 {
		switch chain[1].Kind {
		case model.KindStatefulSet, model.KindDaemonSet:
			return workloadKey{namespace: chain[1].Namespace, kind: chain[1].Kind, name: chain[1].Name}, true
		}
	}
	return workloadKey{}, false
}

// isNewRevision reports whether this pod is the new side of a rollout. A
// rollout is only visible when old and new revisions coexist in the
// snapshot; scale-ups and unready pods of a single revision are not rollouts.
func (ix *modelIndex) isNewRevision(pod *corev1.Pod) bool {
	if ix.graph == nil || pod == nil {
		return false
	}
	derived, ok := ix.graph.PodByUID(pod.UID)
	if !ok {
		derived, ok = ix.graph.Pod(pod.Namespace, pod.Name)
	}
	if !ok || !derived.IsNewRevision {
		return false
	}
	key, ok := rolloutWorkload(derived.OwnerChain)
	if !ok {
		return false
	}
	return len(ix.rolloutRevisions[key]) > 1
}

func (ix *modelIndex) pod(placement layout.PodPlacement) *corev1.Pod {
	if placement.UID != "" {
		if pod, ok := ix.podsByUID[types.UID(placement.UID)]; ok {
			return pod
		}
		return nil
	}
	if pod, ok := ix.podsByName[namespacedName(placement.Namespace, placement.Name)]; ok {
		return pod
	}
	return nil
}

func (ix *modelIndex) workload(ref layout.WorkloadRef) *workloadData {
	key := workloadKey{namespace: ref.Namespace, kind: ref.Kind, name: ref.Name}
	data, ok := ix.workloads[key]
	if !ok {
		return nil
	}
	if ref.UID != "" && data.uid != "" && string(data.uid) != ref.UID {
		// The layout still points at the previous incarnation of this name.
		return nil
	}
	return &data
}

func (ix *modelIndex) put(ref workloadKey, data workloadData) {
	ix.workloads[ref] = data
}

func (ix *modelIndex) addDeployment(deployment *appsv1.Deployment) {
	desired := replicas(deployment.Spec.Replicas)
	ready := int(deployment.Status.ReadyReplicas)
	updated := int(deployment.Status.UpdatedReplicas)
	ix.put(workloadKey{deployment.Namespace, model.KindDeployment, deployment.Name}, workloadData{
		uid:    deployment.UID,
		kind:   model.KindDeployment,
		proto:  ProtoWorkloadHeader,
		label:  countsLabel(model.KindDeployment, deployment.Name, desired, ready, updated),
		status: workloadStatus(desired, ready, updated),
		badges: readyBadge(desired, ready, updated),
		tags:   countsTags(desired, ready, updated),
	})
}

func (ix *modelIndex) addStatefulSet(statefulSet *appsv1.StatefulSet) {
	desired := replicas(statefulSet.Spec.Replicas)
	ready := int(statefulSet.Status.ReadyReplicas)
	updated := int(statefulSet.Status.UpdatedReplicas)
	ix.put(workloadKey{statefulSet.Namespace, model.KindStatefulSet, statefulSet.Name}, workloadData{
		uid:    statefulSet.UID,
		kind:   model.KindStatefulSet,
		proto:  ProtoWorkloadHeader,
		label:  countsLabel(model.KindStatefulSet, statefulSet.Name, desired, ready, updated),
		status: workloadStatus(desired, ready, updated),
		badges: readyBadge(desired, ready, updated),
		tags:   countsTags(desired, ready, updated),
	})
}

func (ix *modelIndex) addDaemonSet(daemonSet *appsv1.DaemonSet) {
	desired := int(daemonSet.Status.DesiredNumberScheduled)
	ready := int(daemonSet.Status.NumberReady)
	updated := int(daemonSet.Status.UpdatedNumberScheduled)
	ix.put(workloadKey{daemonSet.Namespace, model.KindDaemonSet, daemonSet.Name}, workloadData{
		uid:    daemonSet.UID,
		kind:   model.KindDaemonSet,
		proto:  ProtoWorkloadHeader,
		label:  countsLabel(model.KindDaemonSet, daemonSet.Name, desired, ready, updated),
		status: workloadStatus(desired, ready, updated),
		badges: readyBadge(desired, ready, updated),
		tags:   countsTags(desired, ready, updated),
	})
}

func (ix *modelIndex) addJob(job *batchv1.Job) {
	completions := 0
	hasCompletions := job.Spec.Completions != nil
	if hasCompletions {
		completions = int(*job.Spec.Completions)
	}
	succeeded := int(job.Status.Succeeded)
	failed := int(job.Status.Failed)
	active := int(job.Status.Active)
	status := "pending"
	switch {
	case jobComplete(job):
		status = "succeeded"
	case jobFailed(job):
		status = "failed"
	case active > 0:
		status = "running"
	}
	badges := []string{}
	if status == "succeeded" {
		badges = append(badges, "succeeded")
	} else if status == "failed" {
		badges = append(badges, "failed")
	}
	label := fmt.Sprintf("%s/%s succeeded=%d", model.KindJob, job.Name, succeeded)
	tags := map[string]string{
		"succeeded": fmt.Sprintf("%d", succeeded),
		"failed":    fmt.Sprintf("%d", failed),
		"active":    fmt.Sprintf("%d", active),
	}
	if hasCompletions {
		label += fmt.Sprintf("/%d", completions)
		tags["completions"] = fmt.Sprintf("%d", completions)
	}
	ix.put(workloadKey{job.Namespace, model.KindJob, job.Name}, workloadData{
		uid:    job.UID,
		kind:   model.KindJob,
		proto:  ProtoJob,
		label:  label,
		status: status,
		badges: badges,
		tags:   tags,
	})
}

func (ix *modelIndex) addCronJob(cronJob *batchv1.CronJob) {
	suspended := cronJob.Spec.Suspend != nil && *cronJob.Spec.Suspend
	status := "running"
	if suspended {
		status = "suspended"
	}
	badges := []string{"clock"}
	label := model.KindCronJob + "/" + cronJob.Name
	if cronJob.Spec.Schedule != "" {
		label += " [" + cronJob.Spec.Schedule + "]"
	}
	ix.put(workloadKey{cronJob.Namespace, model.KindCronJob, cronJob.Name}, workloadData{
		uid:    cronJob.UID,
		kind:   model.KindCronJob,
		proto:  ProtoCronJobHeader,
		label:  label,
		status: status,
		badges: badges,
		tags: map[string]string{
			"schedule": cronJob.Spec.Schedule,
			"suspend":  fmt.Sprintf("%t", suspended),
			"active":   fmt.Sprintf("%d", len(cronJob.Status.Active)),
		},
	})
}

func replicas(value *int32) int {
	if value == nil {
		return 1
	}
	return int(*value)
}

func countsLabel(kind, name string, desired, ready, updated int) string {
	return fmt.Sprintf("%s/%s desired=%d ready=%d updated=%d", kind, name, desired, ready, updated)
}

func countsTags(desired, ready, updated int) map[string]string {
	return map[string]string{
		"desired": fmt.Sprintf("%d", desired),
		"ready":   fmt.Sprintf("%d", ready),
		"updated": fmt.Sprintf("%d", updated),
	}
}

func workloadStatus(desired, ready, updated int) string {
	switch {
	case desired == 0:
		return "idle"
	case ready == desired && updated == desired:
		return "running"
	default:
		return "updating"
	}
}

func readyBadge(desired, ready, updated int) []string {
	if desired > 0 && ready == desired && updated == desired {
		return []string{"ready"}
	}
	return []string{}
}

func jobComplete(job *batchv1.Job) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobComplete && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func jobFailed(job *batchv1.Job) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func namespacedName(namespace, name string) string {
	return namespace + "\x00" + name
}
