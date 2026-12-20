package kube

import (
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func testPod(uid, namespace, name string, created time.Time) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		UID:               types.UID(uid),
		Namespace:         namespace,
		Name:              name,
		CreationTimestamp: metav1.NewTime(created),
	}}
}

func seenNames(entries []Seen) []string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name
	}
	return names
}

func seenNamespaceNames(entries []Seen) []string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = fmt.Sprintf("%s/%s", entry.Namespace, entry.Name)
	}
	return names
}

func TestFirstSeenOrdersInitialByCreationNamespaceName(t *testing.T) {
	base := time.Unix(1_700_000_000, 0).UTC()
	tracker := NewFirstSeen()

	tracker.Record(KindPod, testPod("1", "zeta", "alpha", base.Add(2*time.Second)), true)
	tracker.Record(KindPod, testPod("2", "zeta", "beta", base.Add(time.Second)), true)
	tracker.Record(KindPod, testPod("3", "alpha", "zulu", base.Add(time.Second)), true)
	tracker.Record(KindPod, testPod("4", "alpha", "alpha", base.Add(time.Second)), true)
	tracker.Record(KindPod, testPod("5", "alpha", "middle", base), true)

	want := []string{"alpha/middle", "alpha/alpha", "alpha/zulu", "zeta/beta", "zeta/alpha"}
	got := seenNamespaceNames(tracker.Ordered())
	if len(got) != len(want) {
		t.Fatalf("entries = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestFirstSeenLaterArrivalsFollowInitialInArrivalOrder(t *testing.T) {
	tracker := NewFirstSeen()
	tracker.Record(KindPod, testPod("late-1", "ns", "late-1", time.Time{}), false)
	tracker.Record(KindPod, testPod("initial", "ns", "initial", time.Time{}), true)
	tracker.Record(KindPod, testPod("late-2", "ns", "late-2", time.Time{}), false)

	entries := tracker.Ordered()
	if len(entries) != 3 {
		t.Fatalf("len = %d", len(entries))
	}
	if entries[0].Name != "initial" || !entries[0].Initial {
		t.Fatalf("first = %#v, want initial entry", entries[0])
	}
	if entries[1].Name != "late-1" || entries[1].Initial {
		t.Fatalf("second = %#v, want first later arrival", entries[1])
	}
	if entries[2].Name != "late-2" || entries[2].Initial {
		t.Fatalf("third = %#v, want second later arrival", entries[2])
	}
}

func TestFirstSeenKeepsFirstRecord(t *testing.T) {
	tracker := NewFirstSeen()
	pod := testPod("uid", "ns", "pod", time.Time{})
	tracker.Record(KindPod, pod, false)
	tracker.Record(KindPod, pod, true)

	entries := tracker.Ordered()
	if len(entries) != 1 {
		t.Fatalf("len = %d, want one entry", len(entries))
	}
	if entries[0].Initial {
		t.Fatal("duplicate record replaced the first sighting")
	}
}

func TestFirstSeenForget(t *testing.T) {
	tracker := NewFirstSeen()
	pod := testPod("uid", "ns", "pod", time.Time{})
	tracker.Record(KindPod, pod, true)
	tracker.Forget(KindPod, pod)
	if tracker.Len() != 0 {
		t.Fatalf("len = %d after Forget", tracker.Len())
	}

	recreated := testPod("new-uid", "ns", "pod", time.Time{})
	tracker.Record(KindPod, recreated, false)
	entries := tracker.Ordered()
	if len(entries) != 1 || entries[0].Initial || entries[0].UID != "new-uid" {
		t.Fatalf("entries = %#v", entries)
	}
}

func TestFirstSeenFallsBackToNameWithoutUID(t *testing.T) {
	tracker := NewFirstSeen()
	first := testPod("", "ns", "pod", time.Time{})
	second := testPod("", "ns", "pod", time.Time{})
	tracker.Record(KindPod, first, true)
	tracker.Record(KindPod, second, false)

	if tracker.Len() != 1 {
		t.Fatalf("len = %d, want one entry for the same kind/namespace/name", tracker.Len())
	}
}
