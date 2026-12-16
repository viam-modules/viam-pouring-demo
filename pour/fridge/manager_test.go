package fridge

import (
	"context"
	"errors"
	"fmt"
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
	calls    []string
	holding  bool
	pickErr  error
	carryErr error
	finishes int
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
	return r.carryErr
}

func (r *fakeRobot) Release(ctx context.Context, to Spot, bev Beverage) error {
	r.calls = append(r.calls, "release "+to.Name)
	r.holding = false
	return nil
}

func (r *fakeRobot) IsHolding(ctx context.Context) (bool, error) { return r.holding, nil }
func (r *fakeRobot) Finish(ctx context.Context) error            { r.finishes++; return nil }

// testConfig is a 4x1 grid: holes R1C1..R4C1 at world y = 100..400,
// x = -300.
func testConfig() *Config {
	return &Config{
		Beverages: []BeverageConfig{
			{ID: "red", Name: "Pinot Noir"},
			{ID: "white", Name: "Sauvignon Blanc"},
			{ID: "water", Name: "Water", BottleHeightMm: 250},
		},
		Grid: GridConfig{
			Plate:      PlateFrame{X: -300, Y: 0},
			FirstHole:  XY{X: 0, Y: 100},
			Rows:       4,
			Cols:       1,
			RowPitchMm: 100,
			ColPitchMm: 100,
		},
		Layout: map[string]string{"R1C1": "red", "R2C1": "white", "R3C1": "water"},
		Stage:  StageConfig{X: -100, Y: 500, Beverage: "red"},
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
	if m2.Snapshot().Locations["R2C1"] != "white" {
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
	expect(t, r.calls,
		"pick stage red", "carry R4C1", "release R4C1",
		"pick R2C1 white", "carry stage", "release stage")
	s := m.Snapshot()
	if s.Staged() != "white" || s.StagedFrom != "R2C1" || s.Desired != "" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
	if s.Locations["R4C1"] != "red" || s.Locations["R2C1"] != "" {
		t.Fatal(s.Locations)
	}
	if r.finishes != 1 {
		t.Fatal("finish", r.finishes)
	}

	// Next swap returns white to R2C1, where it came from.
	r.calls = nil
	if err := m.Select("water"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls,
		"pick stage white", "carry R2C1", "release R2C1",
		"pick R3C1 water", "carry stage", "release stage")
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
	if err := m.SetLocation("R2C1", ""); err != nil {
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
	expect(t, r.calls, "pick stage red", "carry R4C1", "release R4C1")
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
	expect(t, r.calls, "pick R1C1 red", "carry stage", "release stage")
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
		s.Locations["R2C1"] = ""
		s.Transit = &Transit{Beverage: "white", From: "R2C1", To: Stage, Phase: PhaseCarrying}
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
		s.Transit = &Transit{Beverage: "white", From: "R2C1", To: Stage, Phase: PhasePicking}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls)
	if s := m.Snapshot(); s.Locations["R2C1"] != "white" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverPickingHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Transit = &Transit{Beverage: "white", From: "R2C1", To: Stage, Phase: PhasePicking}
	})
	m, _ := newTestManager(t, testConfig(), path)
	r := &fakeRobot{holding: true}
	if _, err := m.Step(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	expect(t, r.calls, "carry stage", "release stage")
	if s := m.Snapshot(); s.Locations["R2C1"] != "" || s.Staged() != "white" {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverReleasingNotHolding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Locations["R1C1"] = ""
		s.Transit = &Transit{Beverage: "red", From: Stage, To: "R1C1", Phase: PhaseReleasing}
	})
	m, _ := newTestManager(t, testConfig(), path)
	if _, err := m.Step(context.Background(), &fakeRobot{}); err != nil {
		t.Fatal(err)
	}
	if s := m.Snapshot(); s.Locations["R1C1"] != "red" || s.Transit != nil {
		t.Fatalf("%+v", s)
	}
}

func TestRecoverCarryingLostFaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	writeState(t, path, func(s *State) {
		s.Locations[Stage] = ""
		s.Locations["R1C1"] = ""
		s.Transit = &Transit{Beverage: "red", From: Stage, To: "R1C1", Phase: PhaseCarrying}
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
	// Operator found it and put it in R1C1.
	if err := m.SetLocation("R1C1", "red"); err != nil {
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

func TestPickNothingMarksEmpty(t *testing.T) {
	m, _ := newTestManager(t, testConfig(), filepath.Join(t.TempDir(), "s.json"))
	r := &fakeRobot{}
	// Clear the stage so only the pick from R2C1 happens.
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
	if s.Locations["R2C1"] != "" || s.Transit != nil || s.Desired != "" || s.Fault != "" {
		t.Fatalf("%+v", s)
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
	if s.Staged() != "red" || s.Locations["R2C1"] != "white" || s.Transit != nil || s.Fault != "" {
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
		s.Locations["R1C1"] = ""
	})
	cfg := testConfig()
	cfg.Grid.Cols = 2
	cfg.Layout["R1C2"] = "white"
	m, _ := newTestManager(t, cfg, path)
	s := m.Snapshot()
	if _, ok := s.Locations["OLD"]; ok {
		t.Fatal("OLD should be dropped")
	}
	if s.Locations["R1C2"] != "white" || s.Locations["R2C2"] != "" || s.Locations["R1C1"] != "" {
		t.Fatal(s.Locations)
	}
}

func TestValidate(t *testing.T) {
	cfg := testConfig()
	cfg.Layout["R9C1"] = "red"
	if err := cfg.Validate(320); err == nil {
		t.Fatal("layout hole outside the grid")
	}
	cfg = testConfig()
	cfg.Grid.HoleDiameterMm = 70
	if err := cfg.Validate(320); err == nil {
		t.Fatal("bottle wider than hole")
	}
	cfg = testConfig()
	cfg.Grid.DisabledHoles = []string{"R2C1"}
	delete(cfg.Layout, "R2C1")
	if err := cfg.Validate(320); err != nil {
		t.Fatal(err)
	}
	cfg.Layout["R2C1"] = "white"
	if err := cfg.Validate(320); err == nil {
		t.Fatal("layout uses a disabled hole")
	}
	cfg = testConfig()
	cfg.Layout["R2C1"] = "rose"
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
	if err := m.SetLocation("R3C1", ""); err != nil {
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
	// Red goes on to R4C1 from where the carry failed; white was not swapped
	// in because the failed request was dropped.
	expect(t, r.calls, "carry R4C1", "release R4C1")
	s := m.Snapshot()
	if s.Locations["R4C1"] != "red" || s.Staged() != "" || s.Fault != "" {
		t.Fatalf("%+v", s)
	}
}

func TestHoverPoint(t *testing.T) {
	cfg := testConfig()
	spot, _ := cfg.Spot("R1C1")
	bev := Beverage{BottleHeightMm: 320}
	if g := cfg.GripPoint(spot, bev); g.Z != 320-35 {
		t.Fatal(g)
	}
	if h := cfg.HoverPoint(spot, bev); h.Z != 320-35+120 {
		t.Fatal(h)
	}
	cfg.MinCarryBaseZ = 300 // fridge walls 250 + margin
	if h := cfg.HoverPoint(spot, bev); h.Z != 300+320-35 {
		t.Fatal(h)
	}
	cfg.MinCarryBaseZ = 50 // lower than the approach already gives
	if h := cfg.HoverPoint(spot, bev); h.Z != 320-35+120 {
		t.Fatal(h)
	}
}
