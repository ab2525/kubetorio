package render

import (
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/ab2525/kubetorio/bridge/internal/model"
)

func TestPodAppearanceTable(t *testing.T) {
	now := metav1.NewTime(time.Unix(1_700_000_000, 0))
	tests := []struct {
		name        string
		pod         *corev1.Pod
		newRevision bool
		wantStatus  string
		wantBadges  []string
	}{
		{
			name:       "running and ready uses the working animation",
			pod:        appearancePod(corev1.PodRunning, corev1.ConditionTrue, containerStatus("app", true, "", 0, "")),
			wantStatus: "running",
		},
		{
			name:       "running but not ready is idle with yellow badge",
			pod:        appearancePod(corev1.PodRunning, corev1.ConditionFalse, containerStatus("app", false, "", 0, "")),
			wantStatus: "running",
			wantBadges: []string{BadgeNotReady},
		},
		{
			name:       "pending unscheduled is ghost-tinted with no node",
			pod:        appearancePod(corev1.PodPending, corev1.ConditionFalse),
			wantStatus: "pending",
			wantBadges: []string{BadgePending},
		},
		{
			name: "pending scheduled is waiting for ingredients",
			pod: func() *corev1.Pod {
				pod := appearancePod(corev1.PodPending, corev1.ConditionFalse,
					containerStatus("app", false, "ContainerCreating", 0, ""))
				pod.Spec.NodeName = "node-a"
				return pod
			}(),
			wantStatus: "pending",
			wantBadges: []string{BadgeWaiting},
		},
		{
			name: "image pull backoff",
			pod: func() *corev1.Pod {
				pod := appearancePod(corev1.PodPending, corev1.ConditionFalse,
					containerStatus("app", false, imagePullReason, 0, ""))
				pod.Spec.NodeName = "node-a"
				return pod
			}(),
			wantStatus: "pending",
			wantBadges: []string{BadgeImageError},
		},
		{
			name: "err image pull",
			pod: func() *corev1.Pod {
				pod := appearancePod(corev1.PodPending, corev1.ConditionFalse,
					containerStatus("app", false, errImagePullReason, 0, ""))
				pod.Spec.NodeName = "node-a"
				return pod
			}(),
			wantStatus: "pending",
			wantBadges: []string{BadgeImageError},
		},
		{
			name: "crash loop backoff carries restart count and fire",
			pod: func() *corev1.Pod {
				pod := appearancePod(corev1.PodRunning, corev1.ConditionFalse,
					containerStatus("app", false, crashLoopReason, 3, ""))
				pod.Spec.NodeName = "node-a"
				return pod
			}(),
			wantStatus: "running",
			wantBadges: []string{BadgeCrashLoop, "restarts-3"},
		},
		{
			name: "oom killed last termination is a one-off explosion and count",
			pod: func() *corev1.Pod {
				pod := appearancePod(corev1.PodRunning, corev1.ConditionTrue,
					containerStatus("app", true, "", 4, oomReason))
				pod.Spec.NodeName = "node-a"
				return pod
			}(),
			wantStatus: "running",
			wantBadges: []string{BadgeOOM, "restarts-4"},
		},
		{
			name: "terminating overlays the current state",
			pod: func() *corev1.Pod {
				pod := appearancePod(corev1.PodRunning, corev1.ConditionTrue,
					containerStatus("app", true, "", 0, ""))
				pod.DeletionTimestamp = &now
				return pod
			}(),
			wantStatus: "terminating",
			wantBadges: []string{BadgeTerminating},
		},
		{
			name:       "succeeded goes dark with a green tick",
			pod:        appearancePod(corev1.PodSucceeded, corev1.ConditionFalse),
			wantStatus: "succeeded",
			wantBadges: []string{BadgeSucceeded},
		},
		{
			name:       "failed goes dark with a red cross",
			pod:        appearancePod(corev1.PodFailed, corev1.ConditionFalse),
			wantStatus: "failed",
			wantBadges: []string{BadgeFailed},
		},
		{
			name:        "new revision is marked for rollout tint",
			pod:         appearancePod(corev1.PodRunning, corev1.ConditionTrue, containerStatus("app", true, "", 0, "")),
			newRevision: true,
			wantStatus:  "running",
			wantBadges:  []string{BadgeNewRevision},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status, badges := podAppearance(test.pod, test.newRevision)
			if status != test.wantStatus {
				t.Errorf("status = %q, want %q", status, test.wantStatus)
			}
			if !slices.Equal(badges, test.wantBadges) {
				t.Errorf("badges = %v, want %v", badges, test.wantBadges)
			}
		})
	}
}

func TestPodAppearanceUsesInitContainerReasons(t *testing.T) {
	pod := appearancePod(corev1.PodPending, corev1.ConditionFalse)
	pod.Spec.NodeName = "node-a"
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name:  "setup",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: imagePullReason}},
	}}
	_, badges := podAppearance(pod, false)
	want := []string{BadgeImageError}
	if !slices.Equal(badges, want) {
		t.Fatalf("badges = %v, want %v", badges, want)
	}
}

