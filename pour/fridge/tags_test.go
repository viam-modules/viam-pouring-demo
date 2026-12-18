package fridge

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func rotZ(deg float64, r [3][3]float64) [3][3]float64 {
	a := deg * math.Pi / 180
	z := [3][3]float64{{math.Cos(a), -math.Sin(a), 0}, {math.Sin(a), math.Cos(a), 0}, {0, 0, 1}}
	var out [3][3]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			for k := 0; k < 3; k++ {
				out[i][j] += z[i][k] * r[k][j]
			}
		}
	}
	return out
}

func TestHoleNames(t *testing.T) {
	for _, n := range []string{"T0-1", "T4-4", "T12-3"} {
		id, h, ok := ParseHoleName(n)
		if !ok || HoleName(id, h) != n {
			t.Fatal(n)
		}
	}
	for _, n := range []string{"", "stage", "T0", "T0-", "R1C1", "T00-1", "T0-1x", "t0-1"} {
		if _, _, ok := ParseHoleName(n); ok {
			t.Fatal("should not parse", n)
		}
	}
}

func TestHoleSpotFromTag(t *testing.T) {
	cfg := testConfig()
	obs := TileObservation{TagID: 0, Pos: Point{-300, 250, 165.1}, R: flatTag}
	// Hole 1 is top-left as the tag reads; the tag's top faces world +y.
	sp, err := cfg.HoleSpot(obs, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !near(sp.Base.X, -357.15) || !near(sp.Base.Y, 316.675) || !near(sp.Base.Z, 0) || sp.Name != "T0-1" {
		t.Fatal(sp)
	}
	sp, _ = cfg.HoleSpot(obs, 4) // bottom-right
	if !near(sp.Base.X, -242.85) || !near(sp.Base.Y, 183.325) {
		t.Fatal(sp)
	}
	if _, err := cfg.HoleSpot(obs, 5); err == nil {
		t.Fatal("no hole 5")
	}

	// The tile turned 30 degrees: the offsets turn with it.
	obs.R = rotZ(30, flatTag)
	sp, _ = cfg.HoleSpot(obs, 1)
	a := 30 * math.Pi / 180
	ox, oy := -57.15, 66.675 // hole 1 offset in world axes before turning
	wantX := -300 + ox*math.Cos(a) - oy*math.Sin(a)
	wantY := 250 + ox*math.Sin(a) + oy*math.Cos(a)
	if !near(sp.Base.X, wantX) || !near(sp.Base.Y, wantY) {
		t.Fatal(sp, wantX, wantY)
	}

	// A tilted reading (10 deg about the tag's x axis) doesn't move the holes
	// or the floor height: only the heading is used.
	tilt := 10 * math.Pi / 180
	obs.R = [3][3]float64{{1, 0, 0}, {0, -math.Cos(tilt), math.Sin(tilt)}, {0, -math.Sin(tilt), -math.Cos(tilt)}}
	sp, _ = cfg.HoleSpot(obs, 1)
	if !near(sp.Base.X, -357.15) || !near(sp.Base.Y, 316.675) || !near(sp.Base.Z, 0) {
		t.Fatal(sp)
	}

	// vino1's real reading of tag 0 (world frame, 2026-12-16): tilted about
	// 10 deg. The holes should still be 88 mm from the tag in a square
	// pattern 114.3 x 133.35 mm.
	obs = TileObservation{TagID: 0, Pos: Point{-393.521, -50.177, -115.697}, R: [3][3]float64{
		{0.0847, -0.9963, -0.0089},
		{-0.9815, -0.0820, -0.1733},
		{0.1720, 0.0234, -0.9848},
	}}
	if _, err := cfg.CombineSamples(0, samples(5, obs.Pos, obs.R), time.Now()); err != nil {
		t.Fatal("vino1's reading should pass the default checks:", err)
	}
	h1, _ := cfg.HoleSpot(obs, 1)
	h2, _ := cfg.HoleSpot(obs, 2)
	h3, _ := cfg.HoleSpot(obs, 3)
	if d := math.Hypot(h2.Base.X-h1.Base.X, h2.Base.Y-h1.Base.Y); math.Abs(d-114.3) > 1e-6 {
		t.Fatal("columns", d)
	}
	if d := math.Hypot(h3.Base.X-h1.Base.X, h3.Base.Y-h1.Base.Y); math.Abs(d-133.35) > 1e-6 {
		t.Fatal("rows", d)
	}
	if !near(h1.Base.Z, -115.697-165.1) {
		t.Fatal(h1)
	}
	t.Logf("vino1 holes: T0-1 (%.1f, %.1f) T0-2 (%.1f, %.1f) T0-3 (%.1f, %.1f) base z %.1f",
		h1.Base.X, h1.Base.Y, h2.Base.X, h2.Base.Y, h3.Base.X, h3.Base.Y, h1.Base.Z)
}

func samples(n int, pos Point, r [3][3]float64) []TagSample {
	out := []TagSample{}
	for i := 0; i < n; i++ {
		out = append(out, TagSample{Pos: pos, R: r})
	}
	return out
}

func TestCombineSamples(t *testing.T) {
	cfg := testConfig()
	now := time.Now()
	p := Point{-300, 250, 165.1}

	s := samples(4, p, flatTag)
	s = append(s, TagSample{Pos: Point{-301, 251, 165.1}, R: rotZ(1, flatTag)})
	obs, err := cfg.CombineSamples(0, s, now)
	if err != nil {
		t.Fatal(err)
	}
	if !near(obs.Pos.X, -300.2) || !near(obs.Pos.Y, 250.2) || obs.Samples != 5 {
		t.Fatal(obs)
	}
	// still a rotation
	x, y := col(obs.R, 0), col(obs.R, 1)
	if !near(norm(x), 1) || !near(norm(y), 1) || !near(x[0]*y[0]+x[1]*y[1]+x[2]*y[2], 0) {
		t.Fatal(obs.R)
	}

	// Seen in only 2 of 5.
	if _, err := cfg.CombineSamples(0, samples(2, p, flatTag), now); err == nil {
		t.Fatal("too few samples")
	}
	// Face-up tag reported as face-down (camera frame upside down): reject.
	upside := [3][3]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
	if _, err := cfg.CombineSamples(0, samples(5, p, upside), now); err == nil {
		t.Fatal("tilt should be rejected")
	}
	// Readings 10 mm apart.
	s = samples(4, p, flatTag)
	s = append(s, TagSample{Pos: Point{-310, 250, 165.1}, R: flatTag})
	if _, err := cfg.CombineSamples(0, s, now); err == nil {
		t.Fatal("spread should be rejected")
	}
}

func TestObserveFailureMovesNothing(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{observeErr: errors.New("tag not seen")}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	expect(t, r.calls, "observe 0")
	s := m.Snapshot()
	if s.Staged() != "red" || s.Locations["T0-2"] != "white" || s.Transit != nil || s.Fault != "" {
		t.Fatalf("%+v", s)
	}
}

func TestTagCache(t *testing.T) {
	cfg := testConfig()
	cfg.TagCacheSec = 600
	m, c := newTestManager(t, cfg, filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	for _, id := range []string{"white", "water"} {
		if err := m.Select(id); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Step(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		c.t = c.t.Add(time.Minute)
	}
	if r.observes != 1 {
		t.Fatal("second session should reuse the cached look", r.observes)
	}
	c.t = c.t.Add(time.Hour)
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if r.observes != 2 {
		t.Fatal("stale look should be refreshed", r.observes)
	}
}

func TestRecoverToHoleLooksIfNeeded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Transit = &Transit{Beverage: "red", From: Stage, To: "T0-4", Phase: PhaseCarrying}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{holding: true}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "observe 0", "carry T0-4", "release T0-4")
	if m.Snapshot().Locations["T0-4"] != "red" {
		t.Fatal(m.Snapshot().Locations)
	}
}

func TestObservePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	m, _ := newTestManager(t, testConfig(), path)
	obs, spots, err := m.Observe(context.Background(), &fakeRobot{}, 0)
	if err != nil || len(spots) != 4 || obs.TagID != 0 {
		t.Fatal(obs, spots, err)
	}
	m2, _ := newTestManager(t, testConfig(), path)
	if got, ok := m2.LastObservation(0); !ok || !near(got.Pos.X, -300) {
		t.Fatal(got, ok)
	}
}

