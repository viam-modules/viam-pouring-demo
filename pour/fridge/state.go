package fridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const stateVersion = 1

// Transit phases, saved before each step so a power failure leaves a record
// of where the bottle could be.
const (
	// PhasePicking: the arm is going for the bottle; it is still at From
	// unless the gripper is holding it.
	PhasePicking = "picking"
	// PhaseCarrying: the bottle left From and is in the gripper.
	PhaseCarrying = "carrying"
	// PhaseReleasing: the bottle is being lowered into To; once the gripper
	// is open it is at To.
	PhaseReleasing = "releasing"
)

// Transit is a bottle move in progress.
type Transit struct {
	Beverage string    `json:"beverage"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Phase    string    `json:"phase"`
	Started  time.Time `json:"started"`
	// PlaceThetaDeg is the gripper angle to place with, chosen when the move
	// started so the label ends up facing the destination's way (see
	// Config.StageLabelTurnDeg). Nil: the destination's own angle.
	PlaceThetaDeg *float64 `json:"place_theta_deg,omitempty"`
}

// AdminMove is one bottle move asked for from the admin page.
type AdminMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// State is what is persisted to disk.
type State struct {
	Version int `json:"version"`

	// Locations maps every location ("stage" and each slot) to the beverage
	// standing there, or "" if it is empty.
	Locations map[string]string `json:"locations"`

	// StagedSince is when the staged bottle arrived or was last poured.
	StagedSince time.Time `json:"staged_since,omitempty"`
	// StagedFrom is the slot the staged bottle came from; it goes back there
	// if that slot is still empty.
	StagedFrom string `json:"staged_from,omitempty"`

	// LastServed is the last beverage poured; it is restaged when a guest
	// arrives after the bottle went back to the fridge.
	LastServed string `json:"last_served,omitempty"`

	// Desired is a guest's pending choice.
	Desired string `json:"desired,omitempty"`

	// ReturnRequested asks for the staged bottle to go back to the fridge
	// now (operator command).
	ReturnRequested bool `json:"return_requested,omitempty"`

	Transit *Transit `json:"transit,omitempty"`

	// StopperOff: the staged bottle's stopper is in the holder (taken off
	// for pouring); it goes back on before the bottle leaves the stage.
	StopperOff bool `json:"stopper_off,omitempty"`

	// StageThetaDeg is the gripper angle the staged bottle was last set down
	// with by the fridge arm (it is centred along that grip). Nil when
	// unknown: set down by hand or by the other arm.
	StageThetaDeg *float64 `json:"stage_theta_deg,omitempty"`

	// AdminMove is an operator's request (admin page) to move one bottle:
	// from a hole to the stage, or from the stage to an empty hole.
	AdminMove *AdminMove `json:"admin_move,omitempty"`

	// Beverages are wines added or edited from the admin page, by id. They
	// override a configured beverage with the same id.
	Beverages map[string]BeverageConfig `json:"beverages,omitempty"`

	// Fault stops all automatic moves until an operator clears it.
	Fault string `json:"fault,omitempty"`

	// Tiles holds the last look at each tile's tag, keyed by tag ID.
	Tiles map[string]TileObservation `json:"tiles,omitempty"`

	UpdatedAt time.Time `json:"updated_at"`
}

// Staged is the beverage at the stage, or "".
func (s *State) Staged() string {
	return s.Locations[Stage]
}

func (s *State) clone() *State {
	c := *s
	c.Locations = make(map[string]string, len(s.Locations))
	for k, v := range s.Locations {
		c.Locations[k] = v
	}
	if s.Transit != nil {
		t := *s.Transit
		c.Transit = &t
	}
	if s.StageThetaDeg != nil {
		v := *s.StageThetaDeg
		c.StageThetaDeg = &v
	}
	if s.AdminMove != nil {
		a := *s.AdminMove
		c.AdminMove = &a
	}
	if s.Beverages != nil {
		c.Beverages = make(map[string]BeverageConfig, len(s.Beverages))
		for k, v := range s.Beverages {
			c.Beverages[k] = v
		}
	}
	if s.Tiles != nil {
		c.Tiles = make(map[string]TileObservation, len(s.Tiles))
		for k, v := range s.Tiles {
			c.Tiles[k] = v
		}
	}
	return &c
}

// initialState builds the state used when nothing is saved yet.
func initialState(c *Config) *State {
	s := &State{Version: stateVersion, Locations: map[string]string{Stage: c.Stage.Beverage}}
	for _, n := range c.SlotNames() {
		s.Locations[n] = c.Layout[n]
	}
	return s
}

// reconcile fits a saved state to the current config: new slots get their
// configured beverage, removed slots are dropped. It returns notes for the
// log.
func reconcile(s *State, c *Config) []string {
	notes := []string{}
	if s.Locations == nil {
		s.Locations = map[string]string{}
	}
	want := map[string]string{Stage: c.Stage.Beverage}
	for _, n := range c.SlotNames() {
		want[n] = c.Layout[n]
	}
	for name, bev := range want {
		if _, ok := s.Locations[name]; !ok {
			s.Locations[name] = bev
			notes = append(notes, fmt.Sprintf("new location %q starts with %q", name, bev))
		}
	}
	for name, bev := range s.Locations {
		if _, ok := want[name]; !ok {
			delete(s.Locations, name)
			if bev != "" {
				notes = append(notes, fmt.Sprintf("location %q is no longer configured; forgot its %q bottle", name, bev))
			}
		}
	}
	if s.StagedFrom != "" {
		if _, ok := want[s.StagedFrom]; !ok {
			s.StagedFrom = ""
		}
	}
	for k := range s.Tiles {
		var id int
		if _, err := fmt.Sscanf(k, "%d", &id); err != nil {
			delete(s.Tiles, k)
			continue
		}
		if _, ok := c.Tile(id); !ok {
			delete(s.Tiles, k)
		}
	}
	if s.Transit != nil {
		_, okFrom := want[s.Transit.From]
		_, okTo := want[s.Transit.To]
		if !okFrom || !okTo {
			s.Fault = fmt.Sprintf("interrupted move of %q from %q to %q refers to a location no longer configured", s.Transit.Beverage, s.Transit.From, s.Transit.To)
			notes = append(notes, s.Fault)
		}
	}
	return notes
}

// Store saves State as JSON, atomically, so a power cut leaves either the old
// or the new file.
type Store struct {
	Path string
}

// DefaultStatePath is $VIAM_MODULE_DATA/fridge-state.json, falling back to
// the user cache dir when the module runs outside viam-server.
func DefaultStatePath() string {
	dir := os.Getenv("VIAM_MODULE_DATA")
	if dir == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(cache, "viam-pouring-demo")
		} else {
			dir = os.TempDir()
		}
	}
	return filepath.Join(dir, "fridge-state.json")
}

// Load reads the state. It returns (nil, nil) if there is no file yet.
func (st *Store) Load() (*State, error) {
	data, err := os.ReadFile(st.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &State{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("corrupt fridge state %s: %w", st.Path, err)
	}
	if s.Version != stateVersion {
		return nil, fmt.Errorf("fridge state %s has version %d, want %d", st.Path, s.Version, stateVersion)
	}
	return s, nil
}

// Save writes the state to a temp file, fsyncs it, renames it over the old
// file and fsyncs the directory.
func (st *Store) Save(s *State) (err error) {
	dir := filepath.Dir(st.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".fridge-state-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, st.Path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
