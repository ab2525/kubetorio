package e2e

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
)

const latencyBudget = 2 * time.Second

func TestLiveReadOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("live e2e skipped in short mode")
	}
	if os.Getenv("KUBETORIO_E2E") == "" {
		t.Skip("set KUBETORIO_E2E=1 (or run make e2e-live) to run the kind/compose scenarios")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	stack := newStack(t)
	t.Cleanup(stack.down)
	stack.up(ctx)

	scenarios := []struct {
		name string
		run  func(context.Context)
	}{
		{"scale", stack.testScale},
		{"delete-pod", stack.testDeletePod},
		{"rolling-update", stack.testRollingUpdate},
		{"restart-bridge", stack.testRestartBridge},
		{"save-restart", stack.testSaveRestart},
		{"layout-store-rebuild", stack.testLayoutStoreRebuild},
		{"cold-starts-identical", stack.testColdStartsIdentical},
	}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario.name, func(t *testing.T) {
			stack.t = t
			scenario.run(ctx)
		})
	}
}

// testScale applies a manifest, scales the Deployment up and down, and
// measures how long each cluster change takes to appear in /kt-dump.
func (s *stack) testScale(ctx context.Context) {
	s.resetWorkload(ctx, 2)
	s.waitForPods(ctx, 2, worldTimeout)

	var latencies []time.Duration
	for _, replicas := range []int{4, 2, 5, 2} {
		start := time.Now()
		output, err := s.kubectl("-n", namespaceName, "scale", "deployment/web",
			"--replicas", fmt.Sprint(replicas)).CombinedOutput()
		if err != nil {
			s.t.Fatalf("kubectl scale to %d: %v\n%s", replicas, err, output)
		}
		apiSeen := s.waitForAPIPodCount(ctx, replicas, 10*time.Second)
		s.waitForPods(ctx, replicas, 10*time.Second)
		visible := time.Now()
		latency := visible.Sub(apiSeen)
		total := visible.Sub(start)
		latencies = append(latencies, latency)
		s.t.Logf("scale to %d: cluster event to world %s (kubectl to world %s)",
			replicas, latency.Round(time.Millisecond), total.Round(time.Millisecond))
		if latency > latencyBudget {
			s.t.Errorf("scale to %d became visible %s after the cluster event, budget %s",
				replicas, latency, latencyBudget)
		}
	}
	s.t.Logf("scale latency p95 %s (budget %s)", percentile(latencies, 0.95).Round(time.Millisecond), latencyBudget)
}

// testDeletePod removes one pod and expects its machine to disappear while
// a replacement appears in a free slot of the same workload line.
func (s *stack) testDeletePod(ctx context.Context) {
	s.resetWorkload(ctx, 3)
	s.waitForPods(ctx, 3, worldTimeout)

	beforeSnapshot, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump before delete: %v", err)
	}
	before := podsInNamespace(beforeSnapshot, namespaceName)
	if len(before) != 3 {
		s.t.Fatalf("before delete: %d pods, want 3", len(before))
	}
	victim := before[0]
	survivors := make(map[string]bool)
	survivorPositions := make(map[oracle.Position]bool)
	for _, pod := range before {
		if pod.Key == victim.Key {
			continue
		}
		survivors[pod.Key] = true
		survivorPositions[pod.Position] = true
	}

	start := time.Now()
	output, err := s.kubectl("-n", namespaceName, "delete", "pod", victim.Tags["pod"], "--wait=false").CombinedOutput()
	if err != nil {
		s.t.Fatalf("kubectl delete pod: %v\n%s", err, output)
	}

	var replacement oracle.Entity
	s.waitFor(ctx, 10*time.Second, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		pods := podsInNamespace(snapshot, namespaceName)
		if len(pods) != 3 {
			return false, nil
		}
		if _, exists := podKeys(pods)[victim.Key]; exists {
			return false, nil
		}
		replacement = oracle.Entity{}
		for _, pod := range pods {
			if !survivors[pod.Key] {
				replacement = pod
			}
		}
		return replacement.Key != "" && replacement.Key != victim.Key, nil
	})
	elapsed := time.Since(start)
	s.t.Logf("replacement %s rendered in %s at %v (victim was at %v)",
		replacement.Key, elapsed.Round(time.Millisecond), replacement.Position, victim.Position)
	if elapsed > 5*time.Second {
		s.t.Errorf("pod replacement took %s, want under 5s", elapsed)
	}
	if survivorPositions[replacement.Position] {
		s.t.Errorf("replacement landed on a surviving pod's slot: %v", replacement.Position)
	}
	if replacement.Position == victim.Position {
		s.t.Logf("replacement reused the victim's freed slot")
	}
}

