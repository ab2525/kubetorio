package layout

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/oracle"
)

// renderDump turns an engine snapshot into the /kt-dump records the renderer
// emits for layout: one namespace zone per district, node entities, workload
// headers in each claimed row, and pod entities at their assigned slots.
func renderDump(t *testing.T, engine *Engine) oracle.Snapshot {
	t.Helper()
	snapshot := engine.Snapshot()
	dump := oracle.Snapshot{
		Ctx:      "rebuild-test",
		Entities: make(map[string]oracle.Entity),
		Zones:    make(map[string]oracle.Zone),
		Links:    make(map[string]oracle.Link),
		Alerts:   make(map[string]oracle.Alert),
	}
	for _, district := range snapshot.Districts {
		zoneID := "namespace/" + district.Namespace
		kind := "namespace"
		if district.System {
			zoneID = "system/" + district.Namespace
			kind = "system"
		}
		dump.Zones[zoneID] = oracle.Zone{
			ID:       zoneID,
			Key:      zoneID,
			Kind:     kind,
			Proto:    kind,
			Rect:     oracle.Rect{X: float64(district.Rect.X), Y: float64(district.Rect.Y), W: float64(district.Rect.W), H: float64(district.Rect.H)},
			Position: oracle.Position{X: float64(district.Rect.X), Y: float64(district.Rect.Y)},
			Label:    district.Namespace,
			Status:   "present",
			Badges:   []string{},
			Flags:    namespaceSeenFlags(district.NamespaceSeen),
		}
		for _, workload := range district.Workloads {
			if workload.Ref.Kind != "LoosePods" {
				for _, rowIndex := range workload.Rows {
					if rowIndex < 0 || rowIndex >= len(district.Rows) {
						t.Fatalf("workload %q row %d out of range", workload.Ref.Key(), rowIndex)
					}
					row := district.Rows[rowIndex]
					key := fmt.Sprintf("workload/%s/%s/%s/%d", workload.Ref.Namespace, workload.Ref.Kind, workload.Ref.Name, rowIndex)
					dump.Entities[key] = oracle.Entity{
						Key:      key,
						Proto:    "kt-workload-header",
						Position: oracle.Position{X: row.Header.Center().X, Y: row.Header.Center().Y},
						Status:   "running",
						Badges:   []string{},
						Label:    workload.Ref.Kind + "/" + workload.Ref.Name,
						Tags: map[string]string{
							"namespace":     workload.Ref.Namespace,
							"role":          "workload",
							"workload":      workload.Ref.Name,
							"workload_kind": workload.Ref.Kind,
						},
					}
				}
			}
			for _, pod := range workload.Pods {
				if !pod.Placed {
					continue
				}
				uid := pod.UID
				if uid == "" {
					uid = pod.Namespace + "-" + pod.Name
				}
				key := "pod/" + uid
				tags := map[string]string{
					"namespace":     pod.Namespace,
					"role":          "pod",
					"pod":           pod.Name,
					"uid":           uid,
					"workload":      workload.Ref.Name,
					"workload_kind": workload.Ref.Kind,
				}
				if pod.Node != "" {
					tags["node"] = pod.Node
				}
				dump.Entities[key] = oracle.Entity{
					Key:      key,
					Proto:    "kt-pod",
					Position: oracle.Position{X: pod.Pos.X, Y: pod.Pos.Y},
					Status:   "running",
					Badges:   []string{},
					Label:    "Pod/" + pod.Name,
					Tags:     tags,
				}
			}
		}
	}
	for _, node := range snapshot.Nodes {
		key := "node/" + node.Name
		dump.Entities[key] = oracle.Entity{
			Key:      key,
			Proto:    "kt-node",
			Position: oracle.Position{X: node.Pos.X, Y: node.Pos.Y},
			Status:   "running",
			Badges:   []string{},
			Label:    "Node/" + node.Name,
			Tags: map[string]string{
				"role": "node",
				"node": node.Name,
				"pool": node.Pool,
			},
		}
	}
	return dump
}

func namespaceSeenFlags(seen bool) []string {
	if seen {
		return []string{ZoneFlagNamespaceSeen}
	}
	return []string{ZoneFlagNamespaceUnseen}
}