// TestTiltedFloorVino1 reproduces the grip that was checked by hand on
// vino1 on 2026-12-17: tag 0 read from the arm, floor tilted 7.125 deg
// (low toward +X), tile correction -15 mm X. The gripper closed on Martha's
// (300 mm) in T0-4 at (-433.7, -102.5, 176.6) with this axis.
func TestTiltedFloorVino1(t *testing.T) {
	cfg := testConfig()
	cfg.CoverTopAboveFloorMm = 134.0
	cfg.FloorTiltDeg = 7.125
	cfg.FloorTiltAzimuthDeg = 0
	cfg.Tiles[0].CorrectionMm = Point{X: -15}

	xa := Point{6.091, -98.677, 15.023}.unit()
	ya := Point{-99.313, -4.484, 10.808}.unit()
	za := Point{xa.Y*ya.Z - xa.Z*ya.Y, xa.Z*ya.X - xa.X*ya.Z, xa.X*ya.Y - xa.Y*ya.X}
	obs := TileObservation{TagID: 0, Pos: Point{-372.400, -41.303, 38.753}, R: [3][3]float64{
		{xa.X, ya.X, za.X}, {xa.Y, ya.Y, za.Y}, {xa.Z, ya.Z, za.Z},
	}}

	sp, err := cfg.HoleSpot(obs, 4)
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.GripPoint(sp, Beverage{BottleHeightMm: 300})
	if math.Abs(g.X-(-433.7)) > 0.5 || math.Abs(g.Y-(-102.5)) > 0.5 || math.Abs(g.Z-176.6) > 0.5 {
		t.Fatalf("grip %+v", g)
	}
	ax := cfg.BottleAxis()
	if !near(ax.X, math.Sin(7.125*math.Pi/180)) || !near(ax.Y, 0) {
		t.Fatal(ax)
	}
	// Hover is straight up the bottle's axis from the grip point.
	h := cfg.HoverPoint(sp, Beverage{BottleHeightMm: 300})
	d := h.sub(g)
	if c := d.dot(ax) / d.norm(); math.Abs(c-1) > 1e-9 || d.norm() < cfg.ApproachClearance()-1e-9 {
		t.Fatalf("hover %+v not along the axis from %+v", h, g)
	}
	// Back holes sit higher on the slope than front holes.
	front, _ := cfg.HoleSpot(obs, 2)
	if sp.Base.Z-front.Base.Z < 15 {
		t.Fatalf("T0-4 base %.1f vs T0-2 %.1f", sp.Base.Z, front.Base.Z)
	}
	// The stage stays upright.
	if st := cfg.StageSpot(); st.Axis != Up {
		t.Fatal(st)
	}
}