// testRollingUpdate changes the image and checks that the line turns over:
// new-revision pods appear while old ones still exist, the old pods then
// disappear, and the workload/node entities never move.
func (s *stack) testRollingUpdate(ctx context.Context) {
	s.t.Log("resetting workload to 3 replicas")
	s.resetWorkload(ctx, 3)
	s.t.Log("waiting for initial rollout")
	s.waitForRollout(ctx)
	s.waitForPods(ctx, 3, worldTimeout)
	s.t.Log("initial rollout ready")

	beforeSnapshot, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump before rollout: %v", err)
	}
	oldKeys := podKeys(podsInNamespace(beforeSnapshot, namespaceName))
	nonPodPositions := positionsExceptRole(beforeSnapshot, "pod")

	output, err := s.kubectl("-n", namespaceName, "set", "image", "deployment/web", "web="+busyboxImage137).CombinedOutput()
	if err != nil {
		s.t.Fatalf("kubectl set image: %v\n%s", err, output)
	}
	s.t.Log("image updated; waiting for old and new revisions to coexist")

	// The manifest's readiness delay keeps old and new pods side by side, so
	// the new-revision tint must be observable in the oracle.
	s.waitFor(ctx, 60*time.Second, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		oldPresent := false
		newRevision := false
		for _, pod := range podsInNamespace(snapshot, namespaceName) {
			if oldKeys[pod.Key] {
				oldPresent = true
			}
			if hasBadge(pod, "new-revision") {
				newRevision = true
			}
		}
		return oldPresent && newRevision, nil
	})
	s.t.Logf("observed old and new revisions side by side")

	lastLog := time.Now()
	s.waitFor(ctx, 120*time.Second, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		pods := podsInNamespace(snapshot, namespaceName)
		if time.Since(lastLog) >= 15*time.Second {
			s.t.Logf("rollout still in progress: %s", describePods(pods))
			if output, err := s.kubectl("-n", namespaceName, "get", "pods", "-o", "wide").CombinedOutput(); err == nil {
				s.t.Logf("kubernetes pods:\n%s", output)
			}
			lastLog = time.Now()
		}
		if len(pods) != 3 {
			return false, nil
		}
		for _, pod := range pods {
			if oldKeys[pod.Key] || hasBadge(pod, "new-revision") {
				return false, nil
			}
		}
		return true, nil
	})

	afterSnapshot, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump after rollout: %v", err)
	}
	if got := positionsExceptRole(afterSnapshot, "pod"); !equalPositions(got, nonPodPositions) {
		s.t.Errorf("non-pod entities moved during rollout:\nbefore %v\nafter  %v", nonPodPositions, got)
	}
	for _, pod := range podsInNamespace(afterSnapshot, namespaceName) {
		if oldKeys[pod.Key] {
			s.t.Errorf("old pod %s survived the rollout", pod.Key)
		}
	}
}

// testRestartBridge restarts only the bridge and requires the complete
// layout to stay put.
func (s *stack) testRestartBridge(ctx context.Context) {
	s.t.Log("resetting workload")
	s.resetWorkload(ctx, 2)
	s.waitForPods(ctx, 2, worldTimeout)
	s.waitForStableWorld(ctx)
	s.t.Log("baseline captured")

	before, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump before bridge restart: %v", err)
	}
	beforeSignature := signatureOf(before)

	s.restartBridge(ctx)
	s.t.Log("bridge restarted")
	s.waitFor(ctx, worldTimeout, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		return snapshot.Generation > before.Generation, nil
	})
	s.waitForStableWorld(ctx)

	after, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump after bridge restart: %v", err)
	}
	if signature := signatureOf(after); signature != beforeSignature {
		s.t.Errorf("bridge restart moved entities:\nbefore %s\nafter  %s", beforeSignature, signature)
	}
}

