package floor

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/render"
)

// Ctx is the context name of the floor, and so names its surface. A cluster may
// not use it.
const Ctx = "factory-floor"

// Every station has a fixed plot, and its piles stop at a cap, so nothing
// that happens at one station can move another. All sizes are in tiles.
const (
	plotW, plotH = 44, 32
	stationsY    = -60 // the row ends above the plaza text at 0,-2
	beltTiles    = 12  // the gap between two plots

	// ItemCap is the most items drawn at one station.
	ItemCap     = 100
	itemColumns = 20
	// WorkerCap is the most workers drawn at one station: one row.
	WorkerCap = 10

	// The mod draws at most 8 items on a belt tile.
	beltTileCap = 8
	// BeltCap is the most moves one belt shows, one item each: a full belt.
	BeltCap = beltTiles * beltTileCap

	badgeBlocked     = "blocked"
	badgeNeedsPerson = "needs-person"
)

type plot struct {
	id, label string
	x, y      float64
	tint      protocol.Tint
	cargo     string // rides the belts between this station and the next
}

// plots are the stations in floor order, then the desk, standing apart.
var plots = []plot{
	{"intake", "Intake", -134, stationsY, protocol.Tint{R: 1, G: 0.8, B: 0.3, A: 1}, "blueprint"},
	{"ready", "Ready", -78, stationsY, protocol.Tint{R: 0.8, G: 0.5, B: 1, A: 1}, "blueprint"},
	{"build", "Build", -22, stationsY, protocol.Tint{R: 0.3, G: 0.7, B: 1, A: 1}, "electronic-circuit"},
	{"review", "Review", 34, stationsY, protocol.Tint{R: 1, G: 0.4, B: 0.3, A: 1}, "automation-science-pack"},
	{"ship", "Ship", 90, stationsY, protocol.Tint{R: 0.4, G: 0.9, B: 0.5, A: 1}, ""},
	{"desk", "Decision desk", -22, 8, protocol.Tint{R: 1, G: 1, B: 1, A: 1}, ""},
}

