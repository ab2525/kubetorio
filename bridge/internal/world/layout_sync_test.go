package world

import (
	"reflect"
	"testing"

	"github.com/ab2525/kubetorio/bridge/internal/layout"
	"github.com/ab2525/kubetorio/bridge/internal/model"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestProjectorWiresModelThroughLayoutAndRender(t *testing.T) {
	engine, err := layout.New(layout.DefaultConfig())
	if err != nil {
		t.Fatalf("layout.New: %v", err)
	}
	projector := NewProjector("kind-dev", "Kind Dev", engine)
	input := syncTestInput()
	order := []FirstSeenObject{
		{Kind: model.KindPod, Namespace: "demo", Name: "web-abc-1", UID: "pod-uid"},
		{Kind: model.KindNamespace, Name: "demo", UID: "ns-uid"},
		{Kind: model.KindNode, Name: "node-a", UID: "node-uid"},
		{Kind: model.KindDeployment, Namespace: "demo", Name: "web", UID: "dep-uid"},
	}

	world, err := projector.Project(input, order)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if len(world.Zones) != 1 {
		t.Fatalf("zones = %d, want 1", len(world.Zones))
	}
	if got := world.Zones[0].Flags; len(got) != 1 || got[0] != layout.ZoneFlagNamespaceSeen {
		t.Fatalf("zone flags = %v, want namespace-seen", got)
	}
	entities := make(map[string]struct{ posX, posY float64 }, len(world.Entities))
	for _, entity := range world.Entities {
		entities[entity.Key] = struct{ posX, posY float64 }{entity.Pos.X, entity.Pos.Y}
	}
	for _, key := range []string{"deployment/dep-uid", "pod/pod-uid", "node/node-uid"} {
		if _, exists := entities[key]; !exists {
			t.Fatalf("entity %q missing from %#v", key, entities)
		}
	}
	oldPodPosition := entities["pod/pod-uid"]

	// A status-only reconcile must not re-place existing pods or advance
	// the layout's first-seen sequence.
	before := engine.Export()
	if _, err := projector.Project(input, order); err != nil {
		t.Fatalf("Project unchanged input: %v", err)
	}
	if after := engine.Export(); !reflect.DeepEqual(after, before) {
		t.Fatal("unchanged input changed the layout state")
	}

	second := syncTestInput()
	second.Pods = append(second.Pods, secondSyncPod("pod-uid-2", "web-abc-2", "rs-uid"))
	order = append(order, FirstSeenObject{Kind: model.KindPod, Namespace: "demo", Name: "web-abc-2", UID: "pod-uid-2"})
	updated, err := projector.Project(second, order)
	if err != nil {
		t.Fatalf("Project with second pod: %v", err)
	}
	for _, entity := range updated.Entities {
		if entity.Key == "pod/pod-uid" {
			if entity.Pos.X != oldPodPosition.posX || entity.Pos.Y != oldPodPosition.posY {
				t.Fatalf("existing pod moved from %+v to %+v", oldPodPosition, entity.Pos)
			}
		}
	}
	if len(updated.Entities) != len(world.Entities)+1 {
		t.Fatalf("entities after scale-up = %d, want %d", len(updated.Entities), len(world.Entities)+1)
	}

	// Removing the old pod from the model and first-seen stream removes only
	// its entity; the replacement keeps its assignment.
	withoutOld := syncTestInput()
	withoutOld.Pods = []*corev1.Pod{second.Pods[1]}
	remainingOrder := []FirstSeenObject{
		{Kind: model.KindNamespace, Name: "demo", UID: "ns-uid"},
		{Kind: model.KindNode, Name: "node-a", UID: "node-uid"},
		{Kind: model.KindDeployment, Namespace: "demo", Name: "web", UID: "dep-uid"},
		{Kind: model.KindPod, Namespace: "demo", Name: "web-abc-2", UID: "pod-uid-2"},
	}
	shrunk, err := projector.Project(withoutOld, remainingOrder)
	if err != nil {
		t.Fatalf("Project after removal: %v", err)
	}
	foundOld, foundNew := false, false
	var survivingPosition struct{ X, Y float64 }
	for _, entity := range shrunk.Entities {
		switch entity.Key {
		case "pod/pod-uid":
			foundOld = true
		case "pod/pod-uid-2":
			foundNew = true
			survivingPosition.X, survivingPosition.Y = entity.Pos.X, entity.Pos.Y
		}
	}
	if foundOld || !foundNew {
		t.Fatalf("after removal old pod=%v new pod=%v", foundOld, foundNew)
	}
	for _, entity := range updated.Entities {
		if entity.Key == "pod/pod-uid-2" && (entity.Pos.X != survivingPosition.X || entity.Pos.Y != survivingPosition.Y) {
			t.Fatalf("surviving pod moved from %+v to %+v after deletion", entity.Pos, survivingPosition)
		}
	}
}

func TestProjectorKeepsCanonicalWorkloadUID(t *testing.T) {
	engine, err := layout.New(layout.DefaultConfig())
	if err != nil {
		t.Fatalf("layout.New: %v", err)
	}
	projector := NewProjector("kind-dev", "Kind Dev", engine)
	input := syncTestInput()
	input.Deployments[0].UID = types.UID("dep-new")
	input.ReplicaSets[0].UID = types.UID("rs-old")
	input.ReplicaSets[0].OwnerReferences[0].UID = types.UID("dep-old")
	input.Pods[0].OwnerReferences[0].UID = types.UID("rs-old")

	world, err := projector.Project(input, []FirstSeenObject{
		{Kind: model.KindNamespace, Name: "demo", UID: "ns-uid"},
		{Kind: model.KindNode, Name: "node-a", UID: "node-uid"},
		{Kind: model.KindDeployment, Namespace: "demo", Name: "web", UID: "dep-new"},
		{Kind: model.KindReplicaSet, Namespace: "demo", Name: "web-abc", UID: "rs-old"},
		{Kind: model.KindPod, Namespace: "demo", Name: "web-abc-1", UID: "pod-uid"},
	})
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	foundHeader := false
	for _, entity := range world.Entities {
		if entity.Key == "deployment/dep-new" {
			foundHeader = true
		}
	}
	if !foundHeader {
		t.Fatal("stale pod owner UID hid the current Deployment header")
	}
}

func syncTestInput() model.Input {
	controller := true
	return model.Input{
		Namespaces: []*corev1.Namespace{{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", UID: types.UID("ns-uid")},
		}},
		Nodes: []*corev1.Node{{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "node-a",
				UID:    types.UID("node-uid"),
				Labels: map[string]string{"node-pool": "workers"},
			},
		}},
		Deployments: []*appsv1.Deployment{{
			ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "web", UID: types.UID("dep-uid")},
		}},
		ReplicaSets: []*appsv1.ReplicaSet{{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "demo",
				Name:      "web-abc",
				UID:       types.UID("rs-uid"),
				OwnerReferences: []metav1.OwnerReference{{
					Kind: model.KindDeployment, Name: "web", UID: types.UID("dep-uid"), Controller: &controller,
				}},
			},
		}},
		Pods: []*corev1.Pod{syncTestPod()},
	}
}

func syncTestPod() *corev1.Pod {
	return secondSyncPod("pod-uid", "web-abc-1", "rs-uid")
}

func secondSyncPod(uid, name, ownerUID string) *corev1.Pod {
	controller := true
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "demo",
			Name:      name,
			UID:       types.UID(uid),
			OwnerReferences: []metav1.OwnerReference{{
				Kind: model.KindReplicaSet, Name: "web-abc", UID: types.UID(ownerUID), Controller: &controller,
			}},
		},
		Spec: corev1.PodSpec{
			NodeName:   "node-a",
			Containers: []corev1.Container{{Name: "app", Image: "example"}},
		},
	}
}
