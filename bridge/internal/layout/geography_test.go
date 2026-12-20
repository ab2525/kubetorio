package layout

import "testing"

func TestGeographyMatchesSpec41(t *testing.T) {
	engine, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	geo := engine.Snapshot().Geography

	if center := geo.Plaza.Center(); center.X != 0 || center.Y != 0 {
		t.Fatalf("plaza center = %#v, want origin", center)
	}
	if geo.NodeYard.Right() > geo.Plaza.X {
		t.Fatalf("Node Yard %v is not west of plaza %v", geo.NodeYard, geo.Plaza)
	}
	if geo.InternetEdge.Bottom() > geo.Plaza.Y {
		t.Fatalf("Internet Edge %v is not north of plaza %v", geo.InternetEdge, geo.Plaza)
	}
	if geo.SystemQuarter.Right() > geo.Plaza.X || geo.SystemQuarter.Y < geo.Plaza.Bottom() {
		t.Fatalf("System Quarter %v is not south-west of plaza %v", geo.SystemQuarter, geo.Plaza)
	}
	if geo.DistrictField.X < geo.Plaza.Right() || geo.DistrictField.Y < geo.Plaza.Y {
		t.Fatalf("district field %v is not east/south of plaza %v", geo.DistrictField, geo.Plaza)
	}
}

func TestGeographyRegionsDoNotOverlap(t *testing.T) {
	engine, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		name := string(rune('a' + i))
		if err := engine.EnsureNamespace(NamespaceSpec{Name: name, ObjectCount: i}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 60; i++ {
		if _, err := engine.EnsureNode(NodeSpec{Name: "node-" + string(rune('a'+i)), Pool: "pool"}); err != nil {
			t.Fatal(err)
		}
	}
	geo := engine.Snapshot().Geography
	regions := map[string]Rect{
		"plaza":          geo.Plaza,
		"node-yard":      geo.NodeYard,
		"internet-edge":  geo.InternetEdge,
		"system-quarter": geo.SystemQuarter,
		"district-field": geo.DistrictField,
	}
	for aName, a := range regions {
		for bName, b := range regions {
			if aName < bName && a.Intersects(b) {
				t.Fatalf("%s %v overlaps %s %v", aName, a, bName, b)
			}
		}
	}
}
