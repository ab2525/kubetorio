package floor

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/render"
)

var updateGolden = flag.Bool("update", false, "update golden files")

func emptyFloor() *Snapshot {
	s := &Snapshot{Project: "RAD", At: time.Date(2026, 12, 23, 6, 30, 0, 0, time.UTC), Items: []Item{}}
	for _, p := range plots {
		s.Stations = append(s.Stations, Station{ID: p.id, Label: p.label})
	}
	return s
}

// crowdedFloor has 500 items, more workers than fit at build, a belt over its
// cap, a move that skips a station, work sent back, and a move to the desk.
func crowdedFloor() *Snapshot {
	s := emptyFloor()
	states := []string{"working", "waiting", "stuck", "gone", "dancing"}
	for i, count := range []int{300, 80, 40, 60, 20} {
		s.Stations[i].Count = count
		for n := 0; n < count; n++ {
			id := len(s.Items)
			item := Item{
				Key: fmt.Sprintf("RAD-%d", id), Station: plots[i].id,
				Since:   s.At.Add(-time.Duration(id*37%500) * time.Minute),
				Blocked: id%7 == 0, NeedsPerson: id%11 == 0,
			}
			if item.Station == "build" && n < 14 {
				item.Worker = fmt.Sprintf("s-%02d", n)
				s.Workers = append(s.Workers, Worker{
					ID: item.Worker, Station: "build", Engine: "claude-code", State: states[n%len(states)], Item: item.Key,
				})
			}
			s.Items = append(s.Items, item)
		}
	}
	s.Stations[5].Count = 46
	s.Desk = &Desk{Waiting: 46, DecidedToday: 3, Budget: 8}
	s.Flows = []Flow{
		{"intake", "ready", 400}, {"ready", "build", 30}, {"ready", "review", 5},
		{"build", "review", 24}, {"review", "build", 6}, {"review", "ship", 12}, {"review", "desk", 50},
	}
	return s
}

func TestRenderGolden(t *testing.T) {
	example, err := Load(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	for name, snapshot := range map[string]*Snapshot{
		"empty": emptyFloor(), "example": example, "crowded": crowdedFloor(),
	} {
		t.Run(name, func(t *testing.T) {
			// One op per line keeps the crowded floor's diff readable.
			var got bytes.Buffer
			for _, op := range Render("floor", snapshot).Ops() {
				line, err := json.Marshal(op)
				if err != nil {
					t.Fatal(err)
				}
				got.Write(append(line, '\n'))
			}
			path := "testdata/" + name + ".golden.jsonl"
			if *updateGolden {
				if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/floor -run TestRenderGolden -update)", err)
			}
			gotLines, wantLines := strings.Split(got.String(), "\n"), strings.Split(string(want), "\n")
			for i := 0; i < len(gotLines) && i < len(wantLines); i++ {
				if gotLines[i] != wantLines[i] {
					t.Fatalf("%s:%d\ngot  %s\nwant %s", path, i+1, gotLines[i], wantLines[i])
				}
			}
			if len(gotLines) != len(wantLines) {
				t.Fatalf("%s: %d lines, want %d", path, len(gotLines), len(wantLines))
			}
		})
	}
}

func TestRenderIgnoresListOrder(t *testing.T) {
	s := crowdedFloor()
	// Entries that disagree about the same thing must not depend on order either.
	s.Stations = append(s.Stations, Station{ID: "build", Label: "Other", Count: 40})
	s.Items = append(s.Items, s.Items[0])
	s.Items[0].NeedsPerson = !s.Items[0].NeedsPerson
	s.Workers = append(s.Workers, s.Workers[0])
	s.Workers[0].State = "stuck"
	want := Render("floor", s)
	random := rand.New(rand.NewSource(1))
	for i := 0; i < 20; i++ {
		random.Shuffle(len(s.Stations), func(i, j int) { s.Stations[i], s.Stations[j] = s.Stations[j], s.Stations[i] })
		random.Shuffle(len(s.Items), func(i, j int) { s.Items[i], s.Items[j] = s.Items[j], s.Items[i] })
		random.Shuffle(len(s.Workers), func(i, j int) { s.Workers[i], s.Workers[j] = s.Workers[j], s.Workers[i] })
		random.Shuffle(len(s.Flows), func(i, j int) { s.Flows[i], s.Flows[j] = s.Flows[j], s.Flows[i] })
		s.At = s.At.Add(time.Second)
		if !reflect.DeepEqual(Render("floor", s), want) {
			t.Fatal("the same floor in another order gave another world")
		}
	}
}

