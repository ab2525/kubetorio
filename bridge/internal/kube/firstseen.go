package kube

import (
	"sort"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Seen is one object's first-seen record. Initial is true when the object
// arrived in an informer's initial list and false when it arrived later.
type Seen struct {
	Kind      string
	Namespace string
	Name      string
	UID       types.UID
	Created   time.Time
	Initial   bool

	arrival uint64
}

// FirstSeen records first-seen order across the informer set. Initial-list
// entries are ordered by creation timestamp, namespace and name (spec 5.3);
// later arrivals keep their arrival order and follow all initial entries.
type FirstSeen struct {
	mu      sync.RWMutex
	entries map[string]Seen
	next    uint64
}

// NewFirstSeen returns an empty recorder.
func NewFirstSeen() *FirstSeen {
	return &FirstSeen{entries: make(map[string]Seen)}
}

// Record stores obj if this is the first time the recorder has seen it.
// Subsequent records of the same object are ignored, so an informer resync
// cannot reorder it. initial comes from the informer OnAdd initial-list flag.
func (f *FirstSeen) Record(kind string, obj metav1.Object, initial bool) {
	if f == nil || obj == nil {
		return
	}
	key := seenKey(kind, obj)

	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.entries[key]; exists {
		return
	}
	f.next++
	f.entries[key] = Seen{
		Kind:      kind,
		Namespace: obj.GetNamespace(),
		Name:      obj.GetName(),
		UID:       obj.GetUID(),
		Created:   obj.GetCreationTimestamp().Time,
		Initial:   initial,
		arrival:   f.next,
	}
}

// Forget drops obj so a later recreation is recorded as a new arrival.
func (f *FirstSeen) Forget(kind string, obj metav1.Object) {
	if f == nil || obj == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, seenKey(kind, obj))
}

// Len returns the number of tracked objects.
func (f *FirstSeen) Len() int {
	if f == nil {
		return 0
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.entries)
}

// Ordered returns a snapshot of first-seen order. The returned slice is a
// copy; mutating it does not affect the recorder.
func (f *FirstSeen) Ordered() []Seen {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	out := make([]Seen, 0, len(f.entries))
	for _, entry := range f.entries {
		out = append(out, entry)
	}
	f.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Initial != b.Initial {
			return a.Initial
		}
		if !a.Initial {
			return a.arrival < b.arrival
		}
		if !a.Created.Equal(b.Created) {
			return a.Created.Before(b.Created)
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.UID < b.UID
	})
	return out
}

func seenKey(kind string, obj metav1.Object) string {
	if uid := obj.GetUID(); uid != "" {
		return kind + "\x00" + string(uid)
	}
	// Fake clientsets and hand-built objects may omit UID. Fall back to the
	// namespaced name so tests and non-API sources still get stable identity.
	return kind + "\x00" + obj.GetNamespace() + "\x00" + obj.GetName()
}
