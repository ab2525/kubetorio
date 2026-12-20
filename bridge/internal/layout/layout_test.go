package layout

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func testEngine(t *testing.T, mutate func(*Config)) *Engine {
	t.Helper()
	cfg := DefaultConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	engine, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func mustNamespace(t *testing.T, e *Engine, name string, objects int) {
	t.Helper()
	if err := e.EnsureNamespace(NamespaceSpec{Name: name, ObjectCount: objects}); err != nil {
		t.Fatal(err)
	}
}

func mustWorkload(t *testing.T, e *Engine, namespace, kind, name string) {
	t.Helper()
	if err := e.EnsureWorkload(WorkloadSpec{Namespace: namespace, Kind: kind, Name: name}); err != nil {
		t.Fatal(err)
	}
}

func mustPod(t *testing.T, e *Engine, namespace, workloadKind, workloadName, name string) PodPlacement {
	t.Helper()
	placement, err := e.PlacePod(PodSpec{
		Namespace: namespace,
		Name:      name,
		Workload:  WorkloadRef{Namespace: namespace, Kind: workloadKind, Name: workloadName},
	})
	if err != nil {
		t.Fatal(err)
	}
	return placement
}

func TestWorkedExampleSDistrictHolds72Pods(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "demo", 0)
	mustWorkload(t, e, "demo", "Deployment", "web")

	for i := 0; i < 72; i++ {
		placement := mustPod(t, e, "demo", "Deployment", "web", fmt.Sprintf("web-%03d", i))
		if !placement.Placed {
			t.Fatalf("pod %d was not placed: %s", i, placement.Reason)
		}
	}
	district, _ := e.District("demo")
	if district.Class != PlotS {
		t.Fatalf("class = %s, want S", district.Class)
	}
	if len(district.Rows) != 6 {
		t.Fatalf("rows = %d, want 6", len(district.Rows))
	}
	first, _ := e.Pod("demo", "web-000")
	thirteenth, _ := e.Pod("demo", "web-012")
	last, _ := e.Pod("demo", "web-071")
	if first.Row != 0 || first.Column != 0 {
		t.Fatalf("first slot = row %d col %d, want 0/0", first.Row, first.Column)
	}
	if thirteenth.Row != 1 || thirteenth.Column != 0 {
		t.Fatalf("13th slot = row %d col %d, want 1/0", thirteenth.Row, thirteenth.Column)
	}
	if last.Row != 5 || last.Column != 11 {
		t.Fatalf("72nd slot = row %d col %d, want 5/11", last.Row, last.Column)
	}
}

func TestWorkloadRowsAreStableAndFreedRowsReused(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "Deployment", "a")
	mustWorkload(t, e, "ns", "Deployment", "b")

	a, _ := e.District("ns")
	if got := a.Workloads[0].Rows[0]; got != 0 {
		t.Fatalf("a row = %d, want 0", got)
	}
	if got := a.Workloads[1].Rows[0]; got != 1 {
		t.Fatalf("b row = %d, want 1", got)
	}

	e.RemoveWorkload(WorkloadRef{Namespace: "ns", Kind: "Deployment", Name: "a"})
	mustWorkload(t, e, "ns", "Deployment", "c")

	d, _ := e.District("ns")
	if len(d.Workloads) != 2 {
		t.Fatalf("workloads = %d, want 2", len(d.Workloads))
	}
	for _, workload := range d.Workloads {
		switch workload.Ref.Name {
		case "b":
			if !reflect.DeepEqual(workload.Rows, []int{1}) {
				t.Fatalf("b rows = %v, want [1]", workload.Rows)
			}
		case "c":
			if !reflect.DeepEqual(workload.Rows, []int{0}) {
				t.Fatalf("c rows = %v, want [0]", workload.Rows)
			}
		default:
			t.Fatalf("unexpected workload %s", workload.Ref.Name)
		}
	}
}

