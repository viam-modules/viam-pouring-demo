package fridge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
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
	// backs off and returns ErrNothingGrabbed (after any retries).
	Pick(ctx context.Context, from Spot, bev Beverage, others []Occupied) error
	// Carry moves the gripped bottle to the approach height above to.
	Carry(ctx context.Context, to Spot, bev Beverage, others []Occupied) error
	// Release lowers the bottle into to, opens and backs off upward.
	Release(ctx context.Context, to Spot, bev Beverage, others []Occupied) error
	// ObserveTag moves the arm to the tile's observe pose and reads its
	// tag's pose in the world frame several times (Config.TagSampleCount).
	// It returns the samples in which the tag was seen; the manager checks
	// and averages them. The gripper may be holding a bottle.
	ObserveTag(ctx context.Context, tile TileConfig) ([]TagSample, error)
	// IsHolding reports whether the gripper is holding something.
	IsHolding(ctx context.Context) (bool, error)
	// Align centres bev on the stage: for each gripper angle in turn it
	// grips the neck there, lifts it a little, sets it back down and lets
	// go, leaving the gripper open and empty.
	Align(ctx context.Context, bev Beverage, thetasDeg []float64) error
	// Uncork lifts the stopper off bev standing at the stage and sets it in
	// the holder, leaving the gripper open and empty.
	Uncork(ctx context.Context, bev Beverage) error
	// Recork picks the stopper up from the holder and presses it into bev
	// at the stage, leaving the gripper open and empty.
	Recork(ctx context.Context, bev Beverage) error
	// Raise moves the gripper, holding a bottle, straight up along s's
	// bottle axis from wherever it is until it is at least at s's lift
	// height, so the bottle is out of its hole (or off the stage) before a
	// planned move. It does nothing if the gripper is already that high.
	Raise(ctx context.Context, s Spot, bev Beverage) error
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
	// session holds the tags looked at in the current fridge session (one
	// Step or EnsureStaged); each tile is looked at once per session.
	session map[int]bool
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

// lookup resolves a beverage id: admin-page edits first, then config.
func (m *Manager) lookup(s *State, id string) (Beverage, bool) {
	if b, ok := s.Beverages[id]; ok {
		return resolveBeverage(b, m.defaultHeight), true
	}
	return m.cfg.beverage(id, m.defaultHeight)
}

// Beverage resolves a beverage id, admin-page edits included.
func (m *Manager) Beverage(id string) (Beverage, bool) {
	return m.lookup(m.Snapshot(), id)
}

