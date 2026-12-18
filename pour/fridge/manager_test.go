package fridge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testLogger struct{ t *testing.T }

func (l testLogger) Infof(f string, a ...interface{})  { l.t.Logf("INFO "+f, a...) }
func (l testLogger) Warnf(f string, a ...interface{})  { l.t.Logf("WARN "+f, a...) }
func (l testLogger) Errorf(f string, a ...interface{}) { l.t.Logf("ERROR "+f, a...) }

type fakeRobot struct {
	calls       []string
	holding     bool
	pickErr     error
	carryErr    error
	finishes    int
	observes    int
	observeErr  error
	raiseErr    error
	placeThetas []float64
	uncorkErr   error
	recorkErr   error
	tagR        *[3][3]float64
	alignErr    error
}

func (r *fakeRobot) Pick(ctx context.Context, from Spot, bev Beverage, others []Occupied) error {
	r.calls = append(r.calls, "pick "+from.Name+" "+bev.ID)
	for _, o := range others {
		if o.Spot.Name == from.Name {
			return fmt.Errorf("target %s listed as obstacle", from.Name)
		}
	}
	if r.pickErr != nil {
		return r.pickErr
	}
	r.holding = true
	return nil
}

func (r *fakeRobot) Carry(ctx context.Context, to Spot, bev Beverage, others []Occupied) error {
	r.calls = append(r.calls, "carry "+to.Name)
	r.placeThetas = append(r.placeThetas, to.GripThetaDeg)
	return r.carryErr
}

func (r *fakeRobot) Release(ctx context.Context, to Spot, bev Beverage, others []Occupied) error {
	r.calls = append(r.calls, "release "+to.Name)
	r.holding = false
	return nil
}

func (r *fakeRobot) Raise(ctx context.Context, s Spot, bev Beverage) error {
	r.calls = append(r.calls, "raise:"+s.Name)
	return r.raiseErr
}

func (r *fakeRobot) Align(ctx context.Context, bev Beverage, thetas []float64) error {
	r.calls = append(r.calls, fmt.Sprintf("align %s %v", bev.ID, thetas))
	return r.alignErr
}

func (r *fakeRobot) Uncork(ctx context.Context, bev Beverage) error {
	r.calls = append(r.calls, "uncork "+bev.ID)
	return r.uncorkErr
}

func (r *fakeRobot) Recork(ctx context.Context, bev Beverage) error {
	r.calls = append(r.calls, "recork "+bev.ID)
	return r.recorkErr
}

func (r *fakeRobot) IsHolding(ctx context.Context) (bool, error) { return r.holding, nil }

// flatTag is a tag lying face up, read with its top toward world +y: tag x
// along world +x, tag y (down as read) along world -y, tag z (into the tag)
// along world -z.
var flatTag = [3][3]float64{{1, 0, 0}, {0, -1, 0}, {0, 0, -1}}

func (r *fakeRobot) ObserveTag(ctx context.Context, tile TileConfig) ([]TagSample, error) {
	r.calls = append(r.calls, fmt.Sprintf("observe %d", tile.TagID))
	r.observes++
	if r.observeErr != nil {
		return nil, r.observeErr
	}
	out := []TagSample{}
	for i := 0; i < 5; i++ {
		rr := flatTag
		if r.tagR != nil {
			rr = *r.tagR
		}
		out = append(out, TagSample{Pos: Point{-300, 250, 165.1}, R: rr})
	}
	return out, nil
}
func (r *fakeRobot) Finish(ctx context.Context) error { r.finishes++; return nil }

// testConfig has one tile, tag 0, whose tag the fake robot sees at
// (-300, 250, 165.1) in the world, axis-aligned: holes T0-1..T0-4.
func testConfig() *Config {
	return &Config{
		Beverages: []BeverageConfig{
			{ID: "red", Name: "Pinot Noir"},
			{ID: "white", Name: "Sauvignon Blanc"},
			{ID: "water", Name: "Water", BottleHeightMm: 250},
		},
		Tiles:                []TileConfig{{TagID: 0, ObservePose: PoseConfig{X: -300, Y: 250, Z: 600}}},
		CoverTopAboveFloorMm: 165.1,
		TagTracker:           "tags",
		Layout:               map[string]string{"T0-1": "red", "T0-2": "white", "T0-3": "water"},
		Stage:                StageConfig{X: -100, Y: 500, Beverage: "red"},
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestManager(t *testing.T, cfg *Config, path string) (*Manager, *clock) {
	t.Helper()
	m, err := NewManager(cfg, 320, &Store{Path: path}, testLogger{t})
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	m.now = c.now
	return m, c
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("calls:\n got  %v\n want %v", got, want)
	}
}

func TestInitialStatePersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "fridge-state.json")
	m, _ := newTestManager(t, testConfig(), path)
	if m.Snapshot().Staged() != "red" {
		t.Fatalf("staged %q", m.Snapshot().Staged())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	// reload keeps it
	m2, _ := newTestManager(t, testConfig(), path)
	if m2.Snapshot().Locations["T0-2"] != "white" {
		t.Fatal(m2.Snapshot().Locations)
	}
}

