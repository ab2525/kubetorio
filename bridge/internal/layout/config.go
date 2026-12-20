package layout

import (
	"fmt"
	"reflect"
	"time"
)

// PlotClass is a district plot size class from spec 5.2.
type PlotClass string

const (
	PlotS  PlotClass = "S"
	PlotM  PlotClass = "M"
	PlotL  PlotClass = "L"
	PlotXL PlotClass = "XL"
)

// PlotClassSpec is one entry in Config.PlotClasses. Classes must be listed
// from smallest to largest.
type PlotClassSpec struct {
	Class  PlotClass
	Chunks int
}

// Config holds the spatial constants from spec 5.2. The defaults are the
// values in the spec; they are configuration, not law.
type Config struct {
	// ChunkTiles is the edge length of one Factorio chunk.
	ChunkTiles int
	// PodSlotTiles is the width of one pod slot: a 3-tile machine plus a gap.
	PodSlotTiles int
	// RowDepthTiles is the depth of one workload row: belt, inserter, machine,
	// walkway.
	RowDepthTiles int
	// PlotClasses lists the district plot classes in ascending size order.
	PlotClasses []PlotClassSpec
	// DistrictInnerMarginTiles is the empty margin inside a district wall.
	DistrictInnerMarginTiles int
	// RowHeaderTiles is the reserved header zone at the start of every row.
	RowHeaderTiles int
	// WarehouseStripTiles is the strip along the bottom of a district.
	WarehouseStripTiles int
	// StreetChunks is the gap between plots (and between shelves).
	StreetChunks int

	// PlazaChunks is the edge length of the control-plane plaza.
	PlazaChunks int
	// InternetEdgeDepthChunks is the depth of the reserved north band.
	InternetEdgeDepthChunks int
	// NodeFootprintTiles is the edge length of a Node Yard building.
	NodeFootprintTiles int
	// NodeGapTiles is the gap between Node Yard buildings.
	NodeGapTiles int
	// NodeYardWidthChunks is the width of the Node Yard strip west of the
	// plaza. The yard grows south as nodes are added; its x range never moves.
	NodeYardWidthChunks int
	// DistrictFieldWidthChunks is the shelf-packing width for namespace
	// districts. A plot wider than this starts a shelf of its own.
	DistrictFieldWidthChunks int
	// SystemFieldWidthChunks is the shelf-packing width for the System
	// Quarter.
	SystemFieldWidthChunks int

	// OverflowCooldown rate-limits overflow migrations to one per district
	// per interval. A non-positive value disables the limit.
	OverflowCooldown time.Duration

	// SystemNamespaces are placed in the System Quarter by default.
	// kube-system is always treated as a system namespace.
	SystemNamespaces []string
	// NodePoolLabels are consulted in order when NodeSpec.Pool is empty.
	NodePoolLabels []string
}

