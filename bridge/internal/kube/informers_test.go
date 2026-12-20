package kube

import (
	"context"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes/fake"
)

var testEpoch = time.Unix(1_700_000_000, 0).UTC()

func stamped(uid, namespace, name string, offset time.Duration) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		UID:               types.UID(uid),
		Namespace:         namespace,
		Name:              name,
		CreationTimestamp: metav1.NewTime(testEpoch.Add(offset)),
	}
}

func coreObjects() []runtime.Object {
	return []runtime.Object{
		&corev1.Namespace{ObjectMeta: stamped("ns-a-uid", "", "ns-a", 30*time.Second)},
		&corev1.Node{ObjectMeta: stamped("node-a-uid", "", "node-a", 20*time.Second)},
		&corev1.Pod{ObjectMeta: stamped("pod-a-uid", "ns-a", "pod-a", 10*time.Second)},
	}
}

func workloadObjects() []runtime.Object {
	return []runtime.Object{
		&appsv1.Deployment{ObjectMeta: stamped("deploy-a-uid", "ns-a", "deploy-a", 40*time.Second)},
		&appsv1.ReplicaSet{ObjectMeta: stamped("rs-a-uid", "ns-a", "rs-a", 50*time.Second)},
		&appsv1.StatefulSet{ObjectMeta: stamped("sts-a-uid", "ns-a", "sts-a", 60*time.Second)},
		&appsv1.DaemonSet{ObjectMeta: stamped("ds-a-uid", "ns-a", "ds-a", 70*time.Second)},
		&batchv1.Job{ObjectMeta: stamped("job-a-uid", "ns-a", "job-a", 80*time.Second)},
		&batchv1.CronJob{ObjectMeta: stamped("cron-a-uid", "ns-a", "cron-a", 90*time.Second)},
	}
}

func waitForCondition(t *testing.T, what string, condition func() (bool, error)) {
	t.Helper()
	if err := wait.PollImmediate(5*time.Millisecond, 5*time.Second, condition); err != nil {
		t.Fatalf("waiting for %s: %v", what, err)
	}
}

func TestSetSyncsAllNineInformers(t *testing.T) {
	objects := append(coreObjects(), workloadObjects()...)
	client := fake.NewSimpleClientset(objects...)
	set := NewSet(client)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	set.Start(ctx)

	syncCtx, syncCancel := context.WithTimeout(ctx, 5*time.Second)
	defer syncCancel()
	if err := set.WaitForCacheSync(syncCtx); err != nil {
		t.Fatalf("WaitForCacheSync: %v", err)
	}

	checks := []struct {
		name string
		get  func() error
	}{
		{"Namespace", func() error { _, err := set.Namespaces.Lister().Get("ns-a"); return err }},
		{"Node", func() error { _, err := set.Nodes.Lister().Get("node-a"); return err }},
		{"Pod", func() error { _, err := set.Pods.Lister().Pods("ns-a").Get("pod-a"); return err }},
		{"Deployment", func() error { _, err := set.Deployments.Lister().Deployments("ns-a").Get("deploy-a"); return err }},
		{"ReplicaSet", func() error { _, err := set.ReplicaSets.Lister().ReplicaSets("ns-a").Get("rs-a"); return err }},
		{"StatefulSet", func() error { _, err := set.StatefulSets.Lister().StatefulSets("ns-a").Get("sts-a"); return err }},
		{"DaemonSet", func() error { _, err := set.DaemonSets.Lister().DaemonSets("ns-a").Get("ds-a"); return err }},
		{"Job", func() error { _, err := set.Jobs.Lister().Jobs("ns-a").Get("job-a"); return err }},
		{"CronJob", func() error { _, err := set.CronJobs.Lister().CronJobs("ns-a").Get("cron-a"); return err }},
	}
	for _, check := range checks {
		if err := check.get(); err != nil {
			t.Errorf("%s lister: %v", check.name, err)
		}
	}

	waitForCondition(t, "initial first-seen records", func() (bool, error) {
		return set.FirstSeen.Len() == len(objects), nil
	})

	entries := set.FirstSeen.Ordered()
	wantOrder := []string{
		KindPod, KindNode, KindNamespace, KindDeployment, KindReplicaSet,
		KindStatefulSet, KindDaemonSet, KindJob, KindCronJob,
	}
	for i, want := range wantOrder {
		if entries[i].Kind != want {
			t.Fatalf("initial order = %v, want kinds %v", seenNames(entries), wantOrder)
		}
		if !entries[i].Initial {
			t.Fatalf("%s was not marked initial", entries[i].Kind)
		}
	}
}

func TestSetRecordsLaterArrivalsInArrivalOrder(t *testing.T) {
	client := fake.NewSimpleClientset()
	set := NewSet(client)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	set.Start(ctx)
	syncCtx, syncCancel := context.WithTimeout(ctx, 5*time.Second)
	defer syncCancel()
	if err := set.WaitForCacheSync(syncCtx); err != nil {
		t.Fatalf("WaitForCacheSync: %v", err)
	}

	// Give the late pods an older creation timestamp than any initial object
	// would have. Spec 5.3 still puts them after initial-list entries because
	// only arrival order applies to later objects.
	for i, name := range []string{"late-1", "late-2"} {
		pod := &corev1.Pod{ObjectMeta: stamped("uid-"+name, "ns-a", name, time.Duration(-i)*time.Second)}
		if _, err := client.CoreV1().Pods("ns-a").Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		want := i + 1
		waitForCondition(t, name+" first-seen record", func() (bool, error) {
			return set.FirstSeen.Len() == want, nil
		})
	}

	entries := set.FirstSeen.Ordered()
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	for i, want := range []string{"late-1", "late-2"} {
		if entries[i].Name != want {
			t.Fatalf("arrival order = %v, want [late-1 late-2]", seenNames(entries))
		}
		if entries[i].Initial {
			t.Fatalf("%s should be a later arrival", entries[i].Name)
		}
	}
}

func TestSetWaitForCacheSyncHonorsContext(t *testing.T) {
	client := fake.NewSimpleClientset()
	set := NewSet(client)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	set.Start(ctx)

	if err := set.WaitForCacheSync(ctx); err == nil {
		t.Fatal("expected a cache sync error after cancellation")
	}
}