func TestSwapReturnsStagedThenStagesChoice(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}

	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if !m.NeedsWork() {
		t.Fatal("should need work")
	}
	moved, err := m.Step(context.Background(), r)
	if err != nil || !moved {
		t.Fatal(moved, err)
	}
	// Initial staged red had no StagedFrom, so it goes to the first empty slot.
	// The tile is looked at once for the whole swap.
	expect(t, r.calls,
		"observe 0",
		"pick stage red", "carry T0-4", "release T0-4",
		"pick T0-2 white", "carry stage", "release stage")
	s := m.Snapshot()
	if s.Staged() != "white" || s.StagedFrom != "T0-2" || s.Desired != "" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
	if s.Locations["T0-4"] != "red" || s.Locations["T0-2"] != "" {
		t.Fatal(s.Locations)
	}
	if r.finishes != 1 {
		t.Fatal("finish", r.finishes)
	}

	// Next swap returns white to T0-2, where it came from.
	r.calls = nil
	if err := m.Select("water"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	// A new session looks again.
	expect(t, r.calls,
		"observe 0",
		"pick stage white", "carry T0-2", "release T0-2",
		"pick T0-3 water", "carry stage", "release stage")
	if m.NeedsWork() {
		t.Fatal("no more work expected")
	}
	b, _ := m.StagedBeverage()
	if b.BottleHeightMm != 250 {
		t.Fatal(b)
	}
}

func TestSelectStagedIsNoop(t *testing.T) {
	m, c := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	c.t = c.t.Add(10 * time.Minute)
	if err := m.Select("red"); err != nil {
		t.Fatal(err)
	}
	if m.NeedsWork() {
		t.Fatal("no work expected")
	}
	if !m.Snapshot().StagedSince.Equal(c.t) {
		t.Fatal("selecting the staged bottle should restart its timer")
	}
}

func TestSelectUnavailable(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	if err := m.SetLocation("T0-2", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Select("white"); err == nil {
		t.Fatal("expected unavailable")
	}
	if err := m.Select("nope"); err == nil {
		t.Fatal("expected unknown")
	}
}

func TestTimeoutReturnsBottle(t *testing.T) {
	m, c := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	m.state.StagedSince = c.t
	r := &fakeRobot{}

	c.t = c.t.Add(14 * time.Minute)
	if m.NeedsWork() {
		t.Fatal("too early")
	}
	if err := m.MarkServed(); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(14 * time.Minute) // 28 min after staging, 14 after the pour
	if m.NeedsWork() {
		t.Fatal("pour should have restarted the timer")
	}
	c.t = c.t.Add(time.Minute + time.Second)
	if !m.NeedsWork() {
		t.Fatal("should be expired")
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "observe 0", "pick stage red", "carry T0-4", "release T0-4")
	s := m.Snapshot()
	if s.Staged() != "" || s.LastServed != "red" {
		t.Fatalf("%+v", s)
	}
	if m.NeedsWork() {
		t.Fatal("nothing staged, no work")
	}

	// A guest arrives: EnsureStaged brings back the last served.
	r.calls = nil
	if err := m.EnsureStaged(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "observe 0", "pick T0-1 red", "carry stage", "release stage")
}

func TestRequestReturn(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	if err := m.RequestReturn(); err != nil {
		t.Fatal(err)
	}
	if !m.NeedsWork() {
		t.Fatal("return requested")
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "observe 0", "pick stage red", "carry T0-4", "release T0-4")
	s := m.Snapshot()
	if s.Staged() != "" || s.ReturnRequested || m.NeedsWork() {
		t.Fatalf("%+v", s)
	}
	if err := m.RequestReturn(); err == nil {
		t.Fatal("nothing staged")
	}
}

func TestNegativeTimeoutNeverReturns(t *testing.T) {
	cfg := testConfig()
	cfg.StagedTimeoutSec = -1
	m, c := newTestManager(t, cfg, filepath.Join(t.TempDir(), "s.json"))
	c.t = c.t.Add(24 * time.Hour)
	if m.NeedsWork() {
		t.Fatal("never expires")
	}
}

func writeState(t *testing.T, path string, mutate func(s *State)) {
	t.Helper()
	s := initialState(testConfig())
	mutate(s)
	if err := (&Store{Path: path}).Save(s); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverCarryingHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Locations["T0-2"] = ""
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhaseCarrying}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{holding: true}
	if !m.NeedsWork() {
		t.Fatal("needs recovery")
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "carry stage", "release stage")
	if s := m.Snapshot(); s.Staged() != "white" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverPickingNotHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhasePicking}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls)
	if s := m.Snapshot(); s.Locations["T0-2"] != "white" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverPickingHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhasePicking}
		s.Tiles = map[string]TileObservation{"0": {TagID: 0, Pos: Point{-300, 250, 165.1}, R: flatTag, Samples: 5}}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{holding: true}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "raise:T0-2", "carry stage", "release stage")
	if s := m.Snapshot(); s.Locations["T0-2"] != "" || s.Staged() != "white" {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverPickingHoldingUnknownTileFaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhasePicking}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{holding: true}
	_, _ = m.Step(context.Background(), r)
	// No known position to lift along: never carry blind out of a hole.
	if s := m.Snapshot(); s.Fault == "" || s.Transit == nil || len(r.calls) != 0 {
		t.Fatalf("%+v %v", s, r.calls)
	}
}

func TestRecoverReleasingNotHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Locations["T0-1"] = ""
		s.Transit = &Transit{Beverage: "red", From: Stage, To: "T0-1", Phase: PhaseReleasing}
	})
	m, _ := newTestManager(t, testConfig(), path)
	if _, err := m.Step(context.Background(), &fakeRobot{}); err != nil {
		t.Fatal(err)
	}
	if s := m.Snapshot(); s.Locations["T0-1"] != "red" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverCarryingLostFaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Locations["T0-1"] = ""
		s.Transit = &Transit{Beverage: "red", From: Stage, To: "T0-1", Phase: PhaseCarrying}
	})
	m, _ := newTestManager(t, testConfig(), path)
	if _, err := m.Step(context.Background(), &fakeRobot{}); err == nil {
		t.Fatal("expected fault")
	}
	if m.Snapshot().Fault == "" || m.NeedsWork() {
		t.Fatal("fault should block work")
	}
	if err := m.Select("white"); err == nil {
		t.Fatal("select should fail while faulted")
	}
	// Operator found it and put it in T0-1.
	if err := m.SetLocation("T0-1", "red"); err != nil {
		t.Fatal(err)
	}
	if err := m.ClearFault(); err != nil {
		t.Fatal(err)
	}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}

	// fault survives restart
	writeState(t, path, func(s *State) { s.Fault = "x" })
	m2, _ := newTestManager(t, testConfig(), path)
	if m2.Snapshot().Fault != "x" {
		t.Fatal("fault not persisted")
	}
}

func TestPickNothingInFridgeFaults(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	// Clear the stage so only the pick from T0-2 happens.
	if err := m.SetLocation(Stage, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	r.pickErr = fmt.Errorf("wrapped: %w", ErrNothingGrabbed)
	if _, err := m.Step(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	s := m.Snapshot()
	// The bottle is assumed to still be in its hole, off center.
	if s.Locations["T0-2"] != "white" || s.Transit != nil || s.Fault == "" {
		t.Fatalf("%+v", s)
	}
}

func TestPickNothingAtStageFaults(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{pickErr: fmt.Errorf("wrapped: %w", ErrNothingGrabbed)}
	if err := m.Select("white"); err != nil { // unstages "red" first
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	s := m.Snapshot()
	if s.Locations[Stage] != "red" || s.Transit != nil || s.Fault == "" {
		t.Fatalf("%+v", s)
	}
}

func TestPickRetryOffsets(t *testing.T) {
	c := &Config{}
	if got := c.PickRetryOffsets(); len(got) != 2 || got[0].X != 10 || got[1].X != -10 {
		t.Fatalf("default %+v", got)
	}
	c.PickRetryOffsetMm = 6
	if got := c.PickRetryOffsets(); got[0].X != 6 || got[1].X != -6 || got[0].Y != 0 {
		t.Fatalf("%+v", got)
	}
	c.PickRetryOffsetMm = -1
	if got := c.PickRetryOffsets(); len(got) != 0 {
		t.Fatalf("disabled %+v", got)
	}
}

func TestPickPlanFailureLeavesBottle(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{pickErr: errors.New("no plan")}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	s := m.Snapshot()
	if s.Staged() != "red" || s.Locations["T0-2"] != "white" || s.Transit != nil || s.Fault != "" {
		t.Fatalf("%+v", s)
	}
}

func TestCarryFailureFaults(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{carryErr: errors.New("no plan")}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	s := m.Snapshot()
	if s.Fault == "" || s.Transit == nil || s.Transit.Phase != PhaseCarrying {
		t.Fatalf("%+v", s)
	}
}

func TestReconcile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations["OLD"] = "red"
		s.Locations["T0-1"] = ""
		s.Tiles = map[string]TileObservation{"0": {TagID: 0}, "7": {TagID: 7}}
	})
	cfg := testConfig()
	cfg.Tiles = append(cfg.Tiles, TileConfig{TagID: 1})
	cfg.Layout["T1-2"] = "white"
	m, _ := newTestManager(t, cfg, path)
	s := m.Snapshot()
	if _, ok := s.Locations["OLD"]; ok {
		t.Fatal("OLD should be dropped")
	}
	if s.Locations["T1-2"] != "white" || s.Locations["T1-1"] != "" || s.Locations["T0-1"] != "" {
		t.Fatal(s.Locations)
	}
	if _, ok := s.Tiles["7"]; ok {
		t.Fatal("look at an unconfigured tile should be dropped")
	}
	if _, ok := s.Tiles["0"]; !ok {
		t.Fatal("look at tile 0 should be kept")
	}
}

