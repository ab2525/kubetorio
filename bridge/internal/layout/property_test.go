package layout

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

type randomWorld struct {
	namespaces map[string]bool
	workloads  map[string][]WorkloadRef
	pods       map[string][]PodSpec
	nodes      []string
	pools      []string
	counter    int
}

func newRandomWorld() *randomWorld {
	return &randomWorld{
		namespaces: make(map[string]bool),
		workloads:  make(map[string][]WorkloadRef),
		pods:       make(map[string][]PodSpec),
		pools:      []string{"pool-a", "pool-b", "pool-c"},
	}
}

func (w *randomWorld) nextName(prefix string) string {
	w.counter++
	return fmt.Sprintf("%s-%03d", prefix, w.counter)
}

func (w *randomWorld) namespaceNames() []string {
	out := make([]string, 0, len(w.namespaces))
	for name := range w.namespaces {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// apply performs one random operation and returns a closure that repeats the
// exact same operation, so a replay can follow the recorded sequence.
func (w *randomWorld) apply(rng *rand.Rand, e *Engine) func(*Engine) {
	choices := []string{"namespace", "workload", "pod", "node", "delete-pod", "delete-workload", "delete-node", "delete-namespace"}
	choice := choices[rng.Intn(len(choices))]
	switch choice {
	case "namespace":
		name := w.nextName("ns")
		if err := e.EnsureNamespace(NamespaceSpec{Name: name, ObjectCount: 5000}); err != nil {
			panic(err)
		}
		w.namespaces[name] = true
		return func(e *Engine) {
			_ = e.EnsureNamespace(NamespaceSpec{Name: name, ObjectCount: 5000})
		}
	case "workload":
		names := w.namespaceNames()
		if len(names) == 0 {
			return w.apply(rng, e)
		}
		ns := names[rng.Intn(len(names))]
		ref := WorkloadRef{Namespace: ns, Kind: "Deployment", Name: w.nextName("wl")}
		if err := e.EnsureWorkload(WorkloadSpec{Namespace: ns, Kind: ref.Kind, Name: ref.Name}); err != nil {
			panic(err)
		}
		w.workloads[ns] = append(w.workloads[ns], ref)
		return func(e *Engine) {
			_ = e.EnsureWorkload(WorkloadSpec{Namespace: ns, Kind: ref.Kind, Name: ref.Name})
		}
	case "pod":
		names := w.namespaceNames()
		if len(names) == 0 {
			return w.apply(rng, e)
		}
		ns := names[rng.Intn(len(names))]
		workloads := w.workloads[ns]
		spec := PodSpec{Namespace: ns, Name: w.nextName("pod")}
		if len(workloads) > 0 && rng.Intn(4) != 0 {
			spec.Workload = workloads[rng.Intn(len(workloads))]
		}
		if _, err := e.PlacePod(spec); err != nil {
			panic(err)
		}
		w.pods[ns] = append(w.pods[ns], spec)
		return func(e *Engine) {
			_, _ = e.PlacePod(spec)
		}
	case "node":
		name := w.nextName("node")
		pool := w.pools[rng.Intn(len(w.pools))]
		if _, err := e.EnsureNode(NodeSpec{Name: name, Pool: pool}); err != nil {
			panic(err)
		}
		w.nodes = append(w.nodes, name)
		return func(e *Engine) {
			_, _ = e.EnsureNode(NodeSpec{Name: name, Pool: pool})
		}
	case "delete-pod":
		names := w.namespaceNames()
		if len(names) == 0 {
			return w.apply(rng, e)
		}
		ns := names[rng.Intn(len(names))]
		pods := w.pods[ns]
		if len(pods) == 0 {
			return w.apply(rng, e)
		}
		i := rng.Intn(len(pods))
		name := pods[i].Name
		e.RemovePod(ns, name)
		w.pods[ns] = append(pods[:i], pods[i+1:]...)
		return func(e *Engine) { e.RemovePod(ns, name) }
	case "delete-workload":
		names := w.namespaceNames()
		if len(names) == 0 {
			return w.apply(rng, e)
		}
		ns := names[rng.Intn(len(names))]
		workloads := w.workloads[ns]
		if len(workloads) == 0 {
			return w.apply(rng, e)
		}
		i := rng.Intn(len(workloads))
		ref := workloads[i]
		e.RemoveWorkload(ref)
		w.workloads[ns] = append(workloads[:i], workloads[i+1:]...)
		kept := w.pods[ns][:0]
		for _, pod := range w.pods[ns] {
			if pod.Workload != ref {
				kept = append(kept, pod)
			}
		}
		w.pods[ns] = kept
		return func(e *Engine) { e.RemoveWorkload(ref) }
	case "delete-node":
		if len(w.nodes) == 0 {
			return w.apply(rng, e)
		}
		i := rng.Intn(len(w.nodes))
		name := w.nodes[i]
		e.RemoveNode(name)
		w.nodes = append(w.nodes[:i], w.nodes[i+1:]...)
		return func(e *Engine) { e.RemoveNode(name) }
	case "delete-namespace":
		names := w.namespaceNames()
		if len(names) == 0 {
			return w.apply(rng, e)
		}
		ns := names[rng.Intn(len(names))]
		e.RemoveNamespace(ns)
		delete(w.namespaces, ns)
		delete(w.workloads, ns)
		delete(w.pods, ns)
		return func(e *Engine) { e.RemoveNamespace(ns) }
	}
	return func(*Engine) {}
}

func placementMap(snapshot Snapshot) map[string]string {
	out := make(map[string]string)
	for _, district := range snapshot.Districts {
		out["district/"+district.Namespace] = fmt.Sprintf("class=%s rect=%v", district.Class, district.Rect)
		for _, workload := range district.Workloads {
			out["workload/"+workload.Ref.Key()] = fmt.Sprintf("rows=%v", workload.Rows)
			for _, pod := range workload.Pods {
				out["pod/"+pod.Namespace+"/"+pod.Name] = fmt.Sprintf("placed=%v row=%d col=%d rect=%v", pod.Placed, pod.Row, pod.Column, pod.Rect)
			}
		}
	}
	for _, node := range snapshot.Nodes {
		out["node/"+node.Name] = fmt.Sprintf("pool=%s row=%d col=%d rect=%v", node.Pool, node.Row, node.Column, node.Rect)
	}
	return out
}

func assertStable(t *testing.T, before, after Snapshot) {
	t.Helper()
	beforeMap := placementMap(before)
	afterMap := placementMap(after)
	for key, beforeValue := range beforeMap {
		afterValue, exists := afterMap[key]
		if !exists {
			// The operation under test deleted this object or its parent.
			continue
		}
		if beforeValue != afterValue {
			t.Fatalf("existing placement moved: %s\n before %s\n after  %s", key, beforeValue, afterValue)
		}
	}
}

func assertNoOverlap(t *testing.T, snapshot Snapshot) {
	t.Helper()
	regions := map[string]Rect{
		"plaza":          snapshot.Geography.Plaza,
		"node-yard":      snapshot.Geography.NodeYard,
		"internet-edge":  snapshot.Geography.InternetEdge,
		"system-quarter": snapshot.Geography.SystemQuarter,
		"district-field": snapshot.Geography.DistrictField,
	}
	for aName, a := range regions {
		for bName, b := range regions {
			if aName < bName && a.Intersects(b) {
				t.Fatalf("geography overlap: %s %v and %s %v", aName, a, bName, b)
			}
		}
	}

	plots := make(map[string]Rect)
	type namedRect struct {
		name string
		rect Rect
	}
	var podRects []namedRect
	for _, district := range snapshot.Districts {
		field := snapshot.Geography.DistrictField
		fieldName := "district-field"
		if district.System {
			field = snapshot.Geography.SystemQuarter
			fieldName = "system-quarter"
		}
		if !field.Contains(district.Rect) {
			t.Fatalf("district %s rect %v outside %s %v", district.Namespace, district.Rect, fieldName, field)
		}
		for otherName, other := range plots {
			if district.Rect.Intersects(other) {
				t.Fatalf("district %s %v overlaps %s %v", district.Namespace, district.Rect, otherName, other)
			}
		}
		plots[district.Namespace] = district.Rect
		if !district.Inner.Empty() && !district.Rect.Contains(district.Inner) {
			t.Fatalf("district %s inner %v outside plot %v", district.Namespace, district.Inner, district.Rect)
		}
		for _, row := range district.Rows {
			if !district.Inner.Contains(row.Rect) {
				t.Fatalf("district %s row %d %v outside inner %v", district.Namespace, row.Index, row.Rect, district.Inner)
			}
			if !row.Rect.Contains(row.Header) {
				t.Fatalf("district %s row %d header %v outside row %v", district.Namespace, row.Index, row.Header, row.Rect)
			}
			if row.Rect.Intersects(district.Warehouse) {
				t.Fatalf("district %s row %d %v overlaps warehouse %v", district.Namespace, row.Index, row.Rect, district.Warehouse)
			}
		}
		for _, workload := range district.Workloads {
			for _, pod := range workload.Pods {
				if !pod.Placed {
					continue
				}
				if !district.Inner.Contains(pod.Rect) {
					t.Fatalf("pod %s/%s rect %v outside district inner %v", pod.Namespace, pod.Name, pod.Rect, district.Inner)
				}
				if pod.Row < 0 || pod.Row >= len(district.Rows) {
					t.Fatalf("pod %s/%s has invalid row %d", pod.Namespace, pod.Name, pod.Row)
				}
				if !district.Rows[pod.Row].Rect.Contains(pod.Rect) {
					t.Fatalf("pod %s/%s rect %v outside row %v", pod.Namespace, pod.Name, pod.Rect, district.Rows[pod.Row].Rect)
				}
				if pod.Rect.Intersects(district.Warehouse) {
					t.Fatalf("pod %s/%s %v overlaps warehouse %v", pod.Namespace, pod.Name, pod.Rect, district.Warehouse)
				}
				podRects = append(podRects, namedRect{pod.Namespace + "/" + pod.Name, pod.Rect})
			}
		}
	}
	for i := range podRects {
		for j := i + 1; j < len(podRects); j++ {
			if podRects[i].rect.Intersects(podRects[j].rect) {
				t.Fatalf("pods %s %v and %s %v overlap", podRects[i].name, podRects[i].rect, podRects[j].name, podRects[j].rect)
			}
		}
	}

	var nodeRects []namedRect
	for _, node := range snapshot.Nodes {
		if !snapshot.Geography.NodeYard.Contains(node.Rect) {
			t.Fatalf("node %s rect %v outside Node Yard %v", node.Name, node.Rect, snapshot.Geography.NodeYard)
		}
		if node.Rect.Intersects(snapshot.Geography.SystemQuarter) {
			t.Fatalf("node %s %v overlaps System Quarter %v", node.Name, node.Rect, snapshot.Geography.SystemQuarter)
		}
		for _, district := range snapshot.Districts {
			if node.Rect.Intersects(district.Rect) {
				t.Fatalf("node %s %v overlaps district %s %v", node.Name, node.Rect, district.Namespace, district.Rect)
			}
		}
		for _, other := range nodeRects {
			if node.Rect.Intersects(other.rect) {
				t.Fatalf("nodes %s %v and %s %v overlap", node.Name, node.Rect, other.name, other.rect)
			}
		}
		nodeRects = append(nodeRects, namedRect{node.Name, node.Rect})
	}
}

func TestPropertyNoOverlap(t *testing.T) {
	for seed := int64(0); seed < 25; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			e, err := New(DefaultConfig(), WithClock(func() time.Time { return time.Unix(1_700_000_000, 0) }))
			if err != nil {
				t.Fatal(err)
			}
			world := newRandomWorld()
			for step := 0; step < 150; step++ {
				world.apply(rng, e)
				assertNoOverlap(t, e.Snapshot())
			}
		})
	}
}