// beverageList is every known beverage: configured ones in config order
// (with any admin edits), then wines added from the admin page by id.
func (m *Manager) beverageList(s *State) []BeverageConfig {
	out := []BeverageConfig{}
	seen := map[string]bool{}
	for _, b := range m.cfg.Beverages {
		if e, ok := s.Beverages[b.ID]; ok {
			b = e
		}
		seen[b.ID] = true
		out = append(out, b)
	}
	extra := []string{}
	for id := range s.Beverages {
		if !seen[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	for _, id := range extra {
		out = append(out, s.Beverages[id])
	}
	return out
}

func (m *Manager) bev(id string) Beverage {
	if b, ok := m.lookup(m.Snapshot(), id); ok {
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
	if _, ok := m.Beverage(id); !ok {
		return fmt.Errorf("unknown beverage %q", id)
	}
	err := m.commit(func(s *State) error {
		if s.Fault != "" {
			return fmt.Errorf("fridge needs attention: %s", s.Fault)
		}
		inTransit := s.Transit != nil && s.Transit.Beverage == id
		if !m.available(s, id) && !inTransit {
			return fmt.Errorf("%q is not available", id)
		}
		s.ReturnRequested = false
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
		// The other arm set it back down: its centring is unknown.
		s.StageThetaDeg = nil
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
	if s.AdminMove != nil {
		return true
	}
	if s.Desired != "" && s.Desired != s.Staged() {
		return true
	}
	if s.ReturnRequested && s.Staged() != "" {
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
	m.newSession()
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

	if s.AdminMove != nil {
		moved = true
		err := m.adminMove(ctx, r, *s.AdminMove)
		_ = m.commit(func(s *State) error { s.AdminMove = nil; return nil })
		return moved, err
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

	if s.ReturnRequested {
		if s.Staged() == "" {
			return moved, m.commit(func(s *State) error { s.ReturnRequested = false; return nil })
		}
		moved = true
		m.setAction("returning")
		m.logger.Infof("fridge: returning %q on request", s.Staged())
		err := m.unstage(ctx, r)
		_ = m.commit(func(s *State) error { s.ReturnRequested = false; return nil })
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
		for _, b := range m.beverageList(s) {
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
		spot, ok := m.knownSpot(s, name)
		if !ok {
			// A tile never looked at: its bottles can't be avoided yet.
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
	// A staged bottle gets its stopper back before it goes anywhere.
	if from == Stage && s.StopperOff {
		if err := m.recork(ctx, r, id); err != nil {
			return err
		}
	}
	// Look at the tiles involved now, while the gripper is empty.
	fromSpot, err := m.spot(ctx, r, from)
	if err != nil {
		return err
	}
	toSpot, err := m.spot(ctx, r, to)
	if err != nil {
		return err
	}
	s = m.Snapshot() // with any new tile looks, for obstacles
	bev := m.bev(id)
	m.logger.Infof("fridge: moving %q from %q to %q", id, from, to)

	if err := m.commit(func(s *State) error {
		theta := PlaceTheta(fromSpot, toSpot)
		s.Transit = &Transit{Beverage: id, From: from, To: to, Phase: PhasePicking, Started: m.now(), PlaceThetaDeg: &theta}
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
			// Got it but the lift (or rise) didn't finish: the bottle may
			// still be in its hole. Lift it straight out before carrying.
			m.logger.Warnf("fridge: pick reported %v but gripper is holding; lifting it out", err)
			if rerr := r.Raise(ctx, fromSpot, bev); rerr != nil {
				return m.fault(fmt.Sprintf("pick of %q at %q failed (%v) with the bottle gripped, and lifting it out failed (%v)", id, from, err, rerr))
			}
		case errors.Is(err, ErrNothingGrabbed):
			// Missed even after the retries. The bottle is most likely still
			// there, just off center (or, at the stage, taken by someone):
			// keep the state as it is and stop for a person.
			_ = m.commit(func(s *State) error { s.Transit = nil; return nil })
			return m.fault(fmt.Sprintf("could not grab %q at %q (%v); check the bottle, then fridge-clear-fault", id, from, err))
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
	return m.finishMove(ctx, r, &toSpot)
}

// finishMove carries and releases the bottle of the current transit, which
// is in the gripper. to is the destination if already resolved; otherwise
// (recovery) the last look at its tile is used, or the tile is looked at
// with the bottle in the gripper.
func (m *Manager) finishMove(ctx context.Context, r Robot, to *Spot) error {
	s := m.Snapshot()
	t := s.Transit
	var toSpot Spot
	if to != nil {
		toSpot = *to
	} else if known, ok := m.knownSpot(s, t.To); ok {
		toSpot = known
	} else {
		m.logger.Warnf("fridge: no earlier look at %q; looking now with the bottle in the gripper", t.To)
		var err error
		if toSpot, err = m.spot(ctx, r, t.To); err != nil {
			return m.fault(fmt.Sprintf("can't locate %q to finish placing %q: %v; the bottle is in the gripper", t.To, t.Beverage, err))
		}
		s = m.Snapshot()
	}
	bev := m.bev(t.Beverage)
	if t.PlaceThetaDeg != nil {
		// Turn the bottle so its label faces the destination's way.
		toSpot.GripThetaDeg = *t.PlaceThetaDeg
	}

	if t.Phase == PhaseCarrying {
		if err := r.Carry(ctx, toSpot, bev, m.others(s, t.To)); err != nil {
			return m.fault(fmt.Sprintf("carrying %q to %q failed: %v; the bottle is in the gripper", t.Beverage, t.To, err))
		}
		if err := m.commit(func(s *State) error { s.Transit.Phase = PhaseReleasing; return nil }); err != nil {
			return err
		}
	}

	if err := r.Release(ctx, toSpot, bev, m.others(s, t.To)); err != nil {
		holding, herr := r.IsHolding(ctx)
		if herr != nil || holding {
			return m.fault(fmt.Sprintf("releasing %q at %q failed: %v", t.Beverage, t.To, err))
		}
		// Gripper is open: the bottle is down, only the back-off failed.
		m.logger.Warnf("fridge: release reported %v but gripper is empty; treating %q as placed", err, t.Beverage)
	}
	return m.commit(func(s *State) error {
		s.Locations[t.To] = t.Beverage
		if t.To == Stage {
			th := toSpot.GripThetaDeg
			s.StageThetaDeg = &th
		}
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
		// The pick may have stopped anywhere between closing the gripper and
		// the end of the lift: get the bottle straight out of its hole first.
		if err := m.raiseAt(ctx, r, t.From, t.Beverage); err != nil {
			return err
		}
		if err := m.commit(func(s *State) error {
			s.Transit.Phase = PhaseCarrying
			s.Locations[t.From] = ""
			return nil
		}); err != nil {
			return err
		}
		return m.finishMove(ctx, r, nil)
	case holding:
		// Carrying or releasing: start the carry over; it re-plans from
		// wherever the arm is. A release may have stopped with the bottle
		// part way into its destination: lift it straight back up first.
		// (A carry runs at full height, after the pick's lift.)
		if t.Phase == PhaseReleasing {
			if err := m.raiseAt(ctx, r, t.To, t.Beverage); err != nil {
				return err
			}
		}
		if err := m.commit(func(s *State) error { s.Transit.Phase = PhaseCarrying; return nil }); err != nil {
			return err
		}
		return m.finishMove(ctx, r, nil)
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

// Uncork takes the staged bottle's stopper off, if it has one and it is
// still on. Call it with the arm free, before a pour.
func (m *Manager) Uncork(ctx context.Context, r Robot) error {
	s := m.Snapshot()
	if s.Fault != "" {
		return fmt.Errorf("fridge needs attention: %s", s.Fault)
	}
	id := s.Staged()
	if id == "" || s.StopperOff || !m.cfg.HasStopper(m.bev(id)) {
		return nil
	}
	m.setAction("uncorking")
	defer m.setAction("")
	if err := m.align(ctx, r, id); err != nil {
		return err
	}
	m.logger.Infof("fridge: taking the stopper off %q", id)
	if err := r.Uncork(ctx, m.bev(id)); err != nil {
		holding, herr := r.IsHolding(ctx)
		if herr != nil || holding {
			return m.fault(fmt.Sprintf("taking the stopper off %q failed (%v); the stopper may be in the gripper", id, err))
		}
		// Gripper empty: either it never got the stopper (still on the
		// bottle) or it let go in the holder. Don't pour a stoppered bottle.
		return m.fault(fmt.Sprintf("taking the stopper off %q failed: %v; check where the stopper is, then fridge-stopper-set and fridge-clear-fault", id, err))
	}
	return m.commit(func(s *State) error { s.StopperOff = true; return nil })
}

// Recork puts the staged bottle's stopper back on, if it is off.
func (m *Manager) Recork(ctx context.Context, r Robot) error {
	s := m.Snapshot()
	if s.Fault != "" {
		return fmt.Errorf("fridge needs attention: %s", s.Fault)
	}
	if s.Staged() == "" || !s.StopperOff {
		return nil
	}
	return m.recork(ctx, r, s.Staged())
}

func (m *Manager) recork(ctx context.Context, r Robot, id string) error {
	m.setAction("recorking")
	defer m.setAction("")
	if err := m.align(ctx, r, id); err != nil {
		return err
	}
	m.logger.Infof("fridge: putting the stopper back on %q", id)
	if err := r.Recork(ctx, m.bev(id)); err != nil {
		return m.fault(fmt.Sprintf("putting the stopper back on %q failed: %v; check where the stopper is, then fridge-stopper-set and fridge-clear-fault", id, err))
	}
	return m.commit(func(s *State) error { s.StopperOff = false; return nil })
}

// AdminStageFrom asks for the bottle in hole name to be brought to the
// stage (the staged bottle, if any, goes back to the fridge first).
func (m *Manager) AdminStageFrom(name string) error {
	if !m.cfg.isSlot(name) {
		return fmt.Errorf("%q is not a usable hole", name)
	}
	err := m.commit(func(s *State) error {
		if s.Fault != "" {
			return fmt.Errorf("fridge needs attention: %s", s.Fault)
		}
		if s.AdminMove != nil || s.Transit != nil {
			return fmt.Errorf("a move is already in progress")
		}
		if s.Locations[name] == "" {
			return fmt.Errorf("%q is empty", name)
		}
		s.AdminMove = &AdminMove{From: name, To: Stage}
		s.Desired = ""
		s.ReturnRequested = false
		return nil
	})
	if err == nil {
		m.poke()
	}
	return err
}

// AdminStore asks for the staged bottle to be put into the empty hole name.
func (m *Manager) AdminStore(name string) error {
	if !m.cfg.isSlot(name) {
		return fmt.Errorf("%q is not a usable hole", name)
	}
	err := m.commit(func(s *State) error {
		if s.Fault != "" {
			return fmt.Errorf("fridge needs attention: %s", s.Fault)
		}
		if s.AdminMove != nil || s.Transit != nil {
			return fmt.Errorf("a move is already in progress")
		}
		if s.Staged() == "" {
			return fmt.Errorf("nothing on the staging area")
		}
		if s.Locations[name] != "" {
			return fmt.Errorf("%q already holds %q", name, s.Locations[name])
		}
		s.AdminMove = &AdminMove{From: Stage, To: name}
		s.Desired = ""
		s.ReturnRequested = false
		return nil
	})
	if err == nil {
		m.poke()
	}
	return err
}

func (m *Manager) adminMove(ctx context.Context, r Robot, a AdminMove) error {
	s := m.Snapshot()
	switch {
	case a.To == Stage:
		id := s.Locations[a.From]
		if id == "" {
			return fmt.Errorf("%q is empty", a.From)
		}
		m.logger.Infof("fridge: admin: bringing %q from %q to the stage", id, a.From)
		if s.Staged() != "" {
			m.setAction("returning")
			if err := m.unstage(ctx, r); err != nil {
				return err
			}
		}
		m.setAction("staging")
		if err := m.move(ctx, r, a.From, Stage); err != nil {
			return err
		}
		return m.commit(func(s *State) error {
			s.StagedFrom = a.From
			s.StagedSince = m.now()
			return nil
		})
	case a.From == Stage:
		if s.Staged() == "" {
			return fmt.Errorf("nothing on the staging area")
		}
		m.logger.Infof("fridge: admin: storing %q in %q", s.Staged(), a.To)
		m.setAction("returning")
		if err := m.move(ctx, r, Stage, a.To); err != nil {
			return err
		}
		return m.commit(func(s *State) error {
			s.StagedFrom = ""
			s.StagedSince = time.Time{}
			return nil
		})
	}
	return fmt.Errorf("unsupported move %q -> %q", a.From, a.To)
}

// SetBeverage adds a wine or edits one (admin page). It is saved with the
// fridge state and overrides a configured beverage with the same id.
func (m *Manager) SetBeverage(b BeverageConfig) error {
	b.ID = strings.TrimSpace(b.ID)
	b.Name = strings.TrimSpace(b.Name)
	if b.ID == "" {
		return fmt.Errorf("a beverage needs an id")
	}
	if b.BottleHeightMm != 0 && (b.BottleHeightMm < 150 || b.BottleHeightMm > 450) {
		return fmt.Errorf("bottle height must be 150-450 mm")
	}
	return m.commit(func(s *State) error {
		if s.Beverages == nil {
			s.Beverages = map[string]BeverageConfig{}
		}
		s.Beverages[b.ID] = b
		return nil
	})
}

// AdminStatus is what the admin page shows: every position of the 2 x 10
// grid (tiles in grid order; holes 1-2 nearest the cart), the stage, and
// every known beverage with its size.
func (m *Manager) AdminStatus() map[string]interface{} {
	m.mu.Lock()
	s := m.state.clone()
	action := m.action
	m.mu.Unlock()

	slots := []interface{}{}
	for i, t := range m.cfg.Tiles {
		col0 := i * 2
		if t.GridIndex != nil {
			col0 = *t.GridIndex * 2
		}
		disabled := map[int]bool{}
		for _, h := range t.DisabledHoles {
			disabled[h] = true
		}
		for h := 1; h <= len(m.cfg.holeOffsets()); h++ {
			name := HoleName(t.TagID, h)
			// Seen from the cart: holes 1-2 are the front row (nearest the
			// cart), and hole 1, left as the tag reads, is on the right.
			row, col := 1, col0+1
			if h >= 3 {
				row = 0
			}
			if h%2 == 0 {
				col = col0
			}
			slots = append(slots, map[string]interface{}{
				"name": name, "tile": t.TagID, "hole": h, "row": row, "col": col,
				"beverage": s.Locations[name], "disabled": disabled[h],
			})
		}
	}
	bevs := []interface{}{}
	for _, b := range m.beverageList(s) {
		rb := resolveBeverage(b, m.defaultHeight)
		_, edited := s.Beverages[b.ID]
		bevs = append(bevs, map[string]interface{}{
			"id": b.ID, "name": b.Name, "kind": b.Kind,
			"bottle_height_mm": rb.BottleHeightMm, "no_stopper": b.NoStopper, "edited": edited,
		})
	}
	out := map[string]interface{}{
		"rows": 2, "cols": 10, "slots": slots, "beverages": bevs,
		"staged": s.Staged(), "fault": s.Fault, "action": action,
		"stopper_off": s.StopperOff, "stopper": m.cfg.Stopper != nil,
	}
	if s.AdminMove != nil {
		out["admin_move"] = map[string]interface{}{"from": s.AdminMove.From, "to": s.AdminMove.To}
	}
	if s.Transit != nil {
		out["transit"] = map[string]interface{}{"beverage": s.Transit.Beverage, "from": s.Transit.From, "to": s.Transit.To}
	}
	return out
}

// AlignThetas are the gripper angles to centre the staged bottle with: one
// grip at 90 degrees to the grip that last set it down, or, when that is
// unknown, two grips (the stage angle and 90 degrees to it).
//
// The two fingers are symmetric, so an angle and the same angle + 180
// centre the bottle the same way; each angle is folded to within 90
// degrees of the stage's own gripper angle, keeping the wrist out of
// awkward turns (at 180 it can run into the arm's cable).
func (m *Manager) AlignThetas(s *State) []float64 {
	base := m.cfg.StageSpot().GripThetaDeg
	fold := func(th float64) float64 {
		d := wrapDeg(th - base)
		if d > 90 {
			d -= 180
		} else if d <= -90 {
			d += 180
		}
		return wrapDeg(base + d)
	}
	if s.StageThetaDeg != nil {
		return []float64{fold(*s.StageThetaDeg + 90)}
	}
	return []float64{fold(base), fold(base + 90)}
}

// align centres the staged bottle before its stopper is handled.
func (m *Manager) align(ctx context.Context, r Robot, id string) error {
	if m.cfg.Stopper == nil || m.cfg.Stopper.NoAlign {
		return nil
	}
	thetas := m.AlignThetas(m.Snapshot())
	m.logger.Infof("fridge: centring %q on the stage (grips at %v deg)", id, thetas)
	if err := r.Align(ctx, m.bev(id), thetas); err != nil {
		holding, herr := r.IsHolding(ctx)
		if herr != nil || holding {
			return m.fault(fmt.Sprintf("centring %q on the stage failed (%v) with the bottle gripped", id, err))
		}
		return m.fault(fmt.Sprintf("centring %q on the stage failed: %v; check the bottle, then fridge-clear-fault", id, err))
	}
	last := thetas[len(thetas)-1]
	return m.commit(func(s *State) error { s.StageThetaDeg = &last; return nil })
}

// SetStopperOff records by hand whether the staged bottle's stopper is in
// the holder.
func (m *Manager) SetStopperOff(off bool) error {
	return m.commit(func(s *State) error { s.StopperOff = off; return nil })
}

// raiseAt lifts the gripped bottle straight up out of location name, using
// the last look at its tile (never a new look: the arm can't go and look
// with the bottle stuck in a hole).
func (m *Manager) raiseAt(ctx context.Context, r Robot, name, bevID string) error {
	spot, ok := m.knownSpot(m.Snapshot(), name)
	if !ok {
		return m.fault(fmt.Sprintf("the gripper holds %q near %q but its position is unknown; lift it out by hand, then fridge-set and fridge-clear-fault", bevID, name))
	}
	if err := r.Raise(ctx, spot, m.bev(bevID)); err != nil {
		return m.fault(fmt.Sprintf("lifting %q out at %q failed: %v; the bottle is in the gripper", bevID, name, err))
	}
	return nil
}

// Halt faults the fridge with reason, unless it is already faulted, so no
// more fridge work runs until a person clears it. The stop command uses it.
func (m *Manager) Halt(reason string) error {
	m.logger.Warnf("fridge: halted: %s", reason)
	return m.commit(func(s *State) error {
		if s.Fault == "" {
			s.Fault = reason
		} else if !strings.HasPrefix(s.Fault, reason) {
			// The interrupted step may have faulted first, on the cancel.
			s.Fault = reason + " (" + s.Fault + ")"
		}
		return nil
	})
}

func (m *Manager) fault(msg string) error {
	m.logger.Errorf("fridge: FAULT: %s", msg)
	if err := m.commit(func(s *State) error { s.Fault = msg; return nil }); err != nil {
		return err
	}
	return errors.New(msg)
}

func (m *Manager) newSession() {
	m.mu.Lock()
	m.session = map[int]bool{}
	m.mu.Unlock()
}

// knownSpot resolves a location without moving: the stage, or a hole of a
// tile that has been looked at before (however long ago).
func (m *Manager) knownSpot(s *State, name string) (Spot, bool) {
	if name == Stage {
		return m.cfg.StageSpot(), true
	}
	tagID, hole, ok := ParseHoleName(name)
	if !ok || !m.cfg.isSlot(name) {
		return Spot{}, false
	}
	obs, ok := s.Tiles[fmt.Sprint(tagID)]
	if !ok {
		return Spot{}, false
	}
	spot, err := m.cfg.HoleSpot(obs, hole)
	return spot, err == nil
}

// spot resolves a location, looking at the hole's tile if its last look is
// not from this session or within tag_cache_sec.
func (m *Manager) spot(ctx context.Context, r Robot, name string) (Spot, error) {
	if name == Stage {
		return m.cfg.StageSpot(), nil
	}
	tagID, hole, ok := ParseHoleName(name)
	if !ok || !m.cfg.isSlot(name) {
		return Spot{}, fmt.Errorf("unknown location %q", name)
	}
	obs, err := m.observe(ctx, r, tagID, false)
	if err != nil {
		return Spot{}, err
	}
	return m.cfg.HoleSpot(obs, hole)
}

func (m *Manager) observe(ctx context.Context, r Robot, tagID int, force bool) (TileObservation, error) {
	key := fmt.Sprint(tagID)
	if !force {
		s := m.Snapshot()
		m.mu.Lock()
		inSession := m.session[tagID]
		m.mu.Unlock()
		if obs, ok := s.Tiles[key]; ok {
			age := m.now().Sub(obs.Time)
			if inSession || (m.cfg.TagCacheSec > 0 && age <= time.Duration(m.cfg.TagCacheSec*float64(time.Second))) {
				return obs, nil
			}
		}
	}
	tile, ok := m.cfg.Tile(tagID)
	if !ok {
		return TileObservation{}, fmt.Errorf("no tile with tag %d", tagID)
	}
	m.mu.Lock()
	prev := m.action
	m.mu.Unlock()
	m.setAction("looking")
	defer m.setAction(prev)
	samples, err := r.ObserveTag(ctx, tile)
	if err != nil {
		return TileObservation{}, fmt.Errorf("looking at tag %d: %w", tagID, err)
	}
	obs, err := m.cfg.CombineSamples(tagID, samples, m.now())
	if err != nil {
		return TileObservation{}, err
	}
	m.logger.Infof("fridge: tag %d at (%.1f, %.1f, %.1f) mm, heading %.1f deg, %d samples, spread %.2f mm, tilt %.1f deg",
		tagID, obs.Pos.X, obs.Pos.Y, obs.Pos.Z, obs.HeadingDeg(), obs.Samples, obs.SpreadMm, obs.TiltDeg)
	if err := m.cfg.CheckHeading(tile, obs); err != nil {
		// Never use a reading from a tile that faces the wrong way: every
		// hole would be in the wrong place.
		return TileObservation{}, m.fault(err.Error())
	}
	if err := m.commit(func(s *State) error {
		if s.Tiles == nil {
			s.Tiles = map[string]TileObservation{}
		}
		s.Tiles[key] = obs
		return nil
	}); err != nil {
		return TileObservation{}, err
	}
	m.mu.Lock()
	if m.session == nil {
		m.session = map[int]bool{}
	}
	m.session[tagID] = true
	m.mu.Unlock()
	return obs, nil
}

// Observe looks at a tile's tag now (operator command) and returns the
// look and its hole spots. Call with the motion lock held.
func (m *Manager) Observe(ctx context.Context, r Robot, tagID int) (TileObservation, []Spot, error) {
	m.newSession()
	obs, err := m.observe(ctx, r, tagID, true)
	if err != nil {
		return obs, nil, err
	}
	return obs, m.HoleSpots(obs), nil
}

// HoleSpots are the spots of every hole of an observed tile.
func (m *Manager) HoleSpots(obs TileObservation) []Spot {
	out := []Spot{}
	for h := 1; h <= m.cfg.HoleCount(); h++ {
		if sp, err := m.cfg.HoleSpot(obs, h); err == nil {
			out = append(out, sp)
		}
	}
	return out
}

// LastObservation is the last look at a tile, if any.
func (m *Manager) LastObservation(tagID int) (TileObservation, bool) {
	obs, ok := m.Snapshot().Tiles[fmt.Sprint(tagID)]
	return obs, ok
}

// SetLocation is the operator override: it records what is physically at a
// location ("" for empty).
func (m *Manager) SetLocation(name, id string) error {
	if name != Stage && !m.cfg.isSlot(name) {
		return fmt.Errorf("unknown location %q", name)
	}
	if id != "" {
		if _, ok := m.Beverage(id); !ok {
			return fmt.Errorf("unknown beverage %q", id)
		}
	}
	return m.commit(func(s *State) error {
		s.Locations[name] = id
		if name == Stage {
			s.StagedFrom = ""
			// A bottle set on the stage by hand wears its stopper.
			s.StopperOff = false
			s.StageThetaDeg = nil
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

// RequestReturn asks for the staged bottle to go back to the fridge as soon
// as the arms are free.
func (m *Manager) RequestReturn() error {
	err := m.commit(func(s *State) error {
		if s.Fault != "" {
			return fmt.Errorf("fridge needs attention: %s", s.Fault)
		}
		if s.Staged() == "" {
			return fmt.Errorf("nothing is staged")
		}
		s.ReturnRequested = true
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
			if _, ok := m.Beverage(id); !ok {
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
	for _, b := range m.beverageList(s) {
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
	if len(s.Tiles) > 0 {
		tiles := map[string]interface{}{}
		for k, o := range s.Tiles {
			tiles[k] = map[string]interface{}{
				"heading_deg": o.HeadingDeg(),
				"age_sec":     m.now().Sub(o.Time).Seconds(),
				"spread_mm":   o.SpreadMm,
				"tilt_deg":    o.TiltDeg,
			}
		}
		out["tiles"] = tiles
	}
	if m.cfg.Stopper != nil {
		out["stopper_off"] = s.StopperOff
	}
	if s.Transit != nil {
		out["transit"] = map[string]interface{}{
			"beverage": s.Transit.Beverage, "from": s.Transit.From, "to": s.Transit.To, "phase": s.Transit.Phase,
		}
	}
	return out
}
