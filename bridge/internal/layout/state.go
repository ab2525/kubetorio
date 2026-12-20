package layout

import "time"

// WorkloadRef identifies a top-level workload. Kind is normally Deployment,
// StatefulSet, DaemonSet, Job or CronJob.
type WorkloadRef struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
}

// Key returns the stable identity used inside a district.
func (r WorkloadRef) Key() string {
	return r.Namespace + "\x00" + r.Kind + "\x00" + r.Name
}

// IsZero reports whether no workload was specified. A zero ref means a bare
// (loose) pod.
func (r WorkloadRef) IsZero() bool {
	return r.Namespace == "" && r.Kind == "" && r.Name == ""
}

// PodRef identifies one pod.
type PodRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
}

// Key returns the stable identity used by the layout engine.
func (r PodRef) Key() string { return r.Namespace + "\x00" + r.Name }

// NamespaceSpec is one namespace observation. ObjectCount includes every
// object the caller expects the district to hold; the class is chosen from
// this count with 2x headroom at first sight.
type NamespaceSpec struct {
	Name        string
	ObjectCount int
	// System forces the namespace into the System Quarter. Namespaces in
	// Config.SystemNamespaces (always including kube-system) are system
	// namespaces even when this is false.
	System bool
}

// NodeSpec is one node observation. Pool is the resolved node-pool label;
// when empty, Labels is consulted with Config.NodePoolLabels.
type NodeSpec struct {
	Name   string
	Pool   string
	Labels map[string]string
}

// WorkloadSpec is one workload observation.
type WorkloadSpec struct {
	Namespace string
	Kind      string
	Name      string
	UID       string
}

// Ref returns the workload reference.
func (s WorkloadSpec) Ref() WorkloadRef {
	return WorkloadRef{Namespace: s.Namespace, Kind: s.Kind, Name: s.Name, UID: s.UID}
}

// PodSpec is one pod observation. A zero Workload means the pod is bare and
// goes in the district's loose-pods row. Ordinal, when non-nil, overrides the
// ordinal parsed from a StatefulSet pod name.
type PodSpec struct {
	Namespace string
	Name      string
	UID       string
	Workload  WorkloadRef
	Node      string
	Ordinal   *int
}

// Ref returns the pod reference.
func (s PodSpec) Ref() PodRef {
	return PodRef{Namespace: s.Namespace, Name: s.Name, UID: s.UID}
}

type rowState struct {
	owner string // workload key; empty means free
}

type podState struct {
	ref       PodRef
	firstSeen uint64
	workload  string
	node      string
	ordinal   *int
	row       int
	column    int
	placed    bool
	reason    string
}

type workloadState struct {
	ref       WorkloadRef
	firstSeen uint64
	rows      []int // claim order; never sorted or compacted
	pods      map[string]*podState
	slots     map[int64]string // row/column -> pod key
}

type pendingState struct {
	since   time.Time
	reason  string
	retryAt time.Time
}

type districtState struct {
	name          string
	system        bool
	namespaceSeen bool
	class         PlotClass
	rect          Rect
	objectCount   int
	firstSeen     uint64
	rows          []rowState
	workloads     map[string]*workloadState
	lastMigration time.Time
	hasMigrated   bool
	pending       *pendingState
}

func (d *districtState) workload(key string) *workloadState {
	return d.workloads[key]
}

func (d *districtState) usedRows() int {
	used := 0
	for _, row := range d.rows {
		if row.owner != "" {
			used++
		}
	}
	return used
}

func (d *districtState) freeRows() int {
	return len(d.rows) - d.usedRows()
}

type poolState struct {
	name      string
	firstSeen uint64
	rows      []int
}

type nodeState struct {
	name      string
	pool      string
	firstSeen uint64
	row       int
	column    int
	yardIndex int
}

type yardState struct {
	right     int
	top       int
	width     int
	footprint int
	gap       int
	rows      []*yardRow
	pools     map[string]*poolState
	poolOrder []string
	nodes     map[string]*nodeState
}

type yardRow struct {
	index int
	pool  string
	// owners[column] is the node name occupying that slot.
	owners []string
}

func (y *yardState) rowCapacity() int {
	if y.width < y.footprint {
		return 0
	}
	return (y.width-y.footprint)/(y.footprint+y.gap) + 1
}