// TestLiftClearsOtherBottles: on vino1 the 8 in walls are lower than the
// 315 mm Saratoga necks, so the lift must clear the bottles, not just the
// walls (2026-12-17: the bottle was carried below the neighbors' caps).
func TestLiftClearsOtherBottles(t *testing.T) {
	cfg := testConfig()
	cfg.Beverages = append(cfg.Beverages, BeverageConfig{ID: "saratoga", BottleHeightMm: 315})
	cfg.CoverTopAboveFloorMm = 134.0
	cfg.WallTopAboveFloorMm = 203.2
	cfg.FloorTiltDeg = 7.125
	if err := cfg.Validate(298); err != nil {
		t.Fatal(err)
	}
	obs := TileObservation{TagID: 0, Pos: Point{-372.4, -41.3, 38.753}, R: flatTag}
	sp, _ := cfg.HoleSpot(obs, 4)
	ax := cfg.BottleAxis()
	// highest top among the tile's holes for a 315 mm bottle
	top := -1e9
	for h := 1; h <= 4; h++ {
		s, _ := cfg.HoleSpot(obs, h)
		top = math.Max(top, s.Base.Add(ax.Scale(315)).Z)
	}
	if !near(sp.ClearZ, top) {
		t.Fatalf("clear %.1f, want tallest top %.1f", sp.ClearZ, top)
	}
	walls := obs.Pos.Z - 134.0 + 203.2
	if sp.ClearZ <= walls {
		t.Fatal("bottle tops should be higher than the walls here")
	}
	// Lifting Martha's (300) to the hover point puts its base 20 mm above that.
	bev := Beverage{BottleHeightMm: 300}
	h := cfg.HoverPoint(sp, bev)
	lifted := sp.Base.Add(h.sub(cfg.GripPoint(sp, bev)))
	if lifted.Z < top+20-1e-6 {
		t.Fatalf("lifted base %.1f, want >= %.1f", lifted.Z, top+20)
	}
}

func TestTwoStageLiftFarHole(t *testing.T) {
	c := &Config{
		CoverTopAboveFloorMm: 136.5,
		CarryClearanceMm:     40,
		CarryPullInMm:        Point{X: 80, Y: 5, Z: 999},
	}
	bev := Beverage{ID: "b", BottleHeightMm: 315}
	// A vertical hole whose cover top is at z 71.7 (the vino1 wedge setup).
	s := Spot{
		Name:   "T0-3",
		Base:   Point{X: -473.6, Y: -25.2, Z: 71.7 - 136.5},
		ClearZ: 71.7 - 136.5 + 315, // tallest bottle top
		HoleZ:  71.7,
		Axis:   Up,
	}
	grip := c.GripPoint(s, bev)
	lift := c.LiftPoint(s, bev)
	hover := c.HoverPoint(s, bev)
	carry := c.CarryPoint(s, bev)

	// Lift: base just clears cover top + clearance, straight above the grip.
	if lift.X != grip.X || lift.Y != grip.Y {
		t.Fatalf("lift not above grip: %+v vs %+v", lift, grip)
	}
	if base := lift.Z - (grip.Z - s.Base.Z); math.Abs(base-(71.7+40)) > 1e-6 {
		t.Fatalf("lifted base at %v, want %v", base, 71.7+40)
	}
	if lift.Z >= hover.Z-1 {
		t.Fatalf("lift %v should be well below hover %v", lift.Z, hover.Z)
	}
	// Carry: hover height, pulled in horizontally only.
	if carry.Z != hover.Z || carry.X != hover.X+80 || carry.Y != hover.Y+5 {
		t.Fatalf("carry %+v hover %+v", carry, hover)
	}
	if !c.TwoStage(s, bev) {
		t.Fatal("expected two-stage")
	}

	// The stage (no HoleZ) is a single straight move, never pulled in.
	st := s
	st.HoleZ = 0
	if c.LiftPoint(st, bev) != c.HoverPoint(st, bev) || c.CarryPoint(st, bev) != c.HoverPoint(st, bev) || c.TwoStage(st, bev) {
		t.Fatal("stage should be single-stage")
	}

	// Lift never goes past the hover, and at least the approach clearance.
	low := s
	low.HoleZ = s.Base.Z - 500
	if d := c.LiftPoint(low, bev).Z - grip.Z; math.Abs(d-c.ApproachClearance()) > 1e-6 {
		t.Fatalf("lift above grip %v, want approach %v", d, c.ApproachClearance())
	}
	high := s
	high.HoleZ = s.ClearZ + 100
	if c.LiftPoint(high, bev) != c.HoverPoint(high, bev) {
		t.Fatal("lift capped at hover")
	}
}