// testSaveRestart deletes the Factorio save and checks that the persisted
// layout store recreates exactly the same world in the fresh save.
func (s *stack) testSaveRestart(ctx context.Context) {
	s.t.Log("resetting workload")
	s.resetWorkload(ctx, 2)
	s.waitForPods(ctx, 2, worldTimeout)
	s.waitForStableWorld(ctx)
	s.t.Log("baseline captured")

	before, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump before save deletion: %v", err)
	}
	beforeSignature := signatureOf(before)

	s.restartFactorio(ctx, true, false)
	s.t.Log("save deleted and stack restarted")
	s.waitForStableWorld(ctx)

	after, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump after save deletion: %v", err)
	}
	if signature := signatureOf(after); signature != beforeSignature {
		s.t.Errorf("fresh save did not reproduce the layout:\nbefore %s\nafter  %s", beforeSignature, signature)
	}
}

// testLayoutStoreRebuild deletes the bridge layout store and checks that the
// /kt-dump rebuild path keeps every entity in place.
func (s *stack) testLayoutStoreRebuild(ctx context.Context) {
	s.t.Log("resetting workload")
	s.resetWorkload(ctx, 2)
	s.waitForPods(ctx, 2, worldTimeout)
	s.waitForStableWorld(ctx)
	s.t.Log("baseline captured")

	before, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump before layout-store deletion: %v", err)
	}
	beforeSignature := signatureOf(before)

	s.restartFactorio(ctx, false, true)
	s.t.Log("layout store deleted and stack restarted")
	// A full resync on the rebuilt engine must advance the generation. This
	// proves the bridge is alive and reconciled, not just that the old world
	// is still sitting in the save.
	s.waitFor(ctx, worldTimeout, func() (bool, error) {
		snapshot, err := s.dump()
		if err != nil {
			return false, err
		}
		return snapshot.Generation > before.Generation, nil
	})
	s.waitForStableWorld(ctx)

	after, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump after layout-store deletion: %v", err)
	}
	if signature := signatureOf(after); signature != beforeSignature {
		s.t.Errorf("rebuilt layout moved entities:\nbefore %s\nafter  %s", beforeSignature, signature)
	}
}

// testColdStartsIdentical deletes both the save and the layout store twice.
// With neither piece of state, two cold starts against the same cluster must
// produce byte-identical layouts.
func (s *stack) testColdStartsIdentical(ctx context.Context) {
	s.t.Log("resetting workload")
	s.resetWorkload(ctx, 2)
	s.waitForStableWorld(ctx)
	s.t.Log("baseline captured")

	s.restartFactorio(ctx, true, true)
	s.t.Log("first cold start")
	s.waitForStableWorld(ctx)
	firstSnapshot, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump first cold start: %v", err)
	}
	first := signatureOf(firstSnapshot)

	s.restartFactorio(ctx, true, true)
	s.t.Log("second cold start")
	s.waitForStableWorld(ctx)
	secondSnapshot, err := s.dump()
	if err != nil {
		s.t.Fatalf("dump second cold start: %v", err)
	}
	second := signatureOf(secondSnapshot)

	if first != second {
		s.t.Errorf("cold starts produced different layouts:\nfirst  %s\nsecond %s", first, second)
	}
}

func percentile(values []time.Duration, p float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted)-1) * p)
	return sorted[index]
}

func describePods(pods []oracle.Entity) string {
	parts := make([]string, 0, len(pods))
	for _, pod := range pods {
		parts = append(parts, fmt.Sprintf("%s[%s badges=%v]", pod.Tags["pod"], pod.Status, pod.Badges))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func positionsExceptRole(snapshot oracle.Snapshot, role string) map[string]oracle.Position {
	positions := make(map[string]oracle.Position)
	for key, entity := range snapshot.Entities {
		if entity.Tags["role"] == role {
			continue
		}
		positions[key] = entity.Position
	}
	return positions
}

func equalPositions(a, b map[string]oracle.Position) bool {
	if len(a) != len(b) {
		return false
	}
	keys := make([]string, 0, len(a))
	for key := range a {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if a[key] != b[key] {
			return false
		}
	}
	return true
}
