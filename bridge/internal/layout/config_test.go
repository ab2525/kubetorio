package layout

import (
	"testing"
	"time"
)

func TestDefaultConfigMatchesSpec(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ChunkTiles != 32 {
		t.Fatalf("chunk = %d, want 32", cfg.ChunkTiles)
	}
	if cfg.PodSlotTiles != 4 {
		t.Fatalf("pod slot = %d, want 4", cfg.PodSlotTiles)
	}
	if cfg.RowDepthTiles != 7 {
		t.Fatalf("row depth = %d, want 7", cfg.RowDepthTiles)
	}
	if cfg.DistrictInnerMarginTiles != 4 || cfg.RowHeaderTiles != 8 || cfg.WarehouseStripTiles != 8 {
		t.Fatalf("margins = %d/%d/%d, want 4/8/8", cfg.DistrictInnerMarginTiles, cfg.RowHeaderTiles, cfg.WarehouseStripTiles)
	}
	if cfg.StreetChunks != 1 {
		t.Fatalf("street chunks = %d, want 1", cfg.StreetChunks)
	}
	if cfg.OverflowCooldown != 10*time.Minute {
		t.Fatalf("overflow cooldown = %s, want 10m", cfg.OverflowCooldown)
	}
	want := []PlotClassSpec{{PlotS, 2}, {PlotM, 4}, {PlotL, 8}, {PlotXL, 16}}
	if len(cfg.PlotClasses) != len(want) {
		t.Fatalf("plot classes = %#v", cfg.PlotClasses)
	}
	for i := range want {
		if cfg.PlotClasses[i] != want[i] {
			t.Fatalf("plot class %d = %#v, want %#v", i, cfg.PlotClasses[i], want[i])
		}
	}
}

func TestPlotCapacities(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		class PlotClass
		rows  int
		slots int
		cap   int
	}{
		{PlotS, 6, 12, 72},
		{PlotM, 16, 28, 448},
		{PlotL, 34, 60, 2040},
		{PlotXL, 70, 124, 8680},
	}
	for _, tc := range cases {
		if got := cfg.PlotRows(tc.class); got != tc.rows {
			t.Errorf("%s rows = %d, want %d", tc.class, got, tc.rows)
		}
		if got := cfg.RowSlots(tc.class); got != tc.slots {
			t.Errorf("%s slots = %d, want %d", tc.class, got, tc.slots)
		}
		if got := cfg.PlotCapacity(tc.class); got != tc.cap {
			t.Errorf("%s capacity = %d, want %d", tc.class, got, tc.cap)
		}
	}
}

func TestPlotClassUsesTwoTimesHeadroom(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		objects int
		want    PlotClass
	}{
		{0, PlotS},
		{36, PlotS},   // 2*36 == 72
		{37, PlotM},   // 2*37 == 74 > 72
		{224, PlotM},  // 2*224 == 448
		{225, PlotL},  // 2*225 == 450 > 448
		{1020, PlotL}, // 2*1020 == 2040
		{1021, PlotXL},
		{20000, PlotXL},
	}
	for _, tc := range cases {
		if got := cfg.PlotClassForObjects(tc.objects); got != tc.want {
			t.Errorf("PlotClassForObjects(%d) = %s, want %s", tc.objects, got, tc.want)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	if _, err := New(Config{PlotClasses: []PlotClassSpec{{PlotS, 2}, {PlotM, 2}}}); err == nil {
		t.Fatal("expected duplicate-size plot classes to be rejected")
	}
	if _, err := New(Config{PlotClasses: []PlotClassSpec{{PlotS, 0}}}); err == nil {
		t.Fatal("expected zero-chunk plot class to be rejected")
	}
	if _, err := New(Config{PlotClasses: nil, PodSlotTiles: -1}); err == nil {
		t.Fatal("expected negative pod slot to be rejected")
	}
}