func (y *yardState) bottom() int {
	bottom := y.top
	for _, row := range y.rows {
		if b := rowY(y, row.index) + y.footprint; b > bottom {
			bottom = b
		}
	}
	return bottom
}

func rowY(y *yardState, index int) int {
	return y.top + index*(y.footprint+y.gap)
}

// EventKind names a layout event.
type EventKind string

const (
	// EventOverflow records a district migration to a larger plot.
	EventOverflow EventKind = "overflow"
)

// Event is a user-visible layout change. Overflow events are also sent to the
// configured Announcer so the render/chat layer can announce them in game.
type Event struct {
	Kind      EventKind `json:"kind"`
	Namespace string    `json:"namespace"`
	From      PlotClass `json:"from,omitempty"`
	To        PlotClass `json:"to,omitempty"`
	Reason    string    `json:"reason"`
	At        time.Time `json:"at"`
	Message   string    `json:"message"`
}

// Pending describes an overflow migration waiting for its rate-limit window
// (or, for an XL district, a larger plot that does not exist).
type Pending struct {
	Namespace string    `json:"namespace"`
	Reason    string    `json:"reason"`
	Since     time.Time `json:"since"`
	RetryAt   time.Time `json:"retry_at,omitempty"`
}

// RowLayout is one workload row inside a district. Header is the reserved
// zone at the start of the row; Slots is the number of pod slots.
type RowLayout struct {
	Index    int    `json:"index"`
	Rect     Rect   `json:"rect"`
	Header   Rect   `json:"header"`
	Slots    int    `json:"slots"`
	Workload string `json:"workload,omitempty"`
}

// PodPlacement is one pod's assigned slot. Placed is false while an overflow
// migration is deferred; Row/Column/Rect are then zero.
type PodPlacement struct {
	Namespace string      `json:"namespace"`
	Name      string      `json:"name"`
	UID       string      `json:"uid,omitempty"`
	Workload  WorkloadRef `json:"workload"`
	Node      string      `json:"node,omitempty"`
	Row       int         `json:"row"`
	Column    int         `json:"column"`
	Rect      Rect        `json:"rect"`
	Pos       Position    `json:"pos"`
	Placed    bool        `json:"placed"`
	Reason    string      `json:"reason,omitempty"`
}

// WorkloadLayout is a workload and its claimed rows/pods.
type WorkloadLayout struct {
	Ref       WorkloadRef    `json:"ref"`
	FirstSeen uint64         `json:"first_seen"`
	Rows      []int          `json:"rows"`
	Pods      []PodPlacement `json:"pods"`
}

// DistrictLayout is one namespace's plot and everything placed in it.
type DistrictLayout struct {
	Namespace     string           `json:"namespace"`
	System        bool             `json:"system"`
	NamespaceSeen bool             `json:"namespace_seen"`
	Class         PlotClass        `json:"class"`
	Rect          Rect             `json:"rect"`
	Inner         Rect             `json:"inner"`
	Warehouse     Rect             `json:"warehouse"`
	Rows          []RowLayout      `json:"rows"`
	Workloads     []WorkloadLayout `json:"workloads"`
	ObjectCount   int              `json:"object_count"`
	FirstSeen     uint64           `json:"first_seen"`
	LastMigration *time.Time       `json:"last_migration,omitempty"`
	Pending       *Pending         `json:"pending,omitempty"`
}

// NodePlacement is one node's slot in the Node Yard.
type NodePlacement struct {
	Name      string   `json:"name"`
	Pool      string   `json:"pool"`
	FirstSeen uint64   `json:"first_seen"`
	Row       int      `json:"row"`
	Column    int      `json:"column"`
	YardIndex int      `json:"yard_index"`
	Rect      Rect     `json:"rect"`
	Pos       Position `json:"pos"`
}

// Snapshot is an immutable, deterministic view of a layout. Slices are sorted
// by first-seen order (with stable name tie-breakers), never by map iteration.
type Snapshot struct {
	Geography Geography        `json:"geography"`
	Districts []DistrictLayout `json:"districts"`
	Nodes     []NodePlacement  `json:"nodes"`
	Events    []Event          `json:"events"`
}
