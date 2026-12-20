package layout

import "fmt"

// Rect is an axis-aligned rectangle in tiles. X and Y are the top-left
// corner; W and H are width and height. Rectangles use half-open bounds, so
// touching edges do not overlap.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Right returns the exclusive right edge.
func (r Rect) Right() int { return r.X + r.W }

// Bottom returns the exclusive bottom edge.
func (r Rect) Bottom() int { return r.Y + r.H }

// Center returns the rectangle's center in tile coordinates.
func (r Rect) Center() Position {
	return Position{X: float64(r.X) + float64(r.W)/2, Y: float64(r.Y) + float64(r.H)/2}
}

// Empty reports whether the rectangle has no area.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Contains reports whether r fully contains o.
func (r Rect) Contains(o Rect) bool {
	return o.X >= r.X && o.Y >= r.Y && o.Right() <= r.Right() && o.Bottom() <= r.Bottom()
}

// Intersects reports whether two rectangles share area. Edges that merely
// touch do not count as overlap.
func (r Rect) Intersects(o Rect) bool {
	if r.Empty() || o.Empty() {
		return false
	}
	return r.X < o.Right() && o.X < r.Right() && r.Y < o.Bottom() && o.Y < r.Bottom()
}

func (r Rect) String() string {
	return fmt.Sprintf("(%d,%d %dx%d)", r.X, r.Y, r.W, r.H)
}

// Position is an absolute map position in tiles.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Geography is the reserved map structure of one context surface. The
// rectangles are deterministic and disjoint. NodeYard, SystemQuarter and
// DistrictField grow south as objects are added; their x ranges are fixed, so
// growth never overlaps another region.
type Geography struct {
	Plaza         Rect `json:"plaza"`
	NodeYard      Rect `json:"node_yard"`
	InternetEdge  Rect `json:"internet_edge"`
	SystemQuarter Rect `json:"system_quarter"`
	DistrictField Rect `json:"district_field"`
}

func alignDown(value, unit int) int {
	return floorDiv(value, unit) * unit
}

func alignUp(value, unit int) int {
	return -alignDown(-value, unit)
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// shelf is one horizontal packing row. Its height and width are fixed when
// the first plot is placed, so later plots never move earlier ones.
type shelf struct {
	y      int
	height int
	width  int
	nextX  int
}

// shelfPacker is next-fit shelf packing in first-seen order. Existing plots
// are never relocated; a plot that does not fit on the current shelf starts a
// new shelf below it.
type shelfPacker struct {
	originX int
	originY int
	width   int
	street  int
	shelves []*shelf
}

func newShelfPacker(originX, originY, width, street int) *shelfPacker {
	return &shelfPacker{originX: originX, originY: originY, width: width, street: street}
}

func (p *shelfPacker) allocate(w, h int) Rect {
	if w <= 0 || h <= 0 {
		return Rect{}
	}
	current := (*shelf)(nil)
	if len(p.shelves) > 0 {
		current = p.shelves[len(p.shelves)-1]
	}
	if current == nil || h > current.height || current.nextX+w > p.originX+current.width {
		y := p.originY
		if current != nil {
			y = current.y + current.height + p.street
		}
		current = &shelf{
			y:      y,
			height: h,
			width:  maxInt(p.width, w),
			nextX:  p.originX,
		}
		p.shelves = append(p.shelves, current)
	}
	rect := Rect{X: current.nextX, Y: current.y, W: w, H: h}
	current.nextX += w + p.street
	return rect
}

// usedRect returns the bounding box of all shelves ever started. Empty
// shelves are never removed, which keeps later allocations stable.
func (p *shelfPacker) usedRect() Rect {
	if len(p.shelves) == 0 {
		return Rect{X: p.originX, Y: p.originY}
	}
	right := p.originX
	bottom := p.originY
	for _, s := range p.shelves {
		if r := s.nextX - p.street; r > right {
			right = r
		}
		if b := s.y + s.height; b > bottom {
			bottom = b
		}
	}
	return Rect{X: p.originX, Y: p.originY, W: right - p.originX, H: bottom - p.originY}
}
