package render

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ab2525/kubetorio/bridge/internal/layout"
	"github.com/ab2525/kubetorio/bridge/internal/model"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var updateGolden = flag.Bool("update", false, "update golden files")

const (
	testNamespace = "demo"
	testNodeA     = "node-a"
	testNodeB     = "node-b"
)

func TestGoldenWorld(t *testing.T) {
	input := testInput(t)
	world, err := Build(input)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	assertGolden(t, "world.golden.json", world)

	if world.Ctx != "kind-dev" {
		t.Fatalf("ctx = %q, want kind-dev", world.Ctx)
	}
	if world.Label != "Kind Dev" {
		t.Fatalf("surface label = %q, want Kind Dev", world.Label)
	}
	if len(world.Zones) != 2 {
		t.Fatalf("zones = %d, want 2", len(world.Zones))
	}
	if len(world.Entities) == 0 {
		t.Fatal("world has no entities")
	}

	// Keys are the stable <kind>/<uid> identity from spec 6.2.
	wantKeys := []string{
		"cronjob/cron-uid",
		"daemonset/ds-uid",
		"deployment/dep-uid",
		"job/job-uid",
		"node/node-a-uid",
		"node/node-b-uid",
		"pod/pod-a",
		"pod/pod-b",
		"pod/pod-db-0",
		"pod/pod-job-0",
		"pod/pod-loose",
		"statefulset/sts-uid",
	}
	keys := make([]string, 0, len(world.Entities))
	for _, entity := range world.Entities {
		keys = append(keys, entity.Key)
	}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Fatalf("entity keys =\n%v\nwant\n%v", keys, wantKeys)
	}

	// Every namespace district has a label and a tint; the mod turns those
	// into both the nameplate and the map tag.
	for _, zone := range world.Zones {
		if zone.Kind != "namespace" || zone.Label == "" {
			t.Fatalf("zone = %+v, want namespace with label", zone)
		}
		if zone.Tint.A != 1 || zone.Tint.R == 0 && zone.Tint.G == 0 && zone.Tint.B == 0 {
			t.Fatalf("zone tint = %+v, want opaque name-derived colour", zone.Tint)
		}
	}

	// The CronJob is a header with a clock badge.
	cron := findEntity(t, world, "cronjob/cron-uid")
	if cron.Proto != ProtoCronJobHeader || !contains(cron.Badges, "clock") {
		t.Fatalf("cronjob = %+v, want %s with clock badge", cron, ProtoCronJobHeader)
	}
	if !strings.Contains(cron.Label, "0 * * * *") {
		t.Fatalf("cronjob label = %q, want schedule", cron.Label)
	}

	// The completed Job is a one-shot machine that went dark.
	job := findEntity(t, world, "job/job-uid")
	if job.Proto != ProtoJob || job.Status != "succeeded" {
		t.Fatalf("job = %+v, want %s succeeded", job, ProtoJob)
	}

	// Header labels carry the bridge-formatted desired/ready/updated counts.
	deployment := findEntity(t, world, "deployment/dep-uid")
	if deployment.Label != "Deployment/web desired=2 ready=1 updated=2" {
		t.Fatalf("deployment label = %q", deployment.Label)
	}

	// CPU request selects the assembler tier; multi-container pods carry a
	// count badge. All text is already formatted.
	podA := findEntity(t, world, "pod/pod-a")
	if podA.Proto != ProtoPodTier1 {
		t.Fatalf("pod-a proto = %q, want %s", podA.Proto, ProtoPodTier1)
	}
	if len(podA.Badges) != 0 {
		t.Fatalf("pod-a badges = %v, want none", podA.Badges)
	}
	podB := findEntity(t, world, "pod/pod-b")
	if podB.Proto != ProtoPodTier2 || !contains(podB.Badges, "containers-2") {
		t.Fatalf("pod-b = %+v, want tier 2 and container badge", podB)
	}
	podDB := findEntity(t, world, "pod/pod-db-0")
	if podDB.Proto != ProtoPodTier3 || !contains(podDB.Badges, "containers-3") {
		t.Fatalf("pod-db-0 = %+v, want tier 3 and container badge", podDB)
	}
	if podA.Label != "Pod/web-0 @ node-a" {
		t.Fatalf("pod label = %q, want node in label", podA.Label)
	}

	// Loose pods are drawn but have no synthetic LoosePods header.
	if _, ok := entityByKey(world, "loosepods/demo.loose-pods"); ok {
		t.Fatal("loose pods synthetic workload must not get a header")
	}
	loose := findEntity(t, world, "pod/pod-loose")
	if loose.Tags["node"] != testNodeB {
		t.Fatalf("loose pod tags = %v, want node", loose.Tags)
	}
}