func TestValidate(t *testing.T) {
	cfg := testConfig()
	cfg.Layout["T3-1"] = "red"
	if err := cfg.Validate(320); err == nil {
		t.Fatal("layout hole on a tile that doesn't exist")
	}
	cfg = testConfig()
	cfg.Layout["T0-5"] = "red"
	if err := cfg.Validate(320); err == nil {
		t.Fatal("layout hole 5 doesn't exist")
	}
	cfg = testConfig()
	cfg.Tiles[0].DisabledHoles = []int{2}
	delete(cfg.Layout, "T0-2")
	if err := cfg.Validate(320); err != nil {
		t.Fatal(err)
	}
	cfg.Layout["T0-2"] = "white"
	if err := cfg.Validate(320); err == nil {
		t.Fatal("layout uses a disabled hole")
	}
	cfg = testConfig()
	cfg.Tiles = append(cfg.Tiles, TileConfig{TagID: 0})
	if err := cfg.Validate(320); err == nil {
		t.Fatal("duplicate tag")
	}
	cfg = testConfig()
	cfg.Tiles[0].TagID = 35
	if err := cfg.Validate(320); err == nil {
		t.Fatal("not a tag25h9 id")
	}
	cfg = testConfig()
	cfg.TagTracker = ""
	if err := cfg.Validate(320); err == nil {
		t.Fatal("needs a tracker")
	}
	cfg = testConfig()
	cfg.CoverTopAboveFloorMm = 0
	if err := cfg.Validate(320); err == nil {
		t.Fatal("needs cover height")
	}
	cfg = testConfig()
	cfg.Layout["T0-2"] = "rose"
	if err := cfg.Validate(320); err == nil {
		t.Fatal("unknown beverage")
	}
	cfg = testConfig()
	if err := cfg.Validate(0); err == nil {
		t.Fatal("missing heights")
	}
}

func TestStatus(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	if err := m.SetLocation("T0-3", ""); err != nil {
		t.Fatal(err)
	}
	st := m.Status()
	bevs := st["beverages"].([]interface{})
	got := map[string]bool{}
	for _, b := range bevs {
		bm := b.(map[string]interface{})
		got[bm["id"].(string)] = bm["available"].(bool)
	}
	if !got["red"] || !got["white"] || got["water"] {
		t.Fatal(got)
	}
	if st["staged"] != "red" {
		t.Fatal(st)
	}
	if _, ok := st["staged_seconds_left"]; !ok {
		t.Fatal("missing timer")
	}
}

func TestRetryKeepsTransit(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{carryErr: errors.New("no plan")}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err == nil {
		t.Fatal("expected fault")
	}
	if err := m.Retry(); err != nil {
		t.Fatal(err)
	}
	r.carryErr = nil
	r.calls = nil
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	// Red goes on to T0-4 from where the carry failed; white was not swapped
	// in because the failed request was dropped.
	expect(t, r.calls, "carry T0-4", "release T0-4")
	s := m.Snapshot()
	if s.Locations["T0-4"] != "red" || s.Staged() != "" || s.Fault != "" {
		t.Fatalf("%+v", s)
	}
}

