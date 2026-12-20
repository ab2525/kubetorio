package model

import (
	"reflect"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const testNamespace = "team-a"

func testMeta(uid, namespace, name string, owners ...metav1.OwnerReference) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		UID:             types.UID(uid),
		Namespace:       namespace,
		Name:            name,
		OwnerReferences: owners,
	}
}

func testController(kind, name, uid string) metav1.OwnerReference {
	controller := true
	return metav1.OwnerReference{
		Kind:       kind,
		Name:       name,
		UID:        types.UID(uid),
		Controller: &controller,
	}
}

func testOwnerReference(kind, name, uid string, controller *bool) metav1.OwnerReference {
	return metav1.OwnerReference{
		Kind:       kind,
		Name:       name,
		UID:        types.UID(uid),
		Controller: controller,
	}
}

func testPod(uid, namespace, name, nodeName string, owners ...metav1.OwnerReference) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: testMeta(uid, namespace, name, owners...),
		Spec:       corev1.PodSpec{NodeName: nodeName},
	}
}

func testReplicaSet(uid, namespace, name string, owners ...metav1.OwnerReference) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: testMeta(uid, namespace, name, owners...)}
}

func chainStrings(chain []ResourceRef) []string {
	out := make([]string, len(chain))
	for i := range chain {
		out[i] = chain[i].String()
	}
	return out
}