func TestPropertyStabilityCreateDeleteMovesOnlyTarget(t *testing.T) {
	for seed := int64(0); seed < 25; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed + 1000))
			e, err := New(DefaultConfig(), WithClock(func() time.Time { return time.Unix(1_700_000_000, 0) }))
			if err != nil {
				t.Fatal(err)
			}
			world := newRandomWorld()
			for step := 0; step < 100; step++ {
				before := e.Snapshot()
				world.apply(rng, e)
				after := e.Snapshot()
				assertStable(t, before, after)
				assertNoOverlap(t, after)
			}
		})
	}
}

func TestPropertyOverflowNoOverlap(t *testing.T) {
	for seed := int64(0); seed < 10; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed + 3000))
			now := time.Unix(1_700_000_000, 0)
			e, err := New(DefaultConfig(), WithClock(func() time.Time { return now }))
			if err != nil {
				t.Fatal(err)
			}
			namespaces := []string{"ns-a", "ns-b", "ns-c", "ns-d"}
			for i, ns := range namespaces {
				if err := e.EnsureNamespace(NamespaceSpec{Name: ns, ObjectCount: i}); err != nil {
					t.Fatal(err)
				}
			}
			for step := 0; step < 120; step++ {
				ns := namespaces[rng.Intn(len(namespaces))]
				switch rng.Intn(5) {
				case 0, 1, 2:
					name := fmt.Sprintf("wl-%d", rng.Intn(12))
					_ = e.EnsureWorkload(WorkloadSpec{Namespace: ns, Kind: "Deployment", Name: name})
					_, _ = e.PlacePod(PodSpec{
						Namespace: ns,
						Name:      fmt.Sprintf("%s-pod-%d", name, step),
						Workload:  WorkloadRef{Namespace: ns, Kind: "Deployment", Name: name},
					})
				case 3:
					name := fmt.Sprintf("wl-%d", rng.Intn(12))
					e.RemoveWorkload(WorkloadRef{Namespace: ns, Kind: "Deployment", Name: name})
				case 4:
					name := fmt.Sprintf("bare-%d", step)
					_, _ = e.PlacePod(PodSpec{Namespace: ns, Name: name})
				}
				// Advance past the per-district cooldown so each new
				// overflow can migrate immediately.
				now = now.Add(11 * time.Minute)
				snapshot := e.Snapshot()
				assertNoOverlap(t, snapshot)
				for _, district := range snapshot.Districts {
					chunk := e.Config().ChunkTiles
					if district.Rect.X%chunk != 0 || district.Rect.Y%chunk != 0 ||
						district.Rect.W%chunk != 0 || district.Rect.H%chunk != 0 {
						t.Fatalf("district %s plot %v is not chunk-aligned", district.Namespace, district.Rect)
					}
				}
			}
		})
	}
}