// One more ticket at a station may change that station only, and no plot.
func TestRenderKeepsOtherStationsStill(t *testing.T) {
	for name, s := range map[string]*Snapshot{"empty": emptyFloor(), "crowded": crowdedFloor()} {
		before := Render("floor", s)
		for i, p := range plots {
			more := *s
			more.Stations = append([]Station(nil), s.Stations...)
			more.Stations[i].Count++
			more.Items = append([]Item{{Key: "RAD-999", Station: p.id}}, s.Items...)
			after := Render("floor", &more)

			for j, zone := range after.Zones {
				if zone.Rect != before.Zones[j].Rect {
					t.Fatalf("%s: a ticket at %s moved %s", name, p.id, zone.ID)
				}
			}
			if !reflect.DeepEqual(others(after, p.id), others(before, p.id)) {
				t.Fatalf("%s: a ticket at %s changed another station", name, p.id)
			}
		}
	}
}

// others is every op that does not belong to the station's own zone or pile.
func others(world render.World, station string) []protocol.Op {
	var ops []protocol.Op
	for _, op := range world.Ops() {
		switch op := op.(type) {
		case protocol.ZoneUpsert:
			if op.ID == "station/"+station {
				continue
			}
		case protocol.EntUpsert:
			if strings.HasPrefix(op.Key, "item/"+station+"/") {
				continue
			}
		}
		ops = append(ops, op)
	}
	return ops
}

// Everything stands inside a plot or, for belts, between two, and no two
// things share a tile.
func TestRenderFitsItsPlots(t *testing.T) {
	s := crowdedFloor()
	for n := 0; n < 2*WorkerCap; n++ {
		for _, p := range plots {
			s.Workers = append(s.Workers, Worker{ID: fmt.Sprint(n), Station: p.id})
			for i := 0; i < ItemCap/WorkerCap; i++ {
				s.Items = append(s.Items, Item{Station: p.id})
			}
		}
	}
	world := Render("floor", s)
	size := map[string]float64{"kt-belt": 1, "kt-chest-config": 1, "kt-chest-secret": 1, "kt-pod-2": 3, "kt-service-hub": 4}
	taken := map[[2]float64]string{}
	for _, entity := range world.Entities {
		half := size[entity.Proto] / 2
		if half == 0 {
			t.Fatalf("no size for %s", entity.Proto)
		}
		x0, y0 := entity.Pos.X-half, entity.Pos.Y-half
		inside := 0
		for _, zone := range world.Zones {
			r := zone.Rect
			if x0 > r.X && y0 > r.Y && x0+2*half < r.X+r.W && y0+2*half < r.Y+r.H {
				inside++
			}
		}
		if (inside == 1) == (entity.Proto == "kt-belt") {
			t.Fatalf("%s at %+v is inside %d plots", entity.Key, entity.Pos, inside)
		}
		for x := x0; x < x0+2*half; x++ {
			for y := y0; y < y0+2*half; y++ {
				if other := taken[[2]float64{x, y}]; other != "" {
					t.Fatalf("%s and %s share tile %v,%v", entity.Key, other, x, y)
				}
				taken[[2]float64{x, y}] = entity.Key
			}
		}
	}
}

func TestRenderBeltsFollowFlows(t *testing.T) {
	riding := map[string]int{}
	for _, load := range Render("floor", crowdedFloor()).Loads {
		if len(load.Items) > beltTileCap {
			t.Fatalf("%s carries %d items", load.Key, len(load.Items))
		}
		riding[strings.Split(load.Key, "/")[1]] += len(load.Items)
	}
	want := map[string]int{
		"intake-ready": BeltCap, "ready-build": 35, "build-review": 29, "review-ship": 12,
		"ready-intake": 0, "build-ready": 0, "review-build": 6, "ship-review": 0,
	}
	if !reflect.DeepEqual(riding, want) {
		t.Fatalf("belts carry %v, want %v", riding, want)
	}
}
