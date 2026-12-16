package fridge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// ErrNothingGrabbed is returned by Robot.Pick when the gripper closed on
// nothing: the location was empty after all.
var ErrNothingGrabbed = errors.New("gripper closed on nothing")

// Occupied is a location with a bottle in it, for collision avoidance.
type Occupied struct {
	Spot     Spot
	Beverage Beverage
}

// Robot does the arm work for one bottle move. Every method is called with
// the cart's motion lock held.
type Robot interface {
	// Pick ends with the bottle gripped by the neck and lifted to the
	// approach height above from. If the gripper closes on nothing it opens,
	// backs off and returns ErrNothingGrabbed.
	Pick(ctx context.Context, from Spot, bev Beverage, others []Occupied) error
	// Carry moves the gripped bottle to the approach height above to.
	Carry(ctx context.Context, to Spot, bev Beverage, others []Occupied) error
	// Release lowers the bottle into to, opens and backs off upward.
	Release(ctx context.Context, to Spot, bev Beverage) error
	// IsHolding reports whether the gripper is holding something.
	IsHolding(ctx context.Context) (bool, error)
	// Finish runs after a session of moves, e.g. to park the arm.
	Finish(ctx context.Context) error
}

// Logger is the subset of logging.Logger the manager uses.
type Logger interface {
	Infof(string, ...interface{})
	Warnf(string, ...interface{})
	Errorf(string, ...interface{})
}

// Manager owns the fridge state. Its exported methods are safe to call
// concurrently; Step and EnsureStaged move the arm and must be called with
// the cart's motion lock held.
type Manager struct {
	cfg           *Config
	defaultHeight float64
	store         *Store
	logger        Logger
	now           func() time.Time

	mu     sync.Mutex
	state  *State
	action string // what the arm is doing right now, for the UI
	kick   chan struct{}
}

// NewManager loads saved state (or starts from the config) and reconciles it
// with the config.
func NewManager(cfg *Config, defaultBottleHeight float64, store *Store, logger Logger) (*Manager, error) {
	if err := cfg.Validate(defaultBottleHeight); err != nil {
		return nil, err
	}
	m := &Manager{
		cfg:           cfg,
		defaultHeight: defaultBottleHeight,
		store:         store,
		logger:        logger,
		now:           time.Now,
		kick:          make(chan struct{}, 1),
	}
	s, err := store.Load()
	if err != nil {
		return nil, err
	}
	if s == nil {
		logger.Infof("fridge: no saved state at %s, starting from config", store.Path)
		s = initialState(cfg)
		s.UpdatedAt = m.now()
		if s.Staged() != "" {
			s.StagedSince = m.now()
		}
	} else {
		logger.Infof("fridge: loaded state from %s (staged %q)", store.Path, s.Staged())
		for _, n := range reconcile(s, cfg) {
			logger.Warnf("fridge: %s", n)
		}
		if s.Transit != nil {
			logger.Warnf("fridge: found interrupted move %+v; it will be recovered before anything else", *s.Transit)
		}
	}
	m.state = s
	if err := m.store.Save(s); err != nil {
		return nil, fmt.Errorf("fridge: can't write state file %s: %w", store.Path, err)
	}
	return m, nil
}

// Kick returns a channel that receives when there may be new work.
func (m *Manager) Kick() <-chan struct{} { return m.kick }

func (m *Manager) poke() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// commit applies f to a copy of the state, persists it, then publishes it.
// The in-memory state never gets ahead of what is on disk.
func (m *Manager) commit(f func(s *State) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state.clone()
	if err := f(next); err != nil {
		return err
	}
	next.UpdatedAt = m.now()
	if err := m.store.Save(next); err != nil {
		return fmt.Errorf("fridge: save state: %w", err)
	}
	m.state = next
	return nil
}

// Snapshot returns a copy of the state.
func (m *Manager) Snapshot() *State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.clone()
}

func (m *Manager) setAction(a string) {
	m.mu.Lock()
	m.action = a
	m.mu.Unlock()
}

// StagedBeverage returns the staged beverage, if any.
func (m *Manager) StagedBeverage() (Beverage, bool) {
	s := m.Snapshot()
	if s.Staged() == "" {
		return Beverage{}, false
	}
	return m.bev(s.Staged()), true
}