func TestGoldenEmptyWorld(t *testing.T) {
	world, err := Build(Input{Ctx: "empty", SurfaceLabel: "Empty"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	assertGolden(t, "empty.golden.json", world)
}

func TestNamespaceSeenFlags(t *testing.T) {
	tests := []struct {
		name string
		seen bool
		want string
	}{
		{name: "namespace object seen", seen: true, want: layout.ZoneFlagNamespaceSeen},
		{name: "district auto-created by pod", seen: false, want: layout.ZoneFlagNamespaceUnseen},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := testInput(t)
			input.Layout.Districts[0].NamespaceSeen = test.seen
			world, err := Build(input)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			zone := world.Zones[0]
			if zone.ID != "namespace/ns-demo-uid" {
				t.Fatalf("zone id = %q", zone.ID)
			}
			if !contains(zone.Flags, test.want) {
				t.Fatalf("zone flags = %v, want %q", zone.Flags, test.want)
			}
		})
	}
}

func TestTintIsDeterministicAndNameBased(t *testing.T) {
	first := tintFor("team-a")
	if first != tintFor("team-a") {
		t.Fatalf("tint is not deterministic: %+v", first)
	}
	if first == tintFor("team-b") {
		t.Fatalf("different names share tint %+v", first)
	}
	if first.A != 1 {
		t.Fatalf("alpha = %v, want 1", first.A)
	}
}

func TestPodTierUsesEffectiveCPURequest(t *testing.T) {
	tests := []struct {
		name string
		pod  *corev1.Pod
		want int
	}{
		{name: "no request", pod: &corev1.Pod{}, want: 1},
		{name: "fractional core rounds up", pod: podWithRequests("1m", nil), want: 1},
		{name: "one core", pod: podWithRequests("1", nil), want: 1},
		{name: "over one core", pod: podWithRequests("1001m", nil), want: 2},
		{name: "two cores", pod: podWithRequests("2", nil), want: 2},
		{name: "over two cores", pod: podWithRequests("2001m", nil), want: 3},
		{name: "multiple containers sum", pod: podWithRequests("600m", []string{"600m"}), want: 2},
		{name: "init container can dominate", pod: podWithInit("3", "1"), want: 3},
		{name: "init below app sum", pod: podWithInit("1", "2"), want: 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := podTier(test.pod); got != test.want {
				t.Fatalf("tier = %d, want %d", got, test.want)
			}
		})
	}
}

func TestJobAndCronJobStates(t *testing.T) {
	workQueue := job("job-wq", testNamespace, "worker", 1, 3, 0, 5, false)
	workQueue.Spec.Completions = nil
	suspended := cronJob("cron-paused", testNamespace, "nightly", "0 0 * * *", true)
	index := newModelIndex(model.Input{
		Jobs:     []*batchv1.Job{workQueue},
		CronJobs: []*batchv1.CronJob{suspended},
	})

	jobData := index.workloads[workloadKey{testNamespace, model.KindJob, "worker"}]
	if jobData.label != "Job/worker succeeded=3" {
		t.Fatalf("work-queue job label = %q", jobData.label)
	}
	if _, exists := jobData.tags["completions"]; exists {
		t.Fatalf("work-queue job tags = %v, must not invent a fixed completion target", jobData.tags)
	}

	cronData := index.workloads[workloadKey{testNamespace, model.KindCronJob, "nightly"}]
	if cronData.status != "suspended" {
		t.Fatalf("suspended cronjob status = %q", cronData.status)
	}
	if !reflect.DeepEqual(cronData.badges, []string{"clock"}) {
		t.Fatalf("suspended cronjob badges = %v, want only the clock", cronData.badges)
	}
}

func TestWorldOpsAndEmptyWorld(t *testing.T) {
	world, err := Build(Input{Ctx: "empty"})
	if err != nil {
		t.Fatalf("Build empty: %v", err)
	}
	if world.Label != "empty" {
		t.Fatalf("default surface label = %q, want ctx", world.Label)
	}
	ops := world.Ops()
	if len(ops) != 1 {
		t.Fatalf("ops = %d, want surface only", len(ops))
	}
	surface, ok := ops[0].(protocol.SurfaceEnsure)
	if !ok || surface.Ctx != "empty" || surface.Label != "empty" {
		t.Fatalf("first op = %#v, want surface.ensure", ops[0])
	}

	full, err := Build(testInput(t))
	if err != nil {
		t.Fatalf("Build full: %v", err)
	}
	ops = full.Ops()
	wantOps := 1 + len(full.Zones) + len(full.Entities)
	if len(ops) != wantOps {
		t.Fatalf("ops = %d, want %d", len(ops), wantOps)
	}
	if _, ok := ops[1].(protocol.ZoneUpsert); !ok {
		t.Fatalf("op 1 = %T, want zone.upsert", ops[1])
	}
	if _, ok := ops[len(ops)-1].(protocol.EntUpsert); !ok {
		t.Fatalf("last op = %T, want ent.upsert", ops[len(ops)-1])
	}
}