func TestOwnerChains(t *testing.T) {
	controller := true
	notController := false

	tests := []struct {
		name     string
		input    Input
		want     []string
		wantBare bool
	}{
		{
			name: "bare pod",
			input: Input{
				Pods: []*corev1.Pod{testPod("pod-uid", testNamespace, "loose", "")},
			},
			want:     []string{"Pod/team-a/loose"},
			wantBare: true,
		},
		{
			name: "pod to replica set to deployment",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "api-abc", "", testController(KindReplicaSet, "api-123", "rs-uid")),
				},
				ReplicaSets: []*appsv1.ReplicaSet{
					testReplicaSet("rs-uid", testNamespace, "api-123", testController(KindDeployment, "api", "deploy-uid")),
				},
				Deployments: []*appsv1.Deployment{
					{ObjectMeta: testMeta("deploy-uid", testNamespace, "api")},
				},
			},
			want: []string{
				"Pod/team-a/api-abc",
				"ReplicaSet/team-a/api-123",
				"Deployment/team-a/api",
			},
		},
		{
			name: "orphan replica set is still an owner",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "api-abc", "", testController(KindReplicaSet, "api-123", "rs-uid")),
				},
				ReplicaSets: []*appsv1.ReplicaSet{
					testReplicaSet("rs-uid", testNamespace, "api-123"),
				},
			},
			want: []string{
				"Pod/team-a/api-abc",
				"ReplicaSet/team-a/api-123",
			},
		},
		{
			name: "stateful set is a direct owner",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "db-0", "", testController(KindStatefulSet, "db", "sts-uid")),
				},
				StatefulSets: []*appsv1.StatefulSet{
					{ObjectMeta: testMeta("sts-uid", testNamespace, "db")},
				},
			},
			want: []string{
				"Pod/team-a/db-0",
				"StatefulSet/team-a/db",
			},
		},
		{
			name: "daemon set is a direct owner",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "agent-abc", "", testController(KindDaemonSet, "agent", "ds-uid")),
				},
				DaemonSets: []*appsv1.DaemonSet{
					{ObjectMeta: testMeta("ds-uid", testNamespace, "agent")},
				},
			},
			want: []string{
				"Pod/team-a/agent-abc",
				"DaemonSet/team-a/agent",
			},
		},
		{
			name: "job to cron job",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "backup-abc", "", testController(KindJob, "backup-123", "job-uid")),
				},
				Jobs: []*batchv1.Job{
					{ObjectMeta: testMeta("job-uid", testNamespace, "backup-123", testController(KindCronJob, "backup", "cron-uid"))},
				},
				CronJobs: []*batchv1.CronJob{
					{ObjectMeta: testMeta("cron-uid", testNamespace, "backup")},
				},
			},
			want: []string{
				"Pod/team-a/backup-abc",
				"Job/team-a/backup-123",
				"CronJob/team-a/backup",
			},
		},
		{
			name: "missing owner stays in the chain",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "api-abc", "", testController(KindReplicaSet, "api-123", "rs-uid")),
				},
			},
			want: []string{
				"Pod/team-a/api-abc",
				"ReplicaSet/team-a/api-123",
			},
		},
		{
			name: "owner uid mismatch is not resolved to a replacement",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "api-abc", "", testController(KindReplicaSet, "api-123", "old-rs-uid")),
				},
				ReplicaSets: []*appsv1.ReplicaSet{
					testReplicaSet("new-rs-uid", testNamespace, "api-123", testController(KindDeployment, "api", "deploy-uid")),
				},
				Deployments: []*appsv1.Deployment{
					{ObjectMeta: testMeta("deploy-uid", testNamespace, "api")},
				},
			},
			want: []string{
				"Pod/team-a/api-abc",
				"ReplicaSet/team-a/api-123",
			},
		},
		{
			name: "explicit non-controller owner leaves pod bare",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "loose", "", testOwnerReference(KindReplicaSet, "api-123", "rs-uid", &notController)),
				},
			},
			want:     []string{"Pod/team-a/loose"},
			wantBare: true,
		},
		{
			name: "single unspecified owner is accepted for synthetic objects",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "api-abc", "", testOwnerReference(KindReplicaSet, "api-123", "rs-uid", nil)),
				},
			},
			want: []string{
				"Pod/team-a/api-abc",
				"ReplicaSet/team-a/api-123",
			},
		},
		{
			name: "controller reference wins over other owners",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "api-abc", "",
						testOwnerReference(KindStatefulSet, "unrelated", "sts-uid", &notController),
						testOwnerReference(KindReplicaSet, "api-123", "rs-uid", &controller),
					),
				},
				ReplicaSets: []*appsv1.ReplicaSet{
					testReplicaSet("rs-uid", testNamespace, "api-123"),
				},
			},
			want: []string{
				"Pod/team-a/api-abc",
				"ReplicaSet/team-a/api-123",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			graph := NewGraph(test.input)
			if len(graph.Pods) != 1 {
				t.Fatalf("len(Pods) = %d, want 1", len(graph.Pods))
			}
			pod := graph.Pods[0]
			if got := chainStrings(pod.OwnerChain); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("owner chain = %v, want %v", got, test.want)
			}
			if pod.Bare != test.wantBare {
				t.Fatalf("Bare = %v, want %v", pod.Bare, test.wantBare)
			}
			if got := chainStrings(pod.Owners()); !reflect.DeepEqual(got, test.want[1:]) {
				t.Fatalf("Owners() = %v, want %v", got, test.want[1:])
			}
		})
	}
}

func TestBarePods(t *testing.T) {
	managed := testPod("managed-uid", testNamespace, "api-abc", "node-a", testController(KindReplicaSet, "api-123", "rs-uid"))
	bareB := testPod("bare-b-uid", "team-b", "loose-b", "")
	bareA := testPod("bare-a-uid", testNamespace, "loose-a", "")

	graph := NewGraph(Input{
		Pods: []*corev1.Pod{managed, bareB, bareA},
		ReplicaSets: []*appsv1.ReplicaSet{
			testReplicaSet("rs-uid", testNamespace, "api-123"),
		},
	})

	var got []string
	for _, pod := range graph.BarePods {
		got = append(got, pod.Namespace+"/"+pod.Name)
		if !pod.Bare {
			t.Errorf("pod %s in BarePods has Bare=false", pod.NamespacedName())
		}
	}
	want := []string{"team-a/loose-a", "team-b/loose-b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BarePods = %v, want %v", got, want)
	}
	if managedPod, ok := graph.Pod(testNamespace, "api-abc"); !ok || managedPod.Bare {
		t.Fatalf("managed pod = %#v, want Bare=false", managedPod)
	}
}

