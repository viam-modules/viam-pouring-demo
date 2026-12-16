package fridge

import (
	"math"
	"path/filepath"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestHoleNames(t *testing.T) {
	for _, n := range []string{"R1C1", "R2C10", "R12C3"} {
		r, c, ok := ParseHoleName(n)
		if !ok || HoleName(r, c) != n {
			t.Fatal(n, r, c, ok)
		}
	}
	for _, n := range []string{"", "stage", "R1", "C1", "R01C1", "R1C1x", "r1c1", "R1C1 "} {
		if _, _, ok := ParseHoleName(n); ok {
			t.Fatal("should not parse", n)
		}
	}
}

func TestHoleCenter(t *testing.T) {
	g := GridConfig{
		Plate:       PlateFrame{X: -250, Y: -200},
		FirstHole:   XY{X: 60, Y: 60},
		Rows:        3,
		Cols:        5,
		ColPitchMm:  110,
		RowPitchMm:  100,
		BottleBaseZ: 12,
		CoverTopZ:   260,
	}
	p, err := g.HoleCenter(1, 1)
	if err != nil || !near(p.X, -190) || !near(p.Y, -140) || p.Z != 12 {
		t.Fatal(p, err)
	}
	p, _ = g.HoleCenter(3, 5)
	if !near(p.X, -250+60+4*110) || !near(p.Y, -200+60+2*100) {
		t.Fatal(p)
	}
	if _, err := g.HoleCenter(4, 1); err == nil {
		t.Fatal("outside grid")
	}
	if _, err := g.HoleCenter(1, 0); err == nil {
		t.Fatal("outside grid")
	}

	// Staggered rows.
	g.EvenRowOffsetMm = 55
	p, _ = g.HoleCenter(2, 1)
	if !near(p.X, -250+60+55) || !near(p.Y, -200+160) {
		t.Fatal(p)
	}

	// Plate rotated 90 degrees: plate +X is world +Y, plate +Y is world -X.
	g.EvenRowOffsetMm = 0
	g.Plate.ThetaDeg = 90
	p, _ = g.HoleCenter(1, 2)
	if !near(p.X, -250-60) || !near(p.Y, -200+170) {
		t.Fatal(p)
	}
}

func TestGridSlotsAndCarryHeight(t *testing.T) {
	cfg := testConfig()
	cfg.Grid.Rows, cfg.Grid.Cols = 2, 3
	cfg.Grid.DisabledHoles = []string{"R1C2"}
	cfg.Grid.CoverTopZ = 260
	cfg.Layout = map[string]string{"R1C1": "red"}
	got := cfg.SlotNames()
	want := []string{"R1C1", "R1C3", "R2C1", "R2C2", "R2C3"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatal(got)
		}
	}
	if _, ok := cfg.Spot("R1C2"); ok {
		t.Fatal("disabled hole has a spot")
	}
	spot, ok := cfg.Spot("R2C3")
	if !ok || !near(spot.Base.X, -300+200) || !near(spot.Base.Y, 200) {
		t.Fatal(spot, ok)
	}

	// Lift until the base is 20 mm above the cover by default.
	bev := Beverage{BottleHeightMm: 298}
	if h := cfg.HoverPoint(spot, bev); !near(h.Z, 260+20+298-35) {
		t.Fatal(h)
	}
	cfg.CarryClearanceMm = 50
	if h := cfg.HoverPoint(spot, bev); !near(h.Z, 260+50+298-35) {
		t.Fatal(h)
	}
}

func TestRestock(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	if err := m.Restock(map[string]string{"R4C1": "white", "R1C1": ""}); err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	if s.Locations["R4C1"] != "white" || s.Locations["R1C1"] != "" || s.Locations["R2C1"] != "white" {
		t.Fatal(s.Locations)
	}
	if err := m.Restock(map[string]string{"stage": "red"}); err == nil {
		t.Fatal("stage is not a hole")
	}
	if err := m.Restock(map[string]string{"R9C1": "red"}); err == nil {
		t.Fatal("outside grid")
	}
}