// positionSnapshot compares only what a player can see: district plots, pod
// slots and node slots. It intentionally ignores first-seen sequence numbers
// and row claim history, which a dump cannot always carry but which do not
// change any current position.
func positionSnapshot(snapshot Snapshot) map[string]string {
	out := make(map[string]string)
	for _, district := range snapshot.Districts {
		out["district/"+district.Namespace] = fmt.Sprintf("system=%v class=%s rect=%v", district.System, district.Class, district.Rect)
		for _, workload := range district.Workloads {
			rows := append([]int(nil), workload.Rows...)
			sort.Ints(rows)
			out["workload/"+workload.Ref.Key()] = fmt.Sprintf("rows=%v", rows)
			for _, pod := range workload.Pods {
				if !pod.Placed {
					// Unplaced pods are not rendered, so a lost-store rebuild
					// cannot see them. They are re-derived from the informer
					// stream after recovery.
					continue
				}
				out["pod/"+pod.Namespace+"/"+pod.Name] = fmt.Sprintf("placed=%v row=%d col=%d rect=%v pos=%v", pod.Placed, pod.Row, pod.Column, pod.Rect, pod.Pos)
			}
		}
	}
	for _, node := range snapshot.Nodes {
		out["node/"+node.Name] = fmt.Sprintf("pool=%s row=%d col=%d index=%d rect=%v pos=%v", node.Pool, node.Row, node.Column, node.YardIndex, node.Rect, node.Pos)
	}
	return out
}

func TestLostStoreRebuildsFromDumpWithoutMoving(t *testing.T) {
	cfg := persistenceTestConfig()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	engine := persistenceTestEngine(t, cfg, func() time.Time { return now })
	seedPersistentWorld(t, engine, &now)
	before := engine.Snapshot()
	dump := renderDump(t, engine)

	path := t.TempDir() + "/layout.db"
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Save(store, "ctx"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Lose the store entirely; the save is the only remaining source.
	if err := removeFile(path); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := RebuildFromDump(dump, cfg)
	if err != nil {
		t.Fatal(err)
	}
	after := rebuilt.Snapshot()
	if !reflect.DeepEqual(positionSnapshot(after), positionSnapshot(before)) {
		t.Fatalf("rebuild moved objects\nbefore: %#v\nafter:  %#v",
			positionSnapshot(before), positionSnapshot(after))
	}

	// Existing objects stay put while new allocations continue in free
	// space and do not overlap the rebuilt world.
	for i := 0; i < 3; i++ {
		spec := PodSpec{
			Namespace: "alpha",
			Name:      fmt.Sprintf("post-rebuild-%d", i),
			UID:       fmt.Sprintf("post-rebuild-uid-%d", i),
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "Deployment", Name: "web"},
		}
		beforePlacement, err := engine.PlacePod(spec)
		if err != nil {
			t.Fatal(err)
		}
		afterPlacement, err := rebuilt.PlacePod(spec)
		if err != nil {
			t.Fatal(err)
		}
		if beforePlacement.Placed != afterPlacement.Placed ||
			beforePlacement.Row != afterPlacement.Row ||
			beforePlacement.Column != afterPlacement.Column {
			t.Fatalf("post-rebuild placement = %#v, original = %#v", afterPlacement, beforePlacement)
		}
	}
	if !reflect.DeepEqual(positionSnapshot(rebuilt.Snapshot()), positionSnapshot(engine.Snapshot())) {
		t.Fatal("post-rebuild allocations diverged from the original layout")
	}
}