func TestPodNodes(t *testing.T) {
	node := &corev1.Node{ObjectMeta: testMeta("node-uid", "", "node-a")}
	tests := []struct {
		name     string
		nodeName string
		nodes    []*corev1.Node
		want     *ResourceRef
	}{
		{
			name:     "scheduled on a known node",
			nodeName: "node-a",
			nodes:    []*corev1.Node{node},
			want:     &ResourceRef{Kind: KindNode, Name: "node-a", UID: "node-uid"},
		},
		{
			name:     "scheduled on a node missing from the snapshot",
			nodeName: "node-b",
			want:     &ResourceRef{Kind: KindNode, Name: "node-b"},
		},
		{
			name:     "unscheduled",
			nodeName: "",
			want:     nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pod := testPod("pod-uid", testNamespace, "api-abc", test.nodeName)
			graph := NewGraph(Input{
				Nodes: test.nodes,
				Pods:  []*corev1.Pod{pod},
			})
			got, ok := graph.NodeForPod(testNamespace, "api-abc")
			if test.want == nil {
				if ok {
					t.Fatalf("NodeForPod = %#v, want no node", got)
				}
				return
			}
			if !ok {
				t.Fatal("NodeForPod returned no node")
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("NodeForPod = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestRolloutRevisions(t *testing.T) {
	const (
		oldRevision = "rev-old"
		newRevision = "rev-new"
	)

	deployment := func(annotation string) *appsv1.Deployment {
		meta := testMeta("deploy-uid", testNamespace, "api")
		if annotation != "" {
			meta.Annotations = map[string]string{deploymentRevisionAnnotation: annotation}
		}
		return &appsv1.Deployment{ObjectMeta: meta}
	}
	replicaSet := func(uid, name, revision string) *appsv1.ReplicaSet {
		meta := testMeta(uid, testNamespace, name, testController(KindDeployment, "api", "deploy-uid"))
		if revision != "" {
			meta.Annotations = map[string]string{deploymentRevisionAnnotation: revision}
		}
		return &appsv1.ReplicaSet{ObjectMeta: meta}
	}
	deploymentPod := func(uid, name, rsName, rsUID string) *corev1.Pod {
		return testPod(uid, testNamespace, name, "", testController(KindReplicaSet, rsName, rsUID))
	}

	statefulSet := func(updateRevision, currentRevision string) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			ObjectMeta: testMeta("sts-uid", testNamespace, "db"),
			Status: appsv1.StatefulSetStatus{
				UpdateRevision:  updateRevision,
				CurrentRevision: currentRevision,
			},
		}
	}
	statefulSetPod := func(uid, name, revision string) *corev1.Pod {
		pod := testPod(uid, testNamespace, name, "", testController(KindStatefulSet, "db", "sts-uid"))
		pod.Labels = map[string]string{appsv1.StatefulSetRevisionLabel: revision}
		return pod
	}

	daemonSet := &appsv1.DaemonSet{ObjectMeta: testMeta("ds-uid", testNamespace, "agent")}
	daemonSetPod := func(uid, name, revision string, createdAt time.Time) *corev1.Pod {
		pod := testPod(uid, testNamespace, name, "", testController(KindDaemonSet, "agent", "ds-uid"))
		pod.Labels = map[string]string{appsv1.ControllerRevisionHashLabelKey: revision}
		pod.CreationTimestamp = metav1.NewTime(createdAt)
		return pod
	}
	epoch := time.Unix(1_700_000_000, 0).UTC()
	oldDaemonPod := daemonSetPod("old-pod-uid", "agent-old", oldRevision, epoch)
	newDaemonPod := daemonSetPod("new-pod-uid", "agent-new", newRevision, epoch.Add(time.Minute))

	tests := []struct {
		name         string
		input        Input
		podName      string
		wantRevision string
		wantCurrent  string
		wantNew      bool
	}{
		{
			name: "deployment new revision",
			input: Input{
				Pods:        []*corev1.Pod{deploymentPod("pod-uid", "api-new", "api-new-rs", "rs-new-uid")},
				Deployments: []*appsv1.Deployment{deployment("7")},
				ReplicaSets: []*appsv1.ReplicaSet{replicaSet("rs-new-uid", "api-new-rs", "7")},
			},
			podName:      "api-new",
			wantRevision: "7",
			wantCurrent:  "7",
			wantNew:      true,
		},
		{
			name: "deployment old revision",
			input: Input{
				Pods:        []*corev1.Pod{deploymentPod("pod-uid", "api-old", "api-old-rs", "rs-old-uid")},
				Deployments: []*appsv1.Deployment{deployment("8")},
				ReplicaSets: []*appsv1.ReplicaSet{replicaSet("rs-old-uid", "api-old-rs", "7")},
			},
			podName:      "api-old",
			wantRevision: "7",
			wantCurrent:  "8",
			wantNew:      false,
		},
		{
			name: "deployment current revision falls back to highest replica set revision",
			input: Input{
				Pods:        []*corev1.Pod{deploymentPod("pod-uid", "api-new", "api-new-rs", "rs-new-uid")},
				Deployments: []*appsv1.Deployment{deployment("")},
				ReplicaSets: []*appsv1.ReplicaSet{
					replicaSet("rs-old-uid", "api-old-rs", "2"),
					replicaSet("rs-new-uid", "api-new-rs", "10"),
				},
			},
			podName:      "api-new",
			wantRevision: "10",
			wantCurrent:  "10",
			wantNew:      true,
		},
		{
			name: "stateful set update revision",
			input: Input{
				Pods:         []*corev1.Pod{statefulSetPod("pod-uid", "db-0", newRevision)},
				StatefulSets: []*appsv1.StatefulSet{statefulSet(newRevision, oldRevision)},
			},
			podName:      "db-0",
			wantRevision: newRevision,
			wantCurrent:  newRevision,
			wantNew:      true,
		},
		{
			name: "stateful set current revision fallback",
			input: Input{
				Pods:         []*corev1.Pod{statefulSetPod("pod-uid", "db-0", oldRevision)},
				StatefulSets: []*appsv1.StatefulSet{statefulSet("", oldRevision)},
			},
			podName:      "db-0",
			wantRevision: oldRevision,
			wantCurrent:  oldRevision,
			wantNew:      true,
		},
		{
			name: "stateful set old revision during rollout",
			input: Input{
				Pods:         []*corev1.Pod{statefulSetPod("pod-uid", "db-0", oldRevision)},
				StatefulSets: []*appsv1.StatefulSet{statefulSet(newRevision, oldRevision)},
			},
			podName:      "db-0",
			wantRevision: oldRevision,
			wantCurrent:  newRevision,
			wantNew:      false,
		},
		{
			name: "daemon set old pod",
			input: Input{
				Pods:       []*corev1.Pod{oldDaemonPod, newDaemonPod},
				DaemonSets: []*appsv1.DaemonSet{daemonSet},
			},
			podName:      "agent-old",
			wantRevision: oldRevision,
			wantCurrent:  newRevision,
			wantNew:      false,
		},
		{
			name: "daemon set new pod",
			input: Input{
				Pods:       []*corev1.Pod{oldDaemonPod, newDaemonPod},
				DaemonSets: []*appsv1.DaemonSet{daemonSet},
			},
			podName:      "agent-new",
			wantRevision: newRevision,
			wantCurrent:  newRevision,
			wantNew:      true,
		},
		{
			name: "job has no rollout revision",
			input: Input{
				Pods: []*corev1.Pod{
					testPod("pod-uid", testNamespace, "backup-abc", "", testController(KindJob, "backup-123", "job-uid")),
				},
				Jobs: []*batchv1.Job{
					{ObjectMeta: testMeta("job-uid", testNamespace, "backup-123", testController(KindCronJob, "backup", "cron-uid"))},
				},
				CronJobs: []*batchv1.CronJob{
					{ObjectMeta: testMeta("cron-uid", testNamespace, "backup")},
				},
			},
			podName:      "backup-abc",
			wantRevision: "",
			wantCurrent:  "",
			wantNew:      false,
		},
		{
			name: "bare pod has no rollout revision",
			input: Input{
				Pods: []*corev1.Pod{
					func() *corev1.Pod {
						pod := testPod("pod-uid", testNamespace, "loose", "")
						pod.Labels = map[string]string{appsv1.ControllerRevisionHashLabelKey: "unowned"}
						return pod
					}(),
				},
			},
			podName:      "loose",
			wantRevision: "",
			wantCurrent:  "",
			wantNew:      false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			graph := NewGraph(test.input)
			pod, ok := graph.Pod(testNamespace, test.podName)
			if !ok {
				t.Fatalf("Pod(%q) not found", test.podName)
			}
			if pod.RolloutRevision != test.wantRevision {
				t.Errorf("RolloutRevision = %q, want %q", pod.RolloutRevision, test.wantRevision)
			}
			if pod.CurrentRevision != test.wantCurrent {
				t.Errorf("CurrentRevision = %q, want %q", pod.CurrentRevision, test.wantCurrent)
			}
			if pod.IsNewRevision != test.wantNew {
				t.Errorf("IsNewRevision = %v, want %v", pod.IsNewRevision, test.wantNew)
			}
		})
	}
}

func TestGraphQueriesAndOrdering(t *testing.T) {
	pods := []*corev1.Pod{
		testPod("uid-b", "team-b", "pod-b", "node-b"),
		testPod("uid-a", testNamespace, "pod-a", "node-a"),
		testPod("uid-c", testNamespace, "pod-c", ""),
	}
	graph := NewGraph(Input{
		Pods: pods,
		Nodes: []*corev1.Node{
			{ObjectMeta: testMeta("node-a-uid", "", "node-a")},
			{ObjectMeta: testMeta("node-b-uid", "", "node-b")},
		},
	})

	var gotOrder []string
	for _, pod := range graph.Pods {
		gotOrder = append(gotOrder, pod.Namespace+"/"+pod.Name)
	}
	wantOrder := []string{"team-a/pod-a", "team-a/pod-c", "team-b/pod-b"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("pod order = %v, want %v", gotOrder, wantOrder)
	}
	// NewGraph must not sort the caller's slice.
	if pods[0].Name != "pod-b" {
		t.Fatalf("input pod order changed: first pod is %q", pods[0].Name)
	}

	pod, ok := graph.PodByUID("uid-a")
	if !ok || pod.Name != "pod-a" {
		t.Fatalf("PodByUID(uid-a) = %#v, %v", pod, ok)
	}
	if _, ok := graph.PodByUID(""); ok {
		t.Fatal("PodByUID(empty) succeeded")
	}
	if _, ok := graph.OwnerChain(testNamespace, "missing"); ok {
		t.Fatal("OwnerChain(missing) succeeded")
	}

	chain, ok := graph.OwnerChain(testNamespace, "pod-a")
	if !ok || len(chain) != 1 {
		t.Fatalf("OwnerChain(pod-a) = %v, %v", chain, ok)
	}
	chain[0].Name = "mutated"
	if graph.Pods[0].Name != "pod-a" {
		t.Fatal("OwnerChain returned an alias of graph state")
	}

	node, ok := graph.NodeForPod(testNamespace, "pod-a")
	if !ok || node.Name != "node-a" || node.UID != "node-a-uid" {
		t.Fatalf("NodeForPod(pod-a) = %#v, %v", node, ok)
	}
	node.Name = "mutated"
	if graph.Pods[0].Node.Name != "node-a" {
		t.Fatal("NodeForPod returned an alias of graph state")
	}
}