func (m *Manager) bev(id string) Beverage {
	if b, ok := m.cfg.beverage(id, m.defaultHeight); ok {
		return b
	}
	// A bottle the config no longer lists: still physically there.
	return Beverage{ID: id, Name: id, BottleHeightMm: m.defaultHeight}
}

func (m *Manager) available(s *State, id string) bool {
	for _, v := range s.Locations {
		if v == id {
			return true
		}
	}
	return false
}

// Select records a guest's choice. The swap happens on the next Step.
func (m *Manager) Select(id string) error {
	if _, ok := m.cfg.beverage(id, m.defaultHeight); !ok {
		return fmt.Errorf("unknown beverage %q", id)
	}
	err := m.commit(func(s *State) error {
		if s.Fault != "" {
			return fmt.Errorf("fridge needs attention: %s", s.Fault)
		}
		if !m.available(s, id) && !(s.Transit != nil && s.Transit.Beverage == id) {
			return fmt.Errorf("%q is not available", id)
		}
		if s.Staged() == id {
			s.Desired = ""
			s.StagedSince = m.now() // a guest just asked for it, keep it out
			return nil
		}
		s.Desired = id
		return nil
	})
	if err == nil {
		m.poke()
	}
	return err
}

// MarkServed restarts the staged timer after a pour.
func (m *Manager) MarkServed() error {
	return m.commit(func(s *State) error {
		if s.Staged() != "" {
			s.LastServed = s.Staged()
			s.StagedSince = m.now()
		}
		return nil
	})
}

// NeedsWork reports whether Step would move the arm now.
func (m *Manager) NeedsWork() bool {
	s := m.Snapshot()
	if s.Fault != "" {
		return false
	}
	if s.Transit != nil {
		return true
	}
	if s.Desired != "" && s.Desired != s.Staged() {
		return true
	}
	return m.expired(s)
}

func (m *Manager) expired(s *State) bool {
	t := m.cfg.StagedTimeout()
	return t > 0 && s.Staged() != "" && !s.StagedSince.IsZero() && m.now().Sub(s.StagedSince) >= t
}

// NextDeadline is when the staged bottle times out (zero if never).
func (m *Manager) NextDeadline() time.Time {
	s := m.Snapshot()
	t := m.cfg.StagedTimeout()
	if t <= 0 || s.Staged() == "" || s.StagedSince.IsZero() {
		return time.Time{}
	}
	return s.StagedSince.Add(t)
}

// Step does whatever arm work is pending: recover an interrupted move, swap
// in the guest's choice, or return an expired bottle. It reports whether it
// moved anything. Call with the motion lock held.
func (m *Manager) Step(ctx context.Context, r Robot) (bool, error) {
	s := m.Snapshot()
	if s.Fault != "" {
		return false, nil
	}
	moved := false
	defer func() {
		m.setAction("")
		if moved {
			if err := r.Finish(ctx); err != nil {
				m.logger.Errorf("fridge: finish: %v", err)
			}
		}
	}()

	if s.Transit != nil {
		moved = true
		if err := m.recover(ctx, r); err != nil {
			return moved, err
		}
		s = m.Snapshot()
	}

	if s.Desired != "" && s.Desired != s.Staged() {
		moved = true
		err := m.stage(ctx, r, s.Desired)
		if err != nil {
			// Drop the request so the worker doesn't retry it forever.
			_ = m.commit(func(s *State) error { s.Desired = ""; return nil })
		}
		return moved, err
	}

	if m.expired(s) {
		moved = true
		m.setAction("returning")
		m.logger.Infof("fridge: %q has been staged since %v, returning it", s.Staged(), s.StagedSince)
		return moved, m.unstage(ctx, r)
	}
	return moved, nil
}