// Render draws the snapshot as the desired world of context ctx. It leaves
// out At, which changes on every write, so equal floors give equal worlds.
//
// Entity keys name a slot (item/build/000), not a ticket: a pile that moves
// up relabels its slots, and a repeated ticket cannot give a repeated key.
func Render(ctx string, s *Snapshot) render.World {
	world := render.World{Ctx: ctx, Label: strings.TrimSpace(s.Project + " factory floor")}
	add := func(key, proto string, x, y float64, label, status string, badges []string, tags map[string]string) {
		world.Entities = append(world.Entities, protocol.EntUpsert{
			Ctx: ctx, Key: key, Proto: proto, Pos: protocol.Position{X: x, Y: y},
			Label: label, Status: status, Badges: badges, Tags: tags,
		})
	}

	// The lists may come in any order. Items queue up oldest first.
	stations := sorted(s.Stations, func(a, b Station) int {
		return either(cmp.Compare(a.Count, b.Count), cmp.Compare(a.Label, b.Label))
	})
	items := sorted(s.Items, func(a, b Item) int {
		return either(a.Since.Compare(b.Since), cmp.Compare(a.Key, b.Key))
	})
	workers := sorted(s.Workers, func(a, b Worker) int { return cmp.Compare(a.ID, b.ID) })

	for _, p := range plots {
		pile, crew := 0, 0
		for _, item := range items {
			if item.Station != p.id {
				continue
			}
			if pile < ItemCap {
				proto, badges := "kt-chest-config", []string{}
				if item.Blocked {
					proto, badges = "kt-chest-secret", append(badges, badgeBlocked)
				}
				if item.NeedsPerson {
					badges = append(badges, badgeNeedsPerson)
				}
				add(fmt.Sprintf("item/%s/%03d", p.id, pile), proto,
					p.x+3.5+2*float64(pile%itemColumns), p.y+11.5+3*float64(pile/itemColumns),
					item.Key, "present", badges,
					map[string]string{"role": "item", "station": p.id, "item": item.Key, "worker": item.Worker})
			}
			pile++
		}
		for _, worker := range workers {
			if worker.Station != p.id {
				continue
			}
			if crew < WorkerCap {
				status, badges := workerLook(worker.State)
				label := worker.Engine + " " + worker.State
				if worker.Item != "" {
					label += " on " + worker.Item
				}
				add(fmt.Sprintf("worker/%s/%02d", p.id, crew), "kt-pod-2",
					p.x+4.5+4*float64(crew), p.y+5.5, label, status, badges,
					map[string]string{"role": "worker", "station": p.id, "item": worker.Item, "worker": worker.ID,
						"engine": worker.Engine, "state": worker.State})
			}
			crew++
		}

		// The station's own count is the real number. One the file leaves out
		// falls back to what stands there.
		label, count := p.label, pile
		if p.id == "desk" && s.Desk != nil {
			count = s.Desk.Waiting
		}
		for _, station := range stations {
			if station.ID == p.id {
				label, count = either(station.Label, p.label), station.Count
			}
		}
		label += fmt.Sprintf(": %d", count)
		if pile > ItemCap {
			label += fmt.Sprintf(" (%d shown)", ItemCap)
		}
		if crew > WorkerCap {
			label += fmt.Sprintf(", %d workers (%d shown)", crew, WorkerCap)
		}
		world.Zones = append(world.Zones, protocol.ZoneUpsert{
			Ctx: ctx, ID: "station/" + p.id, Kind: "station",
			Rect:  protocol.Rect{X: p.x, Y: p.y, W: plotW, H: plotH},
			Label: label, Tint: p.tint,
		})
		if p.id == "desk" && s.Desk != nil {
			badges := []string{}
			if s.Desk.Waiting > 0 {
				badges = append(badges, badgeNeedsPerson)
			}
			add("desk", "kt-service-hub", p.x+plotW/2, p.y+plotH-5,
				fmt.Sprintf("%d waiting, %d of %d decided today", s.Desk.Waiting, s.Desk.DecidedToday, s.Desk.Budget),
				"present", badges, map[string]string{"role": "desk"})
		}
	}

	// A belt each way between neighbours. A move that skips a station rides
	// every belt on its way. The desk stands apart and has no belt.
	row := plots[:len(plots)-1]
	position := func(id string) int {
		return slices.IndexFunc(row, func(p plot) bool { return p.id == id })
	}
	for i, p := range row[:len(row)-1] {
		next := row[i+1]
		forward, back := 0, 0
		for _, flow := range s.Flows {
			from, to := position(flow.From), position(flow.To)
			switch {
			case from < 0 || to < 0:
			case from <= i && to > i:
				forward += flow.Moved24h
			case to <= i && from > i:
				back += flow.Moved24h
			}
		}
		for _, belt := range []struct {
			from, to plot
			moved    int
			y        float64
			dir      int
		}{
			{p, next, forward, p.y + 12.5, 4},
			{next, p, back, p.y + 14.5, 12},
		} {
			moved := max(0, min(belt.moved, BeltCap))
			for tile := 0; tile < beltTiles; tile++ {
				key := fmt.Sprintf("belt/%s-%s/%02d", belt.from.id, belt.to.id, tile)
				world.Entities = append(world.Entities, protocol.EntUpsert{
					Ctx: ctx, Key: key, Proto: "kt-belt", Dir: belt.dir,
					Pos:   protocol.Position{X: p.x + plotW + float64(tile) + 0.5, Y: belt.y},
					Label: belt.from.label + " to " + belt.to.label, Status: "present", Badges: []string{},
					Tags: map[string]string{"role": "belt", "from": belt.from.id, "to": belt.to.id},
				})
				// Spread the items evenly over the belt's tiles.
				load := protocol.BeltLoad{Ctx: ctx, Key: key, Items: []string{}}
				for n := tile * moved / beltTiles; n < (tile+1)*moved/beltTiles; n++ {
					load.Items = append(load.Items, p.cargo)
				}
				world.Loads = append(world.Loads, load)
			}
		}
	}

	sort.Slice(world.Zones, func(i, j int) bool { return world.Zones[i].ID < world.Zones[j].ID })
	sort.Slice(world.Entities, func(i, j int) bool { return world.Entities[i].Key < world.Entities[j].Key })
	sort.Slice(world.Loads, func(i, j int) bool { return world.Loads[i].Key < world.Loads[j].Key })
	return world
}

// MarkOld makes world say, on the plaza and in large letters above every
// station, that it shows the floor as it was at since.
func MarkOld(world *render.World, since time.Time) {
	world.Label += ": OLD PICTURE, not updated since " + FormatTime(since)
	for i := range world.Zones {
		// The mod cuts a caption to the plot's width; this fits.
		world.Zones[i].Caption = "OLD since " + since.UTC().Format("Jan 2 15:04 UTC")
	}
}

// FormatTime writes a time the way the floor shows it.
func FormatTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// workerLook maps a worker's state to the machine statuses and badges the mod
// already draws: only a working one moves, and each other state has an icon.
func workerLook(state string) (string, []string) {
	switch state {
	case "working":
		return "running", []string{}
	case "waiting":
		return "running", []string{render.BadgeWaiting}
	case "stuck":
		return "failed", []string{render.BadgeFailed}
	case "gone":
		return "terminating", []string{render.BadgeTerminating}
	}
	return "unknown", []string{render.BadgeNotReady}
}

// sorted returns a copy of list in the order of compare. Entries that compare
// equal, such as a ticket listed twice, fall back to their printed form.
func sorted[T any](list []T, compare func(a, b T) int) []T {
	list = slices.Clone(list)
	slices.SortFunc(list, func(a, b T) int {
		if c := compare(a, b); c != 0 {
			return c
		}
		return cmp.Compare(fmt.Sprint(a), fmt.Sprint(b))
	})
	return list
}

// either returns a unless it is the zero value.
func either[T comparable](a, b T) T {
	var zero T
	if a != zero {
		return a
	}
	return b
}