func TestHoverPoint(t *testing.T) {
	cfg := testConfig()
	obs := TileObservation{TagID: 0, Pos: Point{-300, 250, 165.1}, R: flatTag}
	spot, err := cfg.HoleSpot(obs, 1)
	if err != nil {
		t.Fatal(err)
	}
	bev := Beverage{BottleHeightMm: 298}
	if g := cfg.GripPoint(spot, bev); !near(g.Z, 298-35) {
		t.Fatal(g)
	}
	// Base must clear the tallest configured bottle's top (water, 250 mm;
	// higher than the 165.1 mm cover) by 20: 270 + 298 - 35 = 533, above
	// the plain approach (263 + 120 = 383).
	if h := cfg.HoverPoint(spot, bev); !near(h.Z, 250+20+298-35) {
		t.Fatal(h)
	}
	// Fridge walls 300 high: clear those instead.
	cfg.WallTopAboveFloorMm = 300
	spot, _ = cfg.HoleSpot(obs, 1)
	if h := cfg.HoverPoint(spot, bev); !near(h.Z, 300+20+298-35) {
		t.Fatal(h)
	}
	cfg.MinCarryBaseZ = 400
	if h := cfg.HoverPoint(spot, bev); !near(h.Z, 400+298-35) {
		t.Fatal(h)
	}
	// The stage only needs the approach height.
	cfg.MinCarryBaseZ = 0
	st := cfg.StageSpot()
	if h := cfg.HoverPoint(st, bev); !near(h.Z, 298-35+120) {
		t.Fatal(h)
	}
}

func TestScene(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	// Before any look, only the staged bottle (stage is always known).
	sc := m.Scene()
	if len(sc) != 1 || sc[0].ID != "bottle-stage" || !sc[0].Plan || !near(sc[0].Center.Z, 160) {
		t.Fatalf("%+v", sc)
	}
	if len(m.Scene(Stage)) != 0 {
		t.Fatal("excluded stage")
	}
	if _, _, err := m.Observe(context.Background(), &fakeRobot{}, 0); err != nil {
		t.Fatal(err)
	}
	got := map[string]SceneObject{}
	for _, o := range m.Scene() {
		got[o.ID] = o
	}
	for _, id := range []string{"bottle-stage", "bottle-T0-1", "bottle-T0-2", "bottle-T0-3", "hole-T0-4", "tag-0"} {
		if _, ok := got[id]; !ok {
			t.Fatal("missing", id, got)
		}
	}
	if got["hole-T0-4"].Plan || got["tag-0"].Plan || !got["bottle-T0-3"].Plan {
		t.Fatal("only bottles are planning obstacles")
	}
	// water is 250 tall, standing on the floor (z 0)
	if b := got["bottle-T0-3"]; !near(b.Dims.Z, 250) || !near(b.Center.Z, 125) {
		t.Fatalf("%+v", b)
	}
}

func TestHaltFaultsAndBlocksWork(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if !m.NeedsWork() {
		t.Fatal("expected work")
	}
	if err := m.Halt("stopped"); err != nil {
		t.Fatal(err)
	}
	if m.NeedsWork() || m.Snapshot().Fault != "stopped" {
		t.Fatalf("%+v", m.Snapshot())
	}
	// A fault set by the interrupted step is kept, after the reason.
	m2, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s2.json"))
	_ = m2.fault("pick failed: context canceled")
	_ = m2.Halt("stopped")
	if f := m2.Snapshot().Fault; f != "stopped (pick failed: context canceled)" {
		t.Fatal(f)
	}
	_ = m2.Halt("stopped")
	if f := m2.Snapshot().Fault; f != "stopped (pick failed: context canceled)" {
		t.Fatal("halt twice:", f)
	}
}

func TestRecoverHoldingInHoleLiftsBeforeCarry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{}
	// Clear the stage, then look at the tile so its position is known.
	if err := m.SetLocation(Stage, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	// Stopped right after the grab: holding, phase picking.
	r.pickErr = errors.New("context canceled")
	r.holding = true
	_, _ = m.Step(context.Background(), r)
	// The pick path lifts the bottle out before carrying.
	if i, j := index(r.calls, "raise:T0-2"), indexPrefix(r.calls, "carry"); i < 0 || j < 0 || i > j {
		t.Fatalf("raise must come before carry: %v", r.calls)
	}
}

func TestRecoverPickingHoldingRaisesFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{holding: true}
	if err := m.SetLocation(Stage, ""); err != nil {
		t.Fatal(err)
	}
	// Know the tile, then fake an interrupted pick in the saved state.
	if _, _, err := m.Observe(context.Background(), r, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.commit(func(s *State) error {
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhasePicking}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.calls = nil
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) < 2 || r.calls[0] != "raise:T0-2" || !strings.HasPrefix(r.calls[1], "carry") {
		t.Fatalf("%v", r.calls)
	}
	if s := m.Snapshot(); s.Transit != nil || s.Staged() != "white" {
		t.Fatalf("%+v", s)
	}

	// A failed raise faults with the bottle still recorded in transit.
	if err := m.commit(func(s *State) error {
		s.Locations[Stage] = ""
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhasePicking}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.raiseErr = errors.New("no plan")
	r.holding = true
	r.calls = nil
	_, _ = m.Step(context.Background(), r)
	if s := m.Snapshot(); s.Fault == "" || s.Transit == nil {
		t.Fatalf("%+v", s)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "carry") {
			t.Fatal("carried after a failed raise", r.calls)
		}
	}
}