func TestRebuildFromDumpUsesZoneLabelForUIDZoneIDs(t *testing.T) {
	cfg := persistenceTestConfig()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	engine := persistenceTestEngine(t, cfg, func() time.Time { return now })
	seedPersistentWorld(t, engine, &now)
	before := engine.Snapshot()
	dump := renderDump(t, engine)

	// The renderer keys zones by the Namespace UID (namespace/<uid>) while
	// entity tags keep the namespace name. Replay the dump in that form.
	rewritten := make(map[string]oracle.Zone, len(dump.Zones))
	index := 0
	for _, zone := range dump.Zones {
		index++
		uid := fmt.Sprintf("00000000-0000-0000-0000-%012d", index)
		zone.ID = "namespace/" + uid
		zone.Key = zone.ID
		rewritten[zone.ID] = zone
	}
	dump.Zones = rewritten

	rebuilt, err := RebuildFromDump(dump, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(positionSnapshot(rebuilt.Snapshot()), positionSnapshot(before)) {
		t.Fatalf("rebuild with UID zone ids moved objects\nbefore: %#v\nafter:  %#v",
			positionSnapshot(before), positionSnapshot(rebuilt.Snapshot()))
	}
}

func TestRebuildFromDumpInfersIdentityWithoutTags(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	engine := persistenceTestEngine(t, cfg, func() time.Time { return now })
	mustNamespace(t, engine, "alpha", 1)
	mustWorkload(t, engine, "alpha", "Deployment", "web")
	for i := 0; i < 3; i++ {
		_, _ = engine.PlacePod(PodSpec{
			Namespace: "alpha",
			Name:      fmt.Sprintf("web-%d", i),
			UID:       fmt.Sprintf("web-uid-%d", i),
			Workload:  WorkloadRef{Namespace: "alpha", Kind: "Deployment", Name: "web"},
		})
	}
	_, _ = engine.PlacePod(PodSpec{Namespace: "alpha", Name: "loose", UID: "loose-uid"})
	_, _ = engine.EnsureNode(NodeSpec{Name: "node-a"})

	dump := renderDump(t, engine)
	for key, entity := range dump.Entities {
		entity.Tags = nil
		dump.Entities[key] = entity
	}
	rebuilt, err := RebuildFromDump(dump, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(positionSnapshot(rebuilt.Snapshot()), positionSnapshot(engine.Snapshot())) {
		t.Fatalf("tagless rebuild moved objects\nbefore: %#v\nafter:  %#v",
			positionSnapshot(engine.Snapshot()), positionSnapshot(rebuilt.Snapshot()))
	}
}

func TestRebuildPreservesUnseenNamespaceForReclassify(t *testing.T) {
	cfg := DefaultConfig()
	engine := persistenceTestEngine(t, cfg, func() time.Time { return time.Unix(1, 0).UTC() })
	if _, err := engine.PlacePod(PodSpec{Namespace: "late", Name: "pod-0", UID: "pod-0-uid"}); err != nil {
		t.Fatal(err)
	}
	before, _ := engine.District("late")
	if before.NamespaceSeen {
		t.Fatal("pod-created district should not be namespace-seen")
	}

	rebuilt, err := RebuildFromDump(renderDump(t, engine), cfg)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := rebuilt.District("late")
	if after.NamespaceSeen {
		t.Fatal("rebuild lost the unseen-namespace marker")
	}

	mustNamespace(t, engine, "late", 100)
	mustNamespace(t, rebuilt, "late", 100)
	want, _ := engine.District("late")
	got, _ := rebuilt.District("late")
	if want.Class != got.Class || want.Rect != got.Rect {
		t.Fatalf("reclassified district = %s %v, want %s %v", got.Class, got.Rect, want.Class, want.Rect)
	}
}

func TestRebuildInfersDaemonNodeFromWorkloadRow(t *testing.T) {
	cfg := DefaultConfig()
	engine := persistenceTestEngine(t, cfg, func() time.Time { return time.Unix(1, 0).UTC() })
	mustNamespace(t, engine, "ns", 0)
	mustWorkload(t, engine, "ns", "Deployment", "web")
	_, _ = engine.PlacePod(PodSpec{
		Namespace: "ns",
		Name:      "web-0",
		UID:       "web-0-uid",
		Workload:  WorkloadRef{Namespace: "ns", Kind: "Deployment", Name: "web"},
	})
	_, _ = engine.EnsureNode(NodeSpec{Name: "node-a"})
	mustWorkload(t, engine, "ns", "DaemonSet", "agent")
	_, _ = engine.PlacePod(PodSpec{
		Namespace: "ns",
		Name:      "agent-node-a",
		UID:       "agent-node-a-uid",
		Workload:  WorkloadRef{Namespace: "ns", Kind: "DaemonSet", Name: "agent"},
		Node:      "node-a",
	})

	dump := renderDump(t, engine)
	for key, entity := range dump.Entities {
		entity.Tags = nil
		dump.Entities[key] = entity
	}
	rebuilt, err := RebuildFromDump(dump, cfg)
	if err != nil {
		t.Fatal(err)
	}
	pod, ok := rebuilt.Pod("ns", "agent-node-a")
	if !ok {
		t.Fatal("daemon pod missing after rebuild")
	}
	if pod.Node != "node-a" {
		t.Fatalf("daemon pod node = %q, want node-a", pod.Node)
	}
}

func TestRebuildFromDumpHandlesEmptyWorld(t *testing.T) {
	engine, err := RebuildFromDump(oracle.Snapshot{Ctx: "empty"}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if len(engine.Snapshot().Districts) != 0 || len(engine.Snapshot().Nodes) != 0 {
		t.Fatal("empty dump produced a non-empty layout")
	}
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	return nil
}
