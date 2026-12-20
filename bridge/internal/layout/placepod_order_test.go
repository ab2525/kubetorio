package layout

import "testing"

func TestPlacePodSameUIDDoesNotAdvanceFirstSeenOrder(t *testing.T) {
	engine, err := New(DefaultConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	spec := PodSpec{Namespace: "demo", Name: "web-0", UID: "pod-uid"}
	if _, err := engine.PlacePod(spec); err != nil {
		t.Fatalf("PlacePod first: %v", err)
	}
	before := engine.Export().NextOrder
	if _, err := engine.PlacePod(spec); err != nil {
		t.Fatalf("PlacePod repeat: %v", err)
	}
	if after := engine.Export().NextOrder; after != before {
		t.Fatalf("same UID repeat advanced next order from %d to %d", before, after)
	}

	// A replacement identity is a new arrival and does consume an order.
	spec.UID = "new-uid"
	if _, err := engine.PlacePod(spec); err != nil {
		t.Fatalf("PlacePod replacement: %v", err)
	}
	if after := engine.Export().NextOrder; after <= before {
		t.Fatalf("replacement UID did not advance next order past %d", before)
	}
}