// EnsureStaged makes sure some bottle is staged before a pour: the guest's
// pending choice, else the last beverage served, else the first available in
// config order. Call with the motion lock held.
func (m *Manager) EnsureStaged(ctx context.Context, r Robot) error {
	if _, err := m.Step(ctx, r); err != nil {
		return err
	}
	s := m.Snapshot()
	if s.Fault != "" {
		return fmt.Errorf("fridge needs attention: %s", s.Fault)
	}
	if s.Staged() != "" {
		return nil
	}
	want := ""
	if s.LastServed != "" && m.available(s, s.LastServed) {
		want = s.LastServed
	} else {
		for _, b := range m.cfg.Beverages {
			if m.available(s, b.ID) {
				want = b.ID
				break
			}
		}
	}
	if want == "" {
		return fmt.Errorf("fridge is empty, nothing to pour")
	}
	defer func() {
		m.setAction("")
		if err := r.Finish(ctx); err != nil {
			m.logger.Errorf("fridge: finish: %v", err)
		}
	}()
	return m.stage(ctx, r, want)
}

// stage puts beverage id at the stage, returning whatever is there first.
func (m *Manager) stage(ctx context.Context, r Robot, id string) error {
	m.setAction("swapping")
	s := m.Snapshot()
	if s.Staged() == id {
		return m.commit(func(s *State) error { s.Desired = ""; return nil })
	}
	src := m.slotWith(s, id)
	if src == "" {
		return fmt.Errorf("%q is not in the fridge", id)
	}
	if s.Staged() != "" {
		if err := m.unstage(ctx, r); err != nil {
			return err
		}
	}
	m.setAction("staging")
	if err := m.move(ctx, r, src, Stage); err != nil {
		return err
	}
	return m.commit(func(s *State) error {
		s.StagedFrom = src
		s.StagedSince = m.now()
		if s.Desired == id {
			s.Desired = ""
		}
		return nil
	})
}

// unstage returns the staged bottle to the slot it came from, or the first
// empty slot.
func (m *Manager) unstage(ctx context.Context, r Robot) error {
	s := m.Snapshot()
	if s.Staged() == "" {
		return nil
	}
	dst := ""
	if s.StagedFrom != "" && s.Locations[s.StagedFrom] == "" {
		dst = s.StagedFrom
	} else {
		for _, n := range m.cfg.SlotNames() {
			if s.Locations[n] == "" {
				dst = n
				break
			}
		}
	}
	if dst == "" {
		return fmt.Errorf("fridge is full, nowhere to return %q", s.Staged())
	}
	if err := m.move(ctx, r, Stage, dst); err != nil {
		return err
	}
	return m.commit(func(s *State) error {
		s.StagedFrom = ""
		s.StagedSince = time.Time{}
		return nil
	})
}

func (m *Manager) slotWith(s *State, id string) string {
	for _, n := range m.cfg.SlotNames() {
		if s.Locations[n] == id {
			return n
		}
	}
	return ""
}

func (m *Manager) others(s *State, except ...string) []Occupied {
	skip := map[string]bool{}
	for _, e := range except {
		skip[e] = true
	}
	names := make([]string, 0, len(s.Locations))
	for name := range s.Locations {
		names = append(names, name)
	}
	sort.Strings(names)
	out := []Occupied{}
	for _, name := range names {
		bev := s.Locations[name]
		if bev == "" || skip[name] {
			continue
		}
		spot, ok := m.cfg.Spot(name)
		if !ok {
			continue
		}
		out = append(out, Occupied{Spot: spot, Beverage: m.bev(bev)})
	}
	return out
}

