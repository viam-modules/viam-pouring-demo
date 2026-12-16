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

	// A slightly tilted tag doesn't move the floor height.
	obs.R = [3][3]float64{{1, 0, 0}, {0, -math.Cos(0.05), math.Sin(0.05)}, {0, -math.Sin(0.05), -math.Cos(0.05)}}
	sp, _ = cfg.HoleSpot(obs, 1)
	if !near(sp.Base.Z, 0) {
		t.Fatal(sp)
	}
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