// DefaultConfig returns the spec 5.2 defaults.
func DefaultConfig() Config {
	return Config{
		ChunkTiles:               32,
		PodSlotTiles:             4,
		RowDepthTiles:            7,
		PlotClasses:              []PlotClassSpec{{PlotS, 2}, {PlotM, 4}, {PlotL, 8}, {PlotXL, 16}},
		DistrictInnerMarginTiles: 4,
		RowHeaderTiles:           8,
		WarehouseStripTiles:      8,
		StreetChunks:             1,
		PlazaChunks:              4,
		InternetEdgeDepthChunks:  1,
		NodeFootprintTiles:       5,
		NodeGapTiles:             1,
		NodeYardWidthChunks:      8,
		DistrictFieldWidthChunks: 16,
		SystemFieldWidthChunks:   16,
		OverflowCooldown:         10 * time.Minute,
		SystemNamespaces:         []string{"kube-system"},
		NodePoolLabels: []string{
			"node-pool",
			"node-pool.kubernetes.io/name",
			"karpenter.sh/nodepool",
			"cloud.google.com/gke-nodepool",
			"eks.amazonaws.com/nodegroup",
			"agentpool",
		},
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if reflect.DeepEqual(c, Config{}) {
		return d
	}
	// A non-zero Config is treated as deliberate: zero values such as
	// NodeGapTiles or OverflowCooldown (disable rate limiting) are kept.
	// Only the slice fields, where nil means "not configured", get defaults.
	if c.PlotClasses == nil {
		c.PlotClasses = append([]PlotClassSpec(nil), d.PlotClasses...)
	}
	if c.SystemNamespaces == nil {
		c.SystemNamespaces = append([]string(nil), d.SystemNamespaces...)
	}
	if c.NodePoolLabels == nil {
		c.NodePoolLabels = append([]string(nil), d.NodePoolLabels...)
	}
	return c
}

// Validate rejects impossible geometry and ambiguous plot class ordering.
func (c Config) Validate() error {
	if c.ChunkTiles <= 0 {
		return fmt.Errorf("layout: chunk tiles must be positive")
	}
	if c.PodSlotTiles <= 0 {
		return fmt.Errorf("layout: pod slot tiles must be positive")
	}
	if c.RowDepthTiles <= 0 {
		return fmt.Errorf("layout: row depth tiles must be positive")
	}
	if len(c.PlotClasses) == 0 {
		return fmt.Errorf("layout: at least one plot class is required")
	}
	seen := make(map[PlotClass]struct{}, len(c.PlotClasses))
	lastChunks := 0
	for _, spec := range c.PlotClasses {
		if spec.Class == "" {
			return fmt.Errorf("layout: plot class name must not be empty")
		}
		if _, ok := seen[spec.Class]; ok {
			return fmt.Errorf("layout: duplicate plot class %q", spec.Class)
		}
		seen[spec.Class] = struct{}{}
		if spec.Chunks <= 0 {
			return fmt.Errorf("layout: plot class %q must have positive chunks", spec.Class)
		}
		if spec.Chunks <= lastChunks {
			return fmt.Errorf("layout: plot classes must be in strictly increasing chunk order")
		}
		lastChunks = spec.Chunks
	}
	if c.DistrictInnerMarginTiles < 0 || c.RowHeaderTiles < 0 || c.WarehouseStripTiles < 0 {
		return fmt.Errorf("layout: margins, row header and warehouse strip must not be negative")
	}
	if c.StreetChunks < 0 {
		return fmt.Errorf("layout: street chunks must not be negative")
	}
	if c.PlazaChunks <= 0 {
		return fmt.Errorf("layout: plaza chunks must be positive")
	}
	if c.InternetEdgeDepthChunks <= 0 {
		return fmt.Errorf("layout: internet edge depth must be positive")
	}
	if c.NodeFootprintTiles <= 0 {
		return fmt.Errorf("layout: node footprint must be positive")
	}
	if c.NodeGapTiles < 0 {
		return fmt.Errorf("layout: node gap must not be negative")
	}
	if c.NodeYardWidthChunks <= 0 || c.DistrictFieldWidthChunks <= 0 || c.SystemFieldWidthChunks <= 0 {
		return fmt.Errorf("layout: yard and field widths must be positive")
	}
	return nil
}

// PlotSideTiles returns the edge length of a square plot.
func (c Config) PlotSideTiles(class PlotClass) int {
	for _, spec := range c.PlotClasses {
		if spec.Class == class {
			return spec.Chunks * c.ChunkTiles
		}
	}
	return 0
}

// PlotRows returns how many 7-tile rows fit in a plot class.
func (c Config) PlotRows(class PlotClass) int {
	inner := c.PlotSideTiles(class) - 2*c.DistrictInnerMarginTiles - c.WarehouseStripTiles
	if inner < c.RowDepthTiles {
		return 0
	}
	return inner / c.RowDepthTiles
}

// RowSlots returns how many pod slots fit in one workload row of class.
func (c Config) RowSlots(class PlotClass) int {
	inner := c.PlotSideTiles(class) - 2*c.DistrictInnerMarginTiles - c.RowHeaderTiles
	if inner < c.PodSlotTiles {
		return 0
	}
	return inner / c.PodSlotTiles
}

// PlotCapacity returns the number of pod slots in a plot class.
func (c Config) PlotCapacity(class PlotClass) int {
	return c.PlotRows(class) * c.RowSlots(class)
}

// PlotClassForObjects picks the smallest class whose pod capacity leaves 2x
// headroom for the object count. Object counts are measured in pod-slot
// equivalents; the geometric allocator remains the final authority and can
// trigger overflow when many non-pod objects consume rows.
func (c Config) PlotClassForObjects(objectCount int) PlotClass {
	if objectCount < 0 {
		objectCount = 0
	}
	required := objectCount * 2
	if required < objectCount { // integer overflow
		required = int(^uint(0) >> 1)
	}
	for _, spec := range c.PlotClasses {
		if c.PlotCapacity(spec.Class) >= required {
			return spec.Class
		}
	}
	return c.PlotClasses[len(c.PlotClasses)-1].Class
}

// NextPlotClass returns the class after class, if any.
func (c Config) NextPlotClass(class PlotClass) (PlotClass, bool) {
	for i, spec := range c.PlotClasses {
		if spec.Class == class && i+1 < len(c.PlotClasses) {
			return c.PlotClasses[i+1].Class, true
		}
	}
	return "", false
}

func (c Config) plotIndex(class PlotClass) int {
	for i, spec := range c.PlotClasses {
		if spec.Class == class {
			return i
		}
	}
	return -1
}

// IsSystemNamespace reports whether name is configured as a system
// namespace. kube-system always is.
func (c Config) IsSystemNamespace(name string) bool {
	if name == "kube-system" {
		return true
	}
	for _, candidate := range c.SystemNamespaces {
		if candidate == name {
			return true
		}
	}
	return false
}

// NodePoolFromLabels resolves the pool label using the configured key order.
func (c Config) NodePoolFromLabels(labels map[string]string) string {
	for _, key := range c.NodePoolLabels {
		if value := labels[key]; value != "" {
			return value
		}
	}
	return ""
}