// move carries one bottle from one location to another, saving the transit
// phase before each step.
func (m *Manager) move(ctx context.Context, r Robot, from, to string) error {
	s := m.Snapshot()
	id := s.Locations[from]
	if id == "" {
		return fmt.Errorf("nothing at %q to move", from)
	}
	if s.Locations[to] != "" {
		return fmt.Errorf("%q is occupied by %q", to, s.Locations[to])
	}
	fromSpot, ok := m.cfg.Spot(from)
	if !ok {
		return fmt.Errorf("unknown location %q", from)
	}
	bev := m.bev(id)
	m.logger.Infof("fridge: moving %q from %q to %q", id, from, to)

	if err := m.commit(func(s *State) error {
		s.Transit = &Transit{Beverage: id, From: from, To: to, Phase: PhasePicking, Started: m.now()}
		return nil
	}); err != nil {
		return err
	}

	if err := r.Pick(ctx, fromSpot, bev, m.others(s, from)); err != nil {
		holding, herr := r.IsHolding(ctx)
		switch {
		case herr != nil:
			return m.fault(fmt.Sprintf("pick of %q at %q failed (%v) and gripper state is unknown (%v)", id, from, err, herr))
		case holding:
			// Got it but the lift failed; carry on as if it was lifted.
			m.logger.Warnf("fridge: pick reported %v but gripper is holding; continuing", err)
		case errors.Is(err, ErrNothingGrabbed):
			_ = m.commit(func(s *State) error {
				s.Transit = nil
				s.Locations[from] = ""
				return nil
			})
			return fmt.Errorf("no bottle at %q (expected %q); marked it empty", from, id)
		default:
			// Never got it: it is still where it was.
			_ = m.commit(func(s *State) error { s.Transit = nil; return nil })
			return fmt.Errorf("pick %q at %q: %w", id, from, err)
		}
	}

	if err := m.commit(func(s *State) error {
		s.Transit.Phase = PhaseCarrying
		s.Locations[from] = ""
		if from == Stage {
			s.StagedSince = time.Time{}
		}
		return nil
	}); err != nil {
		return err
	}
	return m.finishMove(ctx, r)
}

// finishMove carries and releases the bottle of the current transit, which
// is in the gripper.
func (m *Manager) finishMove(ctx context.Context, r Robot) error {
	s := m.Snapshot()
	t := s.Transit
	toSpot, ok := m.cfg.Spot(t.To)
	if !ok {
		return m.fault(fmt.Sprintf("unknown destination %q for %q", t.To, t.Beverage))
	}
	bev := m.bev(t.Beverage)

	if t.Phase == PhaseCarrying {
		if err := r.Carry(ctx, toSpot, bev, m.others(s, t.To)); err != nil {
			return m.fault(fmt.Sprintf("carrying %q to %q failed: %v; the bottle is in the gripper", t.Beverage, t.To, err))
		}
		if err := m.commit(func(s *State) error { s.Transit.Phase = PhaseReleasing; return nil }); err != nil {
			return err
		}
	}

	if err := r.Release(ctx, toSpot, bev); err != nil {
		holding, herr := r.IsHolding(ctx)
		if herr != nil || holding {
			return m.fault(fmt.Sprintf("releasing %q at %q failed: %v", t.Beverage, t.To, err))
		}
		// Gripper is open: the bottle is down, only the back-off failed.
		m.logger.Warnf("fridge: release reported %v but gripper is empty; treating %q as placed", err, t.Beverage)
	}
	return m.commit(func(s *State) error {
		s.Locations[t.To] = t.Beverage
		s.Transit = nil
		return nil
	})
}

// recover resolves a transit left over from a crash or power failure.
func (m *Manager) recover(ctx context.Context, r Robot) error {
	m.setAction("recovering")
	t := m.Snapshot().Transit
	holding, err := r.IsHolding(ctx)
	if err != nil {
		return fmt.Errorf("fridge recovery: %w", err)
	}
	m.logger.Infof("fridge: recovering move %+v, gripper holding=%v", *t, holding)

	switch {
	case holding && t.Phase == PhasePicking:
		if err := m.commit(func(s *State) error {
			s.Transit.Phase = PhaseCarrying
			s.Locations[t.From] = ""
			return nil
		}); err != nil {
			return err
		}
		return m.finishMove(ctx, r)
	case holding:
		// Carrying or releasing: start the carry over; it re-plans from
		// wherever the arm is.
		if err := m.commit(func(s *State) error { s.Transit.Phase = PhaseCarrying; return nil }); err != nil {
			return err
		}
		return m.finishMove(ctx, r)
	case t.Phase == PhasePicking:
		return m.commit(func(s *State) error { s.Transit = nil; return nil })
	case t.Phase == PhaseReleasing:
		return m.commit(func(s *State) error {
			s.Locations[t.To] = t.Beverage
			s.Transit = nil
			return nil
		})
	default:
		return m.fault(fmt.Sprintf("%q was being carried from %q to %q and the gripper is now empty; find the bottle and use fridge-set", t.Beverage, t.From, t.To))
	}
}