func TestPodsUseLowestFreeSlotAndReuseFreedSlots(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "Deployment", "web")
	for _, name := range []string{"p0", "p1", "p2"} {
		mustPod(t, e, "ns", "Deployment", "web", name)
	}
	e.RemovePod("ns", "p1")
	before, _ := e.Pod("ns", "p2")
	placement := mustPod(t, e, "ns", "Deployment", "web", "p3")
	after, _ := e.Pod("ns", "p2")

	if placement.Row != 0 || placement.Column != 1 {
		t.Fatalf("reused slot = row %d col %d, want 0/1", placement.Row, placement.Column)
	}
	if before != after {
		t.Fatalf("unrelated pod moved: %#v -> %#v", before, after)
	}
}

func TestStatefulSetSlotsFollowOrdinal(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "StatefulSet", "db")

	for _, ordinal := range []int{2, 0, 1, 12} {
		name := fmt.Sprintf("db-%d", ordinal)
		placement, err := e.PlacePod(PodSpec{
			Namespace: "ns",
			Name:      name,
			Workload:  WorkloadRef{Namespace: "ns", Kind: "StatefulSet", Name: "db"},
		})
		if err != nil {
			t.Fatal(err)
		}
		wantRow, wantColumn := ordinal/12, ordinal%12
		if !placement.Placed || placement.Row != wantRow || placement.Column != wantColumn {
			t.Fatalf("ordinal %d -> %#v, want row %d col %d", ordinal, placement, wantRow, wantColumn)
		}
	}

	e.RemovePod("ns", "db-1")
	placement, err := e.PlacePod(PodSpec{
		Namespace: "ns",
		Name:      "db-3",
		Workload:  WorkloadRef{Namespace: "ns", Kind: "StatefulSet", Name: "db"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if placement.Row != 0 || placement.Column != 3 {
		t.Fatalf("ordinal 3 -> row %d col %d, want 0/3", placement.Row, placement.Column)
	}
}

func TestDaemonSetSlotsFollowNode(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "DaemonSet", "agent")
	for _, node := range []string{"node-a", "node-b", "node-c"} {
		if _, err := e.EnsureNode(NodeSpec{Name: node, Pool: "workers"}); err != nil {
			t.Fatal(err)
		}
	}

	for _, node := range []string{"node-c", "node-a", "node-b"} {
		placement, err := e.PlacePod(PodSpec{
			Namespace: "ns",
			Name:      "agent-" + node,
			Workload:  WorkloadRef{Namespace: "ns", Kind: "DaemonSet", Name: "agent"},
			Node:      node,
		})
		if err != nil {
			t.Fatal(err)
		}
		nodePlacement, _ := e.Node(node)
		wantRow, wantColumn := nodePlacement.YardIndex/12, nodePlacement.YardIndex%12
		if !placement.Placed || placement.Row != wantRow || placement.Column != wantColumn {
			t.Fatalf("daemon pod on %s -> %#v, want yard index %d (row %d col %d)", node, placement, nodePlacement.YardIndex, wantRow, wantColumn)
		}
	}
}

func TestLoosePodsRow(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "Deployment", "web")
	first, err := e.PlacePod(PodSpec{Namespace: "ns", Name: "loose-b"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.PlacePod(PodSpec{Namespace: "ns", Name: "loose-a"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Placed || !second.Placed {
		t.Fatal("loose pods were not placed")
	}
	if first.Row != 1 || second.Row != 1 || first.Column != 0 || second.Column != 1 {
		t.Fatalf("loose pods = %#v, %#v; want row 1 slots 0 and 1", first, second)
	}
	d, _ := e.District("ns")
	var loose *WorkloadLayout
	for i := range d.Workloads {
		if d.Workloads[i].Ref.Kind == "LoosePods" {
			loose = &d.Workloads[i]
		}
	}
	if loose == nil || len(loose.Pods) != 2 {
		t.Fatalf("loose workload = %#v", loose)
	}
}

func TestNodesGroupedByPool(t *testing.T) {
	e := testEngine(t, nil)
	for _, node := range []NodeSpec{
		{Name: "b-0", Pool: "pool-b"},
		{Name: "a-0", Pool: "pool-a"},
		{Name: "b-1", Pool: "pool-b"},
	} {
		if _, err := e.EnsureNode(node); err != nil {
			t.Fatal(err)
		}
	}
	b0, _ := e.Node("b-0")
	b1, _ := e.Node("b-1")
	a0, _ := e.Node("a-0")
	if b0.Row != 0 || b1.Row != 0 || b0.Column != 0 || b1.Column != 1 {
		t.Fatalf("pool-b slots = %#v, %#v; want row 0 columns 0,1", b0, b1)
	}
	if a0.Row != 1 || a0.Column != 0 {
		t.Fatalf("pool-a slot = %#v, want row 1 column 0", a0)
	}
}

func TestNamespaceAfterPodReclassifiesDistrict(t *testing.T) {
	e := testEngine(t, nil)
	placement, err := e.PlacePod(PodSpec{Namespace: "late", Name: "pod-0"})
	if err != nil {
		t.Fatal(err)
	}
	if !placement.Placed {
		t.Fatalf("pod not placed in auto-created district: %s", placement.Reason)
	}
	mustNamespace(t, e, "late", 100)
	district, _ := e.District("late")
	if district.Class != PlotM {
		t.Fatalf("class = %s, want M", district.Class)
	}
	pod, _ := e.Pod("late", "pod-0")
	if !pod.Placed {
		t.Fatalf("pod lost after reclassification: %#v", pod)
	}
	assertNoOverlap(t, e.Snapshot())
}

func TestPlotClassChosenAtFirstSight(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "small", 10)
	mustNamespace(t, e, "medium", 100)
	mustNamespace(t, e, "large", 1000)
	mustNamespace(t, e, "xlarge", 2000)

	for name, want := range map[string]PlotClass{
		"small":  PlotS,
		"medium": PlotM,
		"large":  PlotL,
		"xlarge": PlotXL,
	} {
		district, ok := e.District(name)
		if !ok {
			t.Fatalf("district %s missing", name)
		}
		if district.Class != want {
			t.Errorf("%s class = %s, want %s", name, district.Class, want)
		}
	}

	// Updating the observed count does not re-classify an existing district.
	mustNamespace(t, e, "small", 5000)
	district, _ := e.District("small")
	if district.Class != PlotS {
		t.Fatalf("re-classified existing district to %s", district.Class)
	}
}

func TestShelfPackingIsFirstSeenAndStable(t *testing.T) {
	e := testEngine(t, nil)
	for _, name := range []string{"a", "b", "c"} {
		mustNamespace(t, e, name, 0)
	}
	a, _ := e.District("a")
	b, _ := e.District("b")
	c, _ := e.District("c")
	if a.Rect.Y != b.Rect.Y || b.Rect.Y != c.Rect.Y {
		t.Fatalf("expected one shelf, got y=%d/%d/%d", a.Rect.Y, b.Rect.Y, c.Rect.Y)
	}
	if !(a.Rect.X < b.Rect.X && b.Rect.X < c.Rect.X) {
		t.Fatalf("shelf order x=%d/%d/%d", a.Rect.X, b.Rect.X, c.Rect.X)
	}
	street := e.Config().StreetChunks * e.Config().ChunkTiles
	if b.Rect.X != a.Rect.Right()+street || c.Rect.X != b.Rect.Right()+street {
		t.Fatalf("plots do not have one street between them: %v %v %v", a.Rect, b.Rect, c.Rect)
	}

	e.RemoveNamespace("b")
	mustNamespace(t, e, "d", 0)
	aAfter, _ := e.District("a")
	cAfter, _ := e.District("c")
	d, _ := e.District("d")
	if aAfter.Rect != a.Rect || cAfter.Rect != c.Rect {
		t.Fatalf("existing plots moved: %v/%v -> %v/%v", a.Rect, c.Rect, aAfter.Rect, cAfter.Rect)
	}
	if d.Rect.X <= c.Rect.X {
		t.Fatalf("new plot %v did not append after %v", d.Rect, c.Rect)
	}
}

func TestOverflowReindexesStatefulSetOrdinals(t *testing.T) {
	e := testEngine(t, nil)
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "StatefulSet", "db")
	order := []int{20, 0, 12, 5, 19, 1, 13, 6, 18, 2, 14, 7, 17, 3, 15, 8, 16, 4, 11, 9, 10}
	for _, ordinal := range order {
		_, err := e.PlacePod(PodSpec{
			Namespace: "ns",
			Name:      fmt.Sprintf("db-%d", ordinal),
			Workload:  WorkloadRef{Namespace: "ns", Kind: "StatefulSet", Name: "db"},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	mustWorkload(t, e, "ns", "Deployment", "web")
	for i := 0; i < 49; i++ {
		mustPod(t, e, "ns", "Deployment", "web", fmt.Sprintf("web-%02d", i))
	}
	district, _ := e.District("ns")
	if district.Class != PlotM {
		t.Fatalf("class = %s, want M", district.Class)
	}
	for _, ordinal := range []int{0, 12, 20} {
		pod, _ := e.Pod("ns", fmt.Sprintf("db-%d", ordinal))
		if !pod.Placed || pod.Row != 0 || pod.Column != ordinal {
			t.Errorf("ordinal %d after migration = %#v, want row 0 col %d", ordinal, pod, ordinal)
		}
	}
	assertNoOverlap(t, e.Snapshot())
}

func TestOverflowMigrationLoggedAnnouncedAndRateLimited(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	var mu sync.Mutex
	var logs []string
	var announcements []Event
	logger := testLogger{mu: &mu, lines: &logs}

	cfg := DefaultConfig()
	e, err := New(cfg,
		WithClock(func() time.Time { return now }),
		WithLogger(logger),
		WithAnnouncer(func(event Event) {
			mu.Lock()
			defer mu.Unlock()
			announcements = append(announcements, event)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	mustNamespace(t, e, "ns", 0)
	mustWorkload(t, e, "ns", "Deployment", "web")

	// S holds 72 pods; the 73rd triggers the first migration.
	for i := 0; i < 72; i++ {
		mustPod(t, e, "ns", "Deployment", "web", fmt.Sprintf("web-%03d", i))
	}
	first := mustPod(t, e, "ns", "Deployment", "web", "web-072")
	if !first.Placed {
		t.Fatalf("first overflowing pod not placed: %s", first.Reason)
	}
	district, _ := e.District("ns")
	if district.Class != PlotM {
		t.Fatalf("class after first overflow = %s, want M", district.Class)
	}
	if len(announcements) != 1 || announcements[0].From != PlotS || announcements[0].To != PlotM {
		t.Fatalf("announcements = %#v", announcements)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "namespace=ns") {
		t.Fatalf("logs = %#v", logs)
	}

	// Fill M (448 slots) and overflow again inside the 10-minute window.
	for i := 73; i < 448; i++ {
		mustPod(t, e, "ns", "Deployment", "web", fmt.Sprintf("web-%03d", i))
	}
	blocked := mustPod(t, e, "ns", "Deployment", "web", "web-448")
	if blocked.Placed {
		t.Fatal("second overflow should be deferred by the rate limit")
	}
	district, _ = e.District("ns")
	if district.Class != PlotM {
		t.Fatalf("class changed inside cooldown: %s", district.Class)
	}
	if district.Pending == nil || district.Pending.RetryAt.IsZero() {
		t.Fatalf("pending overflow = %#v", district.Pending)
	}
	if len(announcements) != 1 {
		t.Fatalf("announcements inside cooldown = %d, want 1", len(announcements))
	}

	now = now.Add(10 * time.Minute)
	events := e.Tick(now)
	if len(events) != 1 {
		t.Fatalf("tick events = %#v", events)
	}
	district, _ = e.District("ns")
	if district.Class != PlotL {
		t.Fatalf("class after retry = %s, want L", district.Class)
	}
	if len(announcements) != 2 || announcements[1].From != PlotM || announcements[1].To != PlotL {
		t.Fatalf("announcements after retry = %#v", announcements)
	}
	placed, _ := e.Pod("ns", "web-448")
	if !placed.Placed {
		t.Fatalf("deferred pod still unplaced: %#v", placed)
	}
}

type testLogger struct {
	mu    *sync.Mutex
	lines *[]string
}

func (l testLogger) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.lines = append(*l.lines, fmt.Sprintf(format, args...))
}
