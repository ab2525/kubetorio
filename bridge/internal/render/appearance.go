package render

import (
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Pod badge identifiers. The mod maps these semantic names to the badge
// sprites in prototypes/badges.lua; the bridge never names a sprite directly.
const (
	BadgeNotReady    = "not-ready"
	BadgePending     = "pending"
	BadgeWaiting     = "waiting"
	BadgeImageError  = "image-error"
	BadgeCrashLoop   = "crash-loop"
	BadgeOOM         = "oom"
	BadgeTerminating = "terminating"
	BadgeSucceeded   = "succeeded"
	BadgeFailed      = "failed"
	BadgeNewRevision = "new-revision"
)

const (
	oomReason          = "OOMKilled"
	imagePullReason    = "ImagePullBackOff"
	errImagePullReason = "ErrImagePull"
	crashLoopReason    = "CrashLoopBackOff"
)

// podAppearance maps one pod's phase and container states to the status and
// badges the mod renders (spec 4.3). Status stays the lower-case Kubernetes
// phase so existing phase-level consumers keep working; badges carry the
// specific appearance. newRevision adds the rollout tint marker.
func podAppearance(pod *corev1.Pod, newRevision bool) (string, []string) {
	if pod == nil {
		return "unknown", nil
	}

	phase := pod.Status.Phase
	status := strings.ToLower(string(phase))
	if status == "" {
		status = "unknown"
	}

	badges := make([]string, 0, 4)
	add := func(badge string) {
		for _, existing := range badges {
			if existing == badge {
				return
			}
		}
		badges = append(badges, badge)
	}

	terminating := pod.DeletionTimestamp != nil
	crashLoop := hasWaitingReason(pod, crashLoopReason)
	oom := podOOMObserved(pod)
	showRestartCount := false

	switch {
	case terminating:
		status = "terminating"
		add(BadgeTerminating)
	case phase == corev1.PodSucceeded:
		add(BadgeSucceeded)
	case phase == corev1.PodFailed:
		add(BadgeFailed)
	case phase == corev1.PodPending:
		switch {
		case podUnscheduled(pod):
			add(BadgePending)
		case hasImagePullFailure(pod):
			add(BadgeImageError)
		case crashLoop:
			add(BadgeCrashLoop)
			showRestartCount = true
		default:
			add(BadgeWaiting)
		}
	case phase == corev1.PodRunning:
		switch {
		case hasImagePullFailure(pod):
			add(BadgeImageError)
		case crashLoop:
			add(BadgeCrashLoop)
			showRestartCount = true
		case !podReady(pod):
			add(BadgeNotReady)
		}
	}

	// OOM is a one-off effect rather than a steady state: the mod fires an
	// explosion once per restart count and then leaves the current phase's
	// appearance in place.
	if oom {
		add(BadgeOOM)
		showRestartCount = true
	}
	if showRestartCount {
		add(restartBadge(restartCount(pod)))
	}
	if newRevision {
		add(BadgeNewRevision)
	}
	return status, badges
}

// restartBadge is the visible restart count attached to crash-loop and OOM
// pods. The mod renders the number as text and uses it as the one-off
// explosion token.
func restartBadge(count int) string {
	if count < 0 {
		count = 0
	}
	return "restarts-" + strconv.Itoa(count)
}

func podUnscheduled(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			return true
		}
	}
	return pod.Spec.NodeName == ""
}

func hasImagePullFailure(pod *corev1.Pod) bool {
	return hasWaitingReason(pod, imagePullReason) || hasWaitingReason(pod, errImagePullReason)
}

func hasWaitingReason(pod *corev1.Pod, reason string) bool {
	for _, status := range allContainerStatuses(pod) {
		if status.State.Waiting != nil && status.State.Waiting.Reason == reason {
			return true
		}
	}
	return false
}

// podOOMObserved reports whether any container's current or last terminated
// state is OOMKilled. The last-termination half is the spec's "OOMKilled
// (last termination)" case: the container may already be running again.
func podOOMObserved(pod *corev1.Pod) bool {
	for _, status := range allContainerStatuses(pod) {
		if terminatedByOOM(status.State.Terminated) || terminatedByOOM(status.LastTerminationState.Terminated) {
			return true
		}
	}
	return false
}

func terminatedByOOM(state *corev1.ContainerStateTerminated) bool {
	return state != nil && state.Reason == oomReason
}

func restartCount(pod *corev1.Pod) int {
	total := 0
	for _, status := range allContainerStatuses(pod) {
		if status.RestartCount > 0 {
			total += int(status.RestartCount)
		}
	}
	return total
}

// podReady treats a running pod with no readiness information as ready. That
// is the useful behaviour for hand-built fixtures; the API's explicit
// PodReady condition always wins when it is present.
func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	if len(pod.Status.ContainerStatuses) == 0 && len(pod.Status.InitContainerStatuses) == 0 {
		return true
	}
	for _, status := range pod.Status.InitContainerStatuses {
		terminated := status.State.Terminated
		if terminated == nil || terminated.ExitCode != 0 {
			return false
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if !status.Ready {
			return false
		}
	}
	return true
}

func allContainerStatuses(pod *corev1.Pod) []corev1.ContainerStatus {
	statuses := make([]corev1.ContainerStatus, 0,
		len(pod.Status.InitContainerStatuses)+len(pod.Status.ContainerStatuses))
	statuses = append(statuses, pod.Status.InitContainerStatuses...)
	statuses = append(statuses, pod.Status.ContainerStatuses...)
	return statuses
}