func TestHoleSpotSetsHoleZ(t *testing.T) {
	c := testConfig()
	obs := TileObservation{TagID: 0, Pos: Point{-390, -80, 71.7}, R: flatTag}
	s, err := c.HoleSpot(obs, 3)
	if err != nil {
		t.Fatal(err)
	}
	if s.HoleZ != 71.7 {
		t.Fatalf("HoleZ %v", s.HoleZ)
	}
}

func TestPlaceDropAt(t *testing.T) {
	c := &Config{}
	hole := Spot{Name: "T0-1", HoleZ: 70}
	stage := Spot{Name: Stage}
	if c.PlaceDropAt(hole) != 3 || c.PlaceDropAt(stage) != 3 {
		t.Fatal("defaults")
	}
	d := -7.0
	c.HolePlaceDropMm = &d
	if c.PlaceDropAt(hole) != -7 || c.PlaceDropAt(stage) != 3 {
		t.Fatal("hole override only applies to holes")
	}
	if c.SlowPlace() != 40 {
		t.Fatal("slow default")
	}
	c.SlowPlaceMm = -1
	if c.SlowPlace() != 0 {
		t.Fatal("slow off")
	}
	bad := -31.0
	c2 := testConfig()
	c2.HolePlaceDropMm = &bad
	if c2.Validate(300) == nil {
		t.Fatal("expected validation error")
	}
}

func TestTravelSpeed(t *testing.T) {
	c := testConfig()
	if c.TravelSpeed() != 100 {
		t.Fatal(c.TravelSpeed())
	}
	c.TravelSpeedSetting = 70
	if c.TravelSpeed() != 70 {
		t.Fatal(c.TravelSpeed())
	}
	c.TravelSpeedSetting = 250
	if c.Validate(300) == nil {
		t.Fatal("expected error")
	}
}

func TestCheckHeading(t *testing.T) {
	c := testConfig()
	obs := TileObservation{TagID: 0, Pos: Point{-300, 250, 165.1}, R: flatTag}
	h := obs.HeadingDeg()
	tile := TileConfig{TagID: 0}
	if c.CheckHeading(tile, obs) != nil {
		t.Fatal("unset heading is not checked")
	}
	want := h + 20
	tile.HeadingDeg = &want
	if err := c.CheckHeading(tile, obs); err != nil {
		t.Fatal("20 deg off is within 30:", err)
	}
	// The tile put back turned round.
	obs.R = rotZ(180, flatTag)
	if c.CheckHeading(tile, obs) == nil {
		t.Fatal("expected a turned-round tile to fail")
	}
	// Wraps across +/-180.
	near := wrapDeg(obs.HeadingDeg() + 350)
	tile.HeadingDeg = &near
	if err := c.CheckHeading(tile, obs); err != nil {
		t.Fatal("10 deg across the wrap:", err)
	}
}

func TestTurnedTileFaultsAndIsNotStored(t *testing.T) {
	c := testConfig()
	h := TileObservation{R: flatTag}.HeadingDeg() // the right way round
	c.Tiles[0].HeadingDeg = &h
	m, _ := newTestManager(t, c, filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{tagR: ptrR(rotZ(180, flatTag))}
	if _, _, err := m.Observe(context.Background(), r, 0); err == nil {
		t.Fatal("expected a heading fault")
	}
	s := m.Snapshot()
	if s.Fault == "" {
		t.Fatal("expected fault")
	}
	if _, ok := s.Tiles["0"]; ok {
		t.Fatal("a wrong-way reading must not be stored")
	}
}
