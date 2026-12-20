package layout

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func persistenceTestConfig() Config {
	cfg := DefaultConfig()
	// Small plots make overflow and multi-class migration cheap to exercise.
	cfg.PlotClasses = []PlotClassSpec{{PlotS, 1}, {PlotM, 2}, {PlotL, 3}, {PlotXL, 4}}
	return cfg
}

func persistenceTestEngine(t *testing.T, cfg Config, clock func() time.Time) *Engine {
	t.Helper()
	engine, err := New(cfg, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func seedPersistentWorld(t *testing.T, e *Engine, now *time.Time) {
	t.Helper()
	mustNamespace(t, e, "alpha", 2)
	mustNamespace(t, e, "beta", 0)
	mustNamespace(t, e, "kube-system", 0)

	for _, node := range []NodeSpec{
		{Name: "node-a", Pool: "workers"},
		{Name: "node-b", Pool: "workers"},
		{Name: "node-c", Pool: "gpu"},
	} {
		if _, err := e.EnsureNode(node); err != nil {
			t.Fatal(err)
		}
	}

	mustWorkload(t, e, "alpha", "Deployment", "web")
	mustWorkload(t, e, "alpha", "StatefulSet", "db")
	mustWorkload(t, e, "alpha", "DaemonSet", "agent")
	mustWorkload(t, e, "beta", "Deployment", "api")

	for i := 0; i < 12; i++ {
		placement, err := e.PlacePod(PodSpec{
			Namespace: "alpha",
			Name:      fmt.Sprintf("web-%02d", i),
			UID:       fmt.Sprintf("web-uid-%02d", i),
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "Deployment", Name: "web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !placement.Placed {
			t.Fatalf("web-%02d not placed: %s", i, placement.Reason)
		}
	}
	for _, ordinal := range []int{0, 2, 5} {
		name := fmt.Sprintf("db-%d", ordinal)
		if _, err := e.PlacePod(PodSpec{
			Namespace: "alpha",
			Name:      name,
			UID:       name + "-uid",
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "StatefulSet", Name: "db"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range []string{"node-a", "node-b", "node-c"} {
		if _, err := e.PlacePod(PodSpec{
			Namespace: "alpha",
			Name:      "agent-" + node,
			UID:       "agent-" + node + "-uid",
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "DaemonSet", Name: "agent"},
			Node:      node,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.PlacePod(PodSpec{Namespace: "beta", Name: "loose-0", UID: "loose-0-uid"}); err != nil {
		t.Fatal(err)
	}

	// Free slots and rows stay as holes instead of being compacted.
	e.RemovePod("alpha", "web-03")
	e.RemoveWorkload(WorkloadRef{Namespace: "beta", Kind: "Deployment", Name: "api"})
	e.RemoveNode("node-b")

	// Migrate alpha through several plot classes, advancing past the
	// per-district cooldown each time.
	for i := 12; i < 40; i++ {
		*now = now.Add(11 * time.Minute)
		_, _ = e.PlacePod(PodSpec{
			Namespace: "alpha",
			Name:      fmt.Sprintf("web-%02d", i),
			UID:       fmt.Sprintf("web-uid-%02d", i),
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "Deployment", Name: "web"},
		})
	}
	*now = now.Add(11 * time.Minute)
	e.Tick(*now)
}

func TestStoreRestartPreservesLayout(t *testing.T) {
	cfg := persistenceTestConfig()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	engine := persistenceTestEngine(t, cfg, clock)
	seedPersistentWorld(t, engine, &now)
	before := engine.Snapshot()
	if len(before.Events) == 0 {
		t.Fatal("test world did not exercise overflow events")
	}

	path := filepath.Join(t.TempDir(), "nested", "layout.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Save(store, "kind-dev"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("store file was not written: info=%v err=%v", info, err)
	}

	// A fresh process opens the same single file and continues the layout.
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restored, found, err := Load(reopened, "kind-dev", cfg, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("saved layout was not found")
	}
	after := restored.Snapshot()
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("restart changed the layout\nbefore: %#v\nafter:  %#v", before, after)
	}

	// Future allocations must continue exactly as they would have in the
	// original process, including freed slots, shelf holes and first-seen
	// order. Compare both engines after the same operations.
	for i := 0; i < 5; i++ {
		spec := PodSpec{
			Namespace: "alpha",
			Name:      fmt.Sprintf("after-%02d", i),
			UID:       fmt.Sprintf("after-uid-%02d", i),
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "Deployment", Name: "web"},
		}
		want, wantErr := engine.PlacePod(spec)
		got, gotErr := restored.PlacePod(spec)
		if (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("place error = %v, want %v", gotErr, wantErr)
		}
		if want != got {
			t.Fatalf("placement after restart = %#v, want %#v", got, want)
		}
	}
	mustWorkload(t, engine, "gamma", "Deployment", "new")
	mustWorkload(t, restored, "gamma", "Deployment", "new")
	if !reflect.DeepEqual(restored.Snapshot(), engine.Snapshot()) {
		t.Fatal("post-restart allocations diverged")
	}
}

func TestStorePreservesExplicitEmptyConfigSlices(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SystemNamespaces = []string{}
	cfg.NodePoolLabels = []string{}
	engine := persistenceTestEngine(t, cfg, func() time.Time { return time.Unix(1, 0).UTC() })
	mustNamespace(t, engine, "alpha", 0)

	store, err := OpenStore(filepath.Join(t.TempDir(), "layout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := engine.Save(store, "ctx"); err != nil {
		t.Fatal(err)
	}
	restored, found, err := Load(store, "ctx", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("saved layout was not found")
	}
	if !reflect.DeepEqual(restored.Snapshot(), engine.Snapshot()) {
		t.Fatal("explicit empty config slices did not round-trip")
	}
}

func TestConcurrentSavesKeepLatestLayout(t *testing.T) {
	for iteration := 0; iteration < 5; iteration++ {
		cfg := DefaultConfig()
		engine := persistenceTestEngine(t, cfg, func() time.Time { return time.Unix(1, 0).UTC() })
		mustNamespace(t, engine, "ns", 0)
		mustWorkload(t, engine, "ns", "Deployment", "web")
		store, err := OpenStore(filepath.Join(t.TempDir(), "layout.db"))
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, _ = engine.PlacePod(PodSpec{
					Namespace: "ns",
					Name:      fmt.Sprintf("pod-%02d", i),
					UID:       fmt.Sprintf("pod-uid-%02d", i),
					Workload:  WorkloadRef{Namespace: "ns", Kind: "Deployment", Name: "web"},
				})
				_ = engine.Save(store, "ctx")
			}(i)
		}
		wg.Wait()
		restored, found, err := Load(store, "ctx", cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Fatal("saved layout was not found")
		}
		district, _ := restored.District("ns")
		pods := 0
		for _, workload := range district.Workloads {
			pods += len(workload.Pods)
		}
		if pods != 16 {
			t.Fatalf("iteration %d: persisted %d pods, want 16", iteration, pods)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStoreRejectsConfigMismatch(t *testing.T) {
	cfg := persistenceTestConfig()
	engine := persistenceTestEngine(t, cfg, func() time.Time { return time.Unix(1, 0).UTC() })
	mustNamespace(t, engine, "alpha", 0)

	store, err := OpenStore(filepath.Join(t.TempDir(), "layout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := engine.Save(store, "ctx"); err != nil {
		t.Fatal(err)
	}

	other := persistenceTestConfig()
	other.PlotClasses = []PlotClassSpec{{PlotS, 2}, {PlotM, 4}}
	_, found, err := Load(store, "ctx", other)
	if !found {
		t.Fatal("expected persisted entry")
	}
	if err == nil {
		t.Fatal("expected config mismatch error")
	}
}

func TestColdStartsProduceIdenticalLayouts(t *testing.T) {
	cfg := persistenceTestConfig()
	build := func() Snapshot {
		engine := persistenceTestEngine(t, cfg, func() time.Time { return time.Unix(1_700_000_000, 0).UTC() })
		for _, namespace := range []string{"alpha", "beta", "gamma"} {
			mustNamespace(t, engine, namespace, 3)
			for i := 0; i < 3; i++ {
				kind := "Deployment"
				name := fmt.Sprintf("wl-%d", i)
				mustWorkload(t, engine, namespace, kind, name)
				for j := 0; j < 8; j++ {
					_, _ = engine.PlacePod(PodSpec{
						Namespace: namespace,
						Name:      fmt.Sprintf("%s-%d", name, j),
						Workload:  WorkloadRef{Namespace: namespace, Kind: kind, Name: name},
					})
				}
			}
		}
		for i := 0; i < 6; i++ {
			_, _ = engine.EnsureNode(NodeSpec{
				Name: fmt.Sprintf("node-%d", i),
				Pool: fmt.Sprintf("pool-%d", i%2),
			})
		}
		return engine.Snapshot()
	}
	if !reflect.DeepEqual(build(), build()) {
		t.Fatal("identical cold starts produced different layouts")
	}
}