func TestPropertyDeterministicEventReplay(t *testing.T) {
	for seed := int64(0); seed < 20; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed + 2000))
			world := newRandomWorld()
			first, err := New(DefaultConfig(), WithClock(func() time.Time { return time.Unix(1_700_000_000, 0) }))
			if err != nil {
				t.Fatal(err)
			}
			var ops []func(*Engine)
			for step := 0; step < 80; step++ {
				ops = append(ops, world.apply(rng, first))
			}
			second, err := New(DefaultConfig(), WithClock(func() time.Time { return time.Unix(1_700_000_000, 0) }))
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range ops {
				op(second)
			}
			if !reflect.DeepEqual(first.Snapshot(), second.Snapshot()) {
				t.Fatalf("same event sequence produced different layouts")
			}
			if !reflect.DeepEqual(first.Snapshot(), first.Snapshot()) {
				t.Fatalf("repeated snapshots differ")
			}
		})
	}
}

func TestPropertyColdStartDeterministic(t *testing.T) {
	build := func() Snapshot {
		e, err := New(DefaultConfig(), WithClock(func() time.Time { return time.Unix(1_700_000_000, 0) }))
		if err != nil {
			t.Fatal(err)
		}
		for _, ns := range []string{"alpha", "beta", "gamma"} {
			_ = e.EnsureNamespace(NamespaceSpec{Name: ns, ObjectCount: 5000})
			for i := 0; i < 4; i++ {
				name := fmt.Sprintf("wl-%d", i)
				_ = e.EnsureWorkload(WorkloadSpec{Namespace: ns, Kind: "Deployment", Name: name})
				for j := 0; j < 8; j++ {
					_, _ = e.PlacePod(PodSpec{
						Namespace: ns,
						Name:      fmt.Sprintf("%s-pod-%d", name, j),
						Workload:  WorkloadRef{Namespace: ns, Kind: "Deployment", Name: name},
					})
				}
			}
		}
		for i := 0; i < 12; i++ {
			_, _ = e.EnsureNode(NodeSpec{Name: fmt.Sprintf("node-%02d", i), Pool: fmt.Sprintf("pool-%d", i%3)})
		}
		return e.Snapshot()
	}
	if !reflect.DeepEqual(build(), build()) {
		t.Fatal("identical cold starts produced different layouts")
	}
}