func TestBuildRejectsDuplicateIdentity(t *testing.T) {
	input := testInput(t)
	// Two namespaces with the same name and no UID would produce the same
	// synthetic key. An empty UID forces the fallback path.
	input.Model.Namespaces = nil
	input.Layout.Districts = append(input.Layout.Districts, input.Layout.Districts[0])
	if _, err := Build(input); err == nil || !strings.Contains(err.Error(), "duplicate zone id") {
		t.Fatalf("duplicate zone error = %v", err)
	}
}

func testInput(t *testing.T) Input {
	t.Helper()

	engine, err := layout.New(layout.DefaultConfig())
	if err != nil {
		t.Fatalf("layout.New: %v", err)
	}
	mustNamespace(t, engine, testNamespace, 10)
	mustNamespace(t, engine, "kube-system", 2)
	for _, node := range []layout.NodeSpec{
		{Name: testNodeA, Pool: "workers"},
		{Name: testNodeB, Pool: "workers"},
	} {
		if _, err := engine.EnsureNode(node); err != nil {
			t.Fatalf("EnsureNode: %v", err)
		}
	}

	workloads := []layout.WorkloadSpec{
		{Namespace: testNamespace, Kind: model.KindDeployment, Name: "web", UID: "dep-uid"},
		{Namespace: testNamespace, Kind: model.KindStatefulSet, Name: "db", UID: "sts-uid"},
		{Namespace: testNamespace, Kind: model.KindDaemonSet, Name: "agent", UID: "ds-uid"},
		{Namespace: testNamespace, Kind: model.KindJob, Name: "migrate", UID: "job-uid"},
		{Namespace: testNamespace, Kind: model.KindCronJob, Name: "backup", UID: "cron-uid"},
	}
	for _, workload := range workloads {
		if err := engine.EnsureWorkload(workload); err != nil {
			t.Fatalf("EnsureWorkload(%s): %v", workload.Name, err)
		}
	}

	pods := []layout.PodSpec{
		{Namespace: testNamespace, Name: "web-0", UID: "pod-a", Node: testNodeA,
			Workload: layout.WorkloadRef{Namespace: testNamespace, Kind: model.KindDeployment, Name: "web", UID: "dep-uid"}},
		{Namespace: testNamespace, Name: "web-1", UID: "pod-b", Node: testNodeB,
			Workload: layout.WorkloadRef{Namespace: testNamespace, Kind: model.KindDeployment, Name: "web", UID: "dep-uid"}},
		{Namespace: testNamespace, Name: "db-0", UID: "pod-db-0", Node: testNodeA,
			Workload: layout.WorkloadRef{Namespace: testNamespace, Kind: model.KindStatefulSet, Name: "db", UID: "sts-uid"}},
		{Namespace: testNamespace, Name: "migrate-0", UID: "pod-job-0", Node: testNodeA,
			Workload: layout.WorkloadRef{Namespace: testNamespace, Kind: model.KindJob, Name: "migrate", UID: "job-uid"}},
		{Namespace: testNamespace, Name: "loose", UID: "pod-loose", Node: testNodeB},
	}
	for _, pod := range pods {
		if _, err := engine.PlacePod(pod); err != nil {
			t.Fatalf("PlacePod(%s): %v", pod.Name, err)
		}
	}

	return Input{
		Ctx:          "kind-dev",
		SurfaceLabel: "Kind Dev",
		Model: model.Input{
			Namespaces: []*corev1.Namespace{
				namespace("ns-demo-uid", testNamespace),
				namespace("ns-system-uid", "kube-system"),
			},
			Nodes: []*corev1.Node{
				node("node-a-uid", testNodeA),
				node("node-b-uid", testNodeB),
			},
			Deployments: []*appsv1.Deployment{
				deployment("dep-uid", testNamespace, "web", 2, 1, 2),
			},
			StatefulSets: []*appsv1.StatefulSet{
				statefulSet("sts-uid", testNamespace, "db", 3, 3, 3),
			},
			DaemonSets: []*appsv1.DaemonSet{
				daemonSet("ds-uid", testNamespace, "agent", 2, 2, 2),
			},
			Jobs: []*batchv1.Job{
				job("job-uid", testNamespace, "migrate", 1, 1, 0, 0, true),
			},
			CronJobs: []*batchv1.CronJob{
				cronJob("cron-uid", testNamespace, "backup", "0 * * * *", false),
			},
			Pods: []*corev1.Pod{
				pod("pod-a", testNamespace, "web-0", testNodeA, "250m", nil, nil, corev1.PodRunning),
				pod("pod-b", testNamespace, "web-1", testNodeB, "1500m", []string{"100m"}, nil, corev1.PodRunning),
				pod("pod-db-0", testNamespace, "db-0", testNodeA, "2500m", []string{"100m", "100m"}, nil, corev1.PodRunning),
				pod("pod-job-0", testNamespace, "migrate-0", testNodeA, "100m", nil, nil, corev1.PodSucceeded),
				pod("pod-loose", testNamespace, "loose", testNodeB, "500m", nil, nil, corev1.PodPending),
			},
		},
		Layout: engine.Snapshot(),
	}
}