func (m *Manager) fault(msg string) error {
	m.logger.Errorf("fridge: FAULT: %s", msg)
	if err := m.commit(func(s *State) error { s.Fault = msg; return nil }); err != nil {
		return err
	}
	return errors.New(msg)
}

// SetLocation is the operator override: it records what is physically at a
// location ("" for empty).
func (m *Manager) SetLocation(name, id string) error {
	if _, ok := m.cfg.Spot(name); !ok {
		return fmt.Errorf("unknown location %q", name)
	}
	if id != "" {
		if _, ok := m.cfg.beverage(id, m.defaultHeight); !ok {
			return fmt.Errorf("unknown beverage %q", id)
		}
	}
	return m.commit(func(s *State) error {
		s.Locations[name] = id
		if name == Stage {
			s.StagedFrom = ""
			if id == "" {
				s.StagedSince = time.Time{}
			} else {
				s.StagedSince = m.now()
			}
		}
		return nil
	})
}

// ClearFault clears the fault and any transit. The operator must have made
// the state match reality first (SetLocation).
func (m *Manager) ClearFault() error {
	err := m.commit(func(s *State) error {
		s.Fault = ""
		s.Transit = nil
		s.Desired = ""
		return nil
	})
	if err == nil {
		m.poke()
	}
	return err
}

// Retry clears the fault but keeps any interrupted move, so the next Step
// tries to recover it again (for example after an operator cleared a path).
func (m *Manager) Retry() error {
	err := m.commit(func(s *State) error { s.Fault = ""; return nil })
	if err == nil {
		m.poke()
	}
	return err
}

// Restock records a new inventory after the fridge was refilled by hand:
// every hole listed gets that beverage ("" for empty); holes not listed are
// left as they are. The stage is not touched (use SetLocation).
func (m *Manager) Restock(layout map[string]string) error {
	for hole, id := range layout {
		if !m.cfg.isSlot(hole) {
			return fmt.Errorf("%q is not a usable hole", hole)
		}
		if id != "" {
			if _, ok := m.cfg.beverage(id, m.defaultHeight); !ok {
				return fmt.Errorf("unknown beverage %q in %q", id, hole)
			}
		}
	}
	return m.commit(func(s *State) error {
		if s.Transit != nil {
			return fmt.Errorf("a bottle move is in progress")
		}
		for hole, id := range layout {
			s.Locations[hole] = id
		}
		return nil
	})
}

// ResetToConfig forgets everything and starts again from the config's
// initial layout (after a restock).
func (m *Manager) ResetToConfig() error {
	err := m.commit(func(s *State) error {
		*s = *initialState(m.cfg)
		if s.Staged() != "" {
			s.StagedSince = m.now()
		}
		return nil
	})
	if err == nil {
		m.poke()
	}
	return err
}

// Status is the UI view of the fridge.
func (m *Manager) Status() map[string]interface{} {
	m.mu.Lock()
	s := m.state.clone()
	action := m.action
	m.mu.Unlock()

	counts := map[string]int{}
	for name, id := range s.Locations {
		if name != Stage && id != "" {
			counts[id]++
		}
	}
	bevs := []interface{}{}
	for _, b := range m.cfg.Beverages {
		staged := s.Staged() == b.ID
		bevs = append(bevs, map[string]interface{}{
			"id":        b.ID,
			"name":      b.Name,
			"kind":      b.Kind,
			"in_fridge": counts[b.ID],
			"staged":    staged,
			"available": staged || counts[b.ID] > 0,
		})
	}
	slots := map[string]interface{}{}
	for k, v := range s.Locations {
		slots[k] = v
	}
	out := map[string]interface{}{
		"beverages": bevs,
		"staged":    s.Staged(),
		"desired":   s.Desired,
		"action":    action,
		"fault":     s.Fault,
		"locations": slots,
	}
	if d := m.NextDeadline(); !d.IsZero() {
		rem := d.Sub(m.now()).Seconds()
		if rem < 0 {
			rem = 0
		}
		out["staged_seconds_left"] = rem
	}
	if s.Transit != nil {
		out["transit"] = map[string]interface{}{
			"beverage": s.Transit.Beverage, "from": s.Transit.From, "to": s.Transit.To, "phase": s.Transit.Phase,
		}
	}
	return out
}