func index(xs []string, want string) int {
	for i, x := range xs {
		if x == want {
			return i
		}
	}
	return -1
}

func indexPrefix(xs []string, p string) int {
	for i, x := range xs {
		if strings.HasPrefix(x, p) {
			return i
		}
	}
	return -1
}

func TestRecoverReleasingHoldingRaisesAtDestination(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{holding: true}
	if err := m.SetLocation(Stage, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.commit(func(s *State) error {
		s.Locations["T0-2"] = ""
		s.Transit = &Transit{Beverage: "white", From: "T0-2", To: Stage, Phase: PhaseReleasing}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) < 2 || r.calls[0] != "raise:stage" || !strings.HasPrefix(r.calls[1], "carry") {
		t.Fatalf("%v", r.calls)
	}
}

func TestLabelTurnAndReturn(t *testing.T) {
	cfg := testConfig()
	cfg.GripThetaDeg = 10
	cfg.StageLabelTurnDeg = 90
	m, _ := newTestManager(t, cfg, filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	if err := m.SetLocation(Stage, ""); err != nil {
		t.Fatal(err)
	}
	// Fridge -> stage: the gripper turns +90 so the label faces the guest.
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := r.placeThetas[len(r.placeThetas)-1]; got != 100 {
		t.Fatalf("to stage %v, want 100", got)
	}
	// Stage -> fridge (picked at the stage's angle 10): turn back -90.
	if err := m.RequestReturn(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := r.placeThetas[len(r.placeThetas)-1]; got != -80 {
		t.Fatalf("to fridge %v, want -80", got)
	}
}

func TestPlaceThetaWraps(t *testing.T) {
	if got := PlaceTheta(Spot{GripThetaDeg: 170}, Spot{LabelDeg: 90}); got != -100 {
		t.Fatal(got)
	}
	if got := PlaceTheta(Spot{GripThetaDeg: -170, LabelDeg: 90}, Spot{}); got != 100 {
		t.Fatal(got)
	}
	if got := PlaceTheta(Spot{GripThetaDeg: 5}, Spot{}); got != 5 {
		t.Fatal(got)
	}
}

func stopperConfig() *Config {
	c := testConfig()
	c.Stopper = &StopperConfig{Holder: Point{X: -100, Y: 650, Z: 60}}
	return c
}

func TestUncorkAndRecorkBeforeLeavingStage(t *testing.T) {
	m, _ := newTestManager(t, stopperConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	staged := m.Snapshot().Staged()
	if staged == "" {
		t.Fatal("test config should stage a bottle")
	}
	if err := m.Uncork(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	// Centred first, then uncorked.
	if !m.Snapshot().StopperOff || len(r.calls) != 2 || !strings.HasPrefix(r.calls[0], "align ") || r.calls[1] != "uncork "+staged {
		t.Fatalf("%v %+v", r.calls, m.Snapshot())
	}
	// Uncorking again does nothing.
	if err := m.Uncork(context.Background(), r); err != nil || len(r.calls) != 2 {
		t.Fatalf("%v %v", err, r.calls)
	}
	// A swap puts the stopper back on before the bottle moves.
	r.calls = nil
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) < 2 || !strings.HasPrefix(r.calls[0], "align ") || r.calls[1] != "recork "+staged {
		t.Fatalf("centre and recork must come first: %v", r.calls)
	}
	if m.Snapshot().StopperOff {
		t.Fatal("stopper should be back on")
	}
}

func TestRecorkFailureFaultsAndKeepsBottle(t *testing.T) {
	m, _ := newTestManager(t, stopperConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{recorkErr: errors.New("missed")}
	staged := m.Snapshot().Staged()
	if err := m.SetStopperOff(true); err != nil {
		t.Fatal(err)
	}
	if err := m.RequestReturn(); err != nil {
		t.Fatal(err)
	}
	_, _ = m.Step(context.Background(), r)
	s := m.Snapshot()
	if s.Fault == "" || s.Staged() != staged || !s.StopperOff || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "pick") {
			t.Fatal("moved the bottle without its stopper", r.calls)
		}
	}
}

func TestUncorkFailureFaults(t *testing.T) {
	m, _ := newTestManager(t, stopperConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{uncorkErr: errors.New("no grip")}
	if err := m.Uncork(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	if s := m.Snapshot(); s.Fault == "" || s.StopperOff {
		t.Fatalf("%+v", s)
	}
}

func TestNoStopperBeverageSkipped(t *testing.T) {
	c := stopperConfig()
	staged := c.Stage.Beverage
	for i := range c.Beverages {
		if c.Beverages[i].ID == staged {
			c.Beverages[i].NoStopper = true
		}
	}
	m, _ := newTestManager(t, c, filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	if err := m.Uncork(context.Background(), r); err != nil || len(r.calls) != 0 || m.Snapshot().StopperOff {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestNoStopperConfigSkipped(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	if err := m.Uncork(context.Background(), r); err != nil || len(r.calls) != 0 {
		t.Fatalf("%v %v", err, r.calls)
	}
}

func TestSetStageClearsStopperOff(t *testing.T) {
	m, _ := newTestManager(t, stopperConfig(), filepath.Join(t.TempDir(), "s.json"))
	_ = m.SetStopperOff(true)
	if err := m.SetLocation(Stage, "white"); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().StopperOff {
		t.Fatal("hand-set stage bottle should wear its stopper")
	}
}

func TestStopperGrip(t *testing.T) {
	c := stopperConfig()
	g := c.StopperGrip(Beverage{BottleHeightMm: 300})
	if g.X != c.Stage.X || g.Y != c.Stage.Y || g.Z != c.Stage.Z+312 {
		t.Fatalf("%+v", g)
	}
	bad := stopperConfig()
	bad.Stopper.Holder = Point{}
	if bad.Validate(300) == nil {
		t.Fatal("holder required")
	}
}

func TestSceneHasStopperHolder(t *testing.T) {
	m, _ := newTestManager(t, stopperConfig(), filepath.Join(t.TempDir(), "s.json"))
	for _, o := range m.Scene() {
		if o.ID == "stopper-holder" {
			if !o.Plan || o.Dims.Z <= 0 || o.Center.Y != 650 {
				t.Fatalf("%+v", o)
			}
			return
		}
	}
	t.Fatal("no holder in scene")
}

func ptrR(r [3][3]float64) *[3][3]float64 { return &r }

func TestAdminStageFromSpecificHole(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	before := m.Snapshot()
	staged := before.Staged()
	// Pick a filled hole.
	from := ""
	for _, n := range testConfig().SlotNames() {
		if before.Locations[n] != "" {
			from = n
			break
		}
	}
	want := before.Locations[from]
	if err := m.AdminStageFrom(from); err != nil {
		t.Fatal(err)
	}
	if !m.NeedsWork() {
		t.Fatal("admin move should be pending")
	}
	if err := m.AdminStageFrom(from); err == nil {
		t.Fatal("a second request while one is pending should fail")
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	if s.Staged() != want || s.Locations[from] != "" || s.AdminMove != nil || s.StagedFrom != from {
		t.Fatalf("%+v", s)
	}
	// The previously staged bottle went back first.
	if staged != "" && indexPrefix(r.calls, "pick stage") > indexPrefix(r.calls, "pick "+from) {
		t.Fatalf("unstage must come first: %v", r.calls)
	}
}

func TestAdminStoreIntoEmptyHole(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	s := m.Snapshot()
	staged := s.Staged()
	empty := ""
	full := ""
	for _, n := range testConfig().SlotNames() {
		if s.Locations[n] == "" && empty == "" {
			empty = n
		}
		if s.Locations[n] != "" && full == "" {
			full = n
		}
	}
	if err := m.AdminStore(full); err == nil {
		t.Fatal("storing into a full hole should fail")
	}
	if err := m.AdminStore(empty); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	s = m.Snapshot()
	if s.Locations[empty] != staged || s.Staged() != "" || s.AdminMove != nil {
		t.Fatalf("%+v", s)
	}
	if err := m.AdminStore(empty); err == nil {
		t.Fatal("nothing staged now")
	}
}

func TestSetBeverageEditsAndAdds(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	if err := m.SetBeverage(BeverageConfig{ID: "white", Name: "White", BottleHeightMm: 333}); err != nil {
		t.Fatal(err)
	}
	if b, _ := m.Beverage("white"); b.BottleHeightMm != 333 {
		t.Fatalf("%+v", b)
	}
	if err := m.SetBeverage(BeverageConfig{ID: "rose", Name: "New Rose", Kind: "rose", BottleHeightMm: 310}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetBeverage(BeverageConfig{ID: "bad", BottleHeightMm: 50}); err == nil {
		t.Fatal("height out of range")
	}
	if err := m.SetBeverage(BeverageConfig{ID: " "}); err == nil {
		t.Fatal("id required")
	}
	// The new wine can be placed and selected like any other.
	if err := m.SetLocation(Stage, "rose"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range m.Status()["beverages"].([]interface{}) {
		if b.(map[string]interface{})["id"] == "rose" {
			found = true
		}
	}
	if !found {
		t.Fatal("new wine missing from status")
	}
	// Edits survive a restart.
	m2, _ := newTestManager(t, testConfig(), m.store.Path)
	if b, ok := m2.Beverage("rose"); !ok || b.BottleHeightMm != 310 {
		t.Fatalf("%+v %v", b, ok)
	}
}

func TestAdminStatusGrid(t *testing.T) {
	c := testConfig()
	two := 2
	c.Tiles[0].GridIndex = &two
	m, _ := newTestManager(t, c, filepath.Join(t.TempDir(), "s.json"))
	st := m.AdminStatus()
	pos := map[string][2]int{}
	for _, x := range st["slots"].([]interface{}) {
		sl := x.(map[string]interface{})
		pos[sl["name"].(string)] = [2]int{sl["row"].(int), sl["col"].(int)}
	}
	want := map[string][2]int{"T0-1": {1, 5}, "T0-2": {1, 4}, "T0-3": {0, 5}, "T0-4": {0, 4}}
	for k, v := range want {
		if pos[k] != v {
			t.Fatalf("%s at %v, want %v (all %v)", k, pos[k], v, pos)
		}
	}
	bad := testConfig()
	nine := 9
	bad.Tiles[0].GridIndex = &nine
	if bad.Validate(300) == nil {
		t.Fatal("grid_index range")
	}
}

func TestAlignBeforeUncorkAndRecork(t *testing.T) {
	c := stopperConfig()
	c.GripThetaDeg = 10
	m, _ := newTestManager(t, c, filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	staged := m.Snapshot().Staged()
	// Placed by hand (config start): angle unknown, so two grips.
	if err := m.Uncork(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) < 2 || r.calls[0] != "align "+staged+" [10 100]" || r.calls[1] != "uncork "+staged {
		t.Fatalf("%v", r.calls)
	}
	// Now known (100): recork centres with one grip at 90 degrees to it.
	r.calls = nil
	if err := m.Recork(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) < 2 || r.calls[0] != "align "+staged+" [10]" || r.calls[1] != "recork "+staged {
		t.Fatalf("%v", r.calls)
	}
}

func TestStageThetaRecordedAndForgotten(t *testing.T) {
	c := stopperConfig()
	c.GripThetaDeg = 10
	m, _ := newTestManager(t, c, filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	if err := m.Select("white"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if th := m.Snapshot().StageThetaDeg; th == nil || *th != 10 {
		t.Fatalf("place angle not recorded: %v", th)
	}
	if got := m.AlignThetas(m.Snapshot()); len(got) != 1 || got[0] != 100 {
		t.Fatalf("%v", got)
	}
	// The other arm put it back: unknown again.
	if err := m.MarkServed(); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().StageThetaDeg != nil {
		t.Fatal("should be unknown after a pour")
	}
}

func TestAlignFailureFaults(t *testing.T) {
	m, _ := newTestManager(t, stopperConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{alignErr: errors.New("no grip")}
	if err := m.Uncork(context.Background(), r); err == nil {
		t.Fatal("expected error")
	}
	s := m.Snapshot()
	if s.Fault == "" || s.StopperOff {
		t.Fatalf("%+v", s)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "uncork") {
			t.Fatal("uncorked after a failed centring")
		}
	}
}

func TestAlignThetasStayNearStageAngle(t *testing.T) {
	c := stopperConfig()
	c.GripThetaDeg = 0
	m, _ := newTestManager(t, c, filepath.Join(t.TempDir(), "s.json"))
	for _, tc := range []struct{ last, want float64 }{
		{0, 90}, {90, 0}, {180, 90}, {-90, 0}, {45, -45}, {135, 45}, {-170, -80},
	} {
		last := tc.last
		got := m.AlignThetas(&State{StageThetaDeg: &last})
		if len(got) != 1 || math.Abs(got[0]-tc.want) > 1e-9 {
			t.Fatalf("after %v: got %v, want %v", tc.last, got, tc.want)
		}
		if math.Abs(got[0]) > 90 {
			t.Fatalf("after %v: %v is more than 90 from the stage angle", tc.last, got)
		}
	}
	// Unknown: 0 and 90.
	if got := m.AlignThetas(&State{}); len(got) != 2 || got[0] != 0 || got[1] != 90 {
		t.Fatalf("%v", got)
	}
}