func mustNamespace(t *testing.T, engine *layout.Engine, name string, objects int) {
	t.Helper()
	if err := engine.EnsureNamespace(layout.NamespaceSpec{Name: name, ObjectCount: objects}); err != nil {
		t.Fatalf("EnsureNamespace(%s): %v", name, err)
	}
}

func namespace(uid, name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Name: name}}
}

func node(uid, name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Name: name}}
}

func deployment(uid, namespace, name string, desired, ready, updated int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Namespace: namespace, Name: name},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: ready, UpdatedReplicas: updated},
	}
}

func statefulSet(uid, namespace, name string, desired, ready, updated int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Namespace: namespace, Name: name},
		Spec:       appsv1.StatefulSetSpec{Replicas: &desired},
		Status:     appsv1.StatefulSetStatus{ReadyReplicas: ready, UpdatedReplicas: updated},
	}
}

func daemonSet(uid, namespace, name string, desired, ready, updated int32) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Namespace: namespace, Name: name},
		Status: appsv1.DaemonSetStatus{
			DesiredNumberScheduled: desired,
			NumberReady:            ready,
			UpdatedNumberScheduled: updated,
		},
	}
}

func job(uid, namespace, name string, completions, succeeded, failed, active int32, complete bool) *batchv1.Job {
	j := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Namespace: namespace, Name: name},
		Spec:       batchv1.JobSpec{Completions: &completions},
		Status: batchv1.JobStatus{
			Succeeded: succeeded,
			Failed:    failed,
			Active:    active,
		},
	}
	if complete {
		j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	}
	return j
}

func cronJob(uid, namespace, name, schedule string, suspend bool) *batchv1.CronJob {
	return &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Namespace: namespace, Name: name},
		Spec:       batchv1.CronJobSpec{Schedule: schedule, Suspend: &suspend},
	}
}

func pod(uid, namespace, name, nodeName, cpu string, extraCPU []string, initCPU []string, phase corev1.PodPhase) *corev1.Pod {
	containers := []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse(cpu),
	}}}}
	for _, extra := range extraCPU {
		containers = append(containers, corev1.Container{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse(extra),
		}}})
	}
	initContainers := make([]corev1.Container, 0, len(initCPU))
	for _, request := range initCPU {
		initContainers = append(initContainers, corev1.Container{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse(request),
		}}})
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID(uid), Namespace: namespace, Name: name},
		Spec: corev1.PodSpec{
			NodeName:       nodeName,
			Containers:     containers,
			InitContainers: initContainers,
		},
		Status: corev1.PodStatus{Phase: phase},
	}
}

func podWithRequests(cpu string, extra []string) *corev1.Pod {
	return pod("p", "ns", "p", "", cpu, extra, nil, corev1.PodRunning)
}

func podWithInit(initRequest, appRequest string) *corev1.Pod {
	return pod("p", "ns", "p", "", appRequest, nil, []string{initRequest}, corev1.PodRunning)
}

func findEntity(t *testing.T, world World, key string) protocol.EntUpsert {
	t.Helper()
	entity, ok := entityByKey(world, key)
	if !ok {
		t.Fatalf("entity %q not found in %d entities", key, len(world.Entities))
	}
	return entity
}

func entityByKey(world World, key string) (protocol.EntUpsert, bool) {
	for _, entity := range world.Entities {
		if entity.Key == key {
			return entity, true
		}
	}
	return protocol.EntUpsert{}, false
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func assertGolden(t *testing.T, name string, world World) {
	t.Helper()
	raw, err := json.MarshalIndent(world, "", "  ")
	if err != nil {
		t.Fatalf("marshal world: %v", err)
	}
	raw = append(raw, '\n')

	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir golden dir: %v", err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run go test -run TestGoldenWorld -update)", path, err)
	}
	if string(raw) != string(want) {
		t.Fatalf("golden mismatch for %s\n--- got ---\n%s\n--- want ---\n%s", name, raw, want)
	}
}