func TestRenderMarksNewRevisionPodDuringRollout(t *testing.T) {
	const revisionAnnotation = "deployment.kubernetes.io/revision"
	input := testInput(t)
	deployment := input.Model.Deployments[0]
	deployment.Annotations = map[string]string{revisionAnnotation: "2"}
	deployment.Status.Replicas = 2
	deployment.Status.ReadyReplicas = 1
	deployment.Status.UpdatedReplicas = 1

	oldRS := rolloutRS("rs-old", "1", "dep-uid", true)
	newRS := rolloutRS("rs-new", "2", "dep-uid", true)
	input.Model.ReplicaSets = []*appsv1.ReplicaSet{oldRS, newRS}
	for _, pod := range input.Model.Pods {
		switch pod.Name {
		case "web-0":
			pod.OwnerReferences = append([]metav1.OwnerReference(nil), oldRS.OwnerReferences...)
			pod.OwnerReferences[0].Kind = "ReplicaSet"
			pod.OwnerReferences[0].Name = "rs-old"
			pod.OwnerReferences[0].UID = oldRS.UID
		case "web-1":
			pod.OwnerReferences = append([]metav1.OwnerReference(nil), newRS.OwnerReferences...)
			pod.OwnerReferences[0].Kind = "ReplicaSet"
			pod.OwnerReferences[0].Name = "rs-new"
			pod.OwnerReferences[0].UID = newRS.UID
		}
	}

	world, err := Build(input)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if badges := findEntity(t, world, "pod/pod-a").Badges; slices.Contains(badges, BadgeNewRevision) {
		t.Fatalf("old pod badges = %v, must not carry rollout tint", badges)
	}
	if badges := findEntity(t, world, "pod/pod-b").Badges; !slices.Contains(badges, BadgeNewRevision) {
		t.Fatalf("new pod badges = %v, want rollout tint", badges)
	}
}

func TestRolloutTintOnlyWhileLineTurnsOver(t *testing.T) {
	const revisionAnnotation = "deployment.kubernetes.io/revision"
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			UID:         types.UID("deploy-uid"),
			Namespace:   "demo",
			Name:        "web",
			Annotations: map[string]string{revisionAnnotation: "2"},
		},
		Spec: appsv1.DeploymentSpec{Replicas: int32Ptr(2)},
		Status: appsv1.DeploymentStatus{
			Replicas:        2,
			ReadyReplicas:   1,
			UpdatedReplicas: 1,
		},
	}
	oldRS := rolloutRS("rs-old", "1", "deploy-uid", true)
	newRS := rolloutRS("rs-new", "2", "deploy-uid", true)
	oldPod := rolloutPod("pod-old", "web-old", "rs-old")
	newPod := rolloutPod("pod-new", "web-new", "rs-new")

	index := newModelIndex(testModelInput(deployment, oldRS, newRS, oldPod, newPod))
	if index.isNewRevision(oldPod) {
		t.Fatal("old-revision pod must not be tinted")
	}
	if !index.isNewRevision(newPod) {
		t.Fatal("new-revision pod must be tinted while old revision is still present")
	}

	// A single revision on a fully updated workload is not a rollout.
	settled := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			UID:         types.UID("deploy-uid"),
			Namespace:   "demo",
			Name:        "web",
			Annotations: map[string]string{revisionAnnotation: "2"},
		},
		Spec:   appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
		Status: appsv1.DeploymentStatus{Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1},
	}
	settledIndex := newModelIndex(testModelInput(settled, newRS, newPod))
	if settledIndex.isNewRevision(newPod) {
		t.Fatal("settled workload must not stay tinted")
	}

	// Scaling or an unready pod within one revision is not a rollout.
	scaling := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			UID:         types.UID("deploy-uid"),
			Namespace:   "demo",
			Name:        "web",
			Annotations: map[string]string{revisionAnnotation: "2"},
		},
		Spec:   appsv1.DeploymentSpec{Replicas: int32Ptr(3)},
		Status: appsv1.DeploymentStatus{Replicas: 3, ReadyReplicas: 2, UpdatedReplicas: 3},
	}
	scalingIndex := newModelIndex(testModelInput(scaling, newRS, newPod))
	if scalingIndex.isNewRevision(newPod) {
		t.Fatal("single-revision scale-up/unready state must not be tinted as a rollout")
	}
}

func appearancePod(phase corev1.PodPhase, ready corev1.ConditionStatus, statuses ...corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID("pod-uid"), Namespace: "demo", Name: "pod"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{
			Phase:             phase,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}},
			ContainerStatuses: statuses,
		},
	}
}

func containerStatus(name string, ready bool, waitingReason string, restarts int32, lastReason string) corev1.ContainerStatus {
	status := corev1.ContainerStatus{Name: name, Ready: ready, RestartCount: restarts}
	if waitingReason != "" {
		status.State.Waiting = &corev1.ContainerStateWaiting{Reason: waitingReason}
	}
	if lastReason != "" {
		status.LastTerminationState.Terminated = &corev1.ContainerStateTerminated{Reason: lastReason}
	}
	return status
}

func rolloutRS(name, revision, owner string, controller bool) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
		UID:         types.UID(name + "-uid"),
		Namespace:   "demo",
		Name:        name,
		Annotations: map[string]string{"deployment.kubernetes.io/revision": revision},
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "apps/v1",
			Kind:       "Deployment",
			Name:       "web",
			UID:        types.UID(owner),
			Controller: &controller,
		}},
	}}
}

func rolloutPod(uid, name, rs string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			UID:       types.UID(uid),
			Namespace: "demo",
			Name:      name,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "ReplicaSet",
				Name:       rs,
				UID:        types.UID(rs + "-uid"),
				Controller: boolPtr(true),
			}},
		},
		Spec:   corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
}

func testModelInput(deployment *appsv1.Deployment, objects ...any) model.Input {
	input := model.Input{Deployments: []*appsv1.Deployment{deployment}}
	for _, object := range objects {
		switch typed := object.(type) {
		case *appsv1.ReplicaSet:
			input.ReplicaSets = append(input.ReplicaSets, typed)
		case *corev1.Pod:
			input.Pods = append(input.Pods, typed)
		}
	}
	return input
}

func int32Ptr(value int32) *int32 { return &value }
func boolPtr(value bool) *bool    { return &value }
