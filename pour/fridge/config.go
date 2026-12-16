// Package fridge tracks the bottles in the refrigerated rack behind the wine
// cart and which one is staged at the vending location, and decides which
// bottle moves the cart has to make. It has no robot dependencies: the arm
// work is done by an implementation of Robot.
package fridge

import (
	"fmt"
	"time"
)

// Stage is the location name of the fixed vending position the bottle arm
// grabs the bottle from. Slot names may not use it.
const Stage = "stage"

const (
	defaultStagedTimeout     = 15 * time.Minute
	defaultNeckGripFromTopMm = 35
	defaultApproachMm        = 120
	defaultPlaceDropMm       = 3
	defaultBottleWidthMm     = 80
)

// Config is the "fridge" attribute of the vinocart service.
type Config struct {
	// Beverages are the options shown to guests.
	Beverages []BeverageConfig `json:"beverages"`

	// Slots are the predetermined bottle positions inside the fridge.
	Slots []SlotConfig `json:"slots"`

	// Stage is where the vending bottle stands; it must match where the
	// bottle arm's saved positions pick it up.
	Stage StageConfig `json:"stage"`

	// StagedTimeoutSec is how long a bottle may sit at the stage, since it was
	// staged or last poured, before it goes back to the fridge. 0 means the
	// default (900 s); a negative value never returns it.
	StagedTimeoutSec float64 `json:"staged_timeout_sec,omitempty"`

	// NeckGripFromTopMm is how far below the top of the bottle the fingers
	// close.
	NeckGripFromTopMm float64 `json:"neck_grip_from_top_mm,omitempty"`

	// ApproachClearanceMm is how far above the grip point the gripper lines up
	// before it moves straight down.
	ApproachClearanceMm float64 `json:"approach_clearance_mm,omitempty"`

	// MinCarryBaseZ is the world Z (mm) the bottom of a gripped bottle must be
	// lifted above before it is carried; set it a little above the top of the
	// fridge walls so bottles come straight up out of the rack.
	MinCarryBaseZ float64 `json:"min_carry_base_z,omitempty"`

	// PlaceDropMm is how far above resting height the bottle is released.
	PlaceDropMm float64 `json:"place_drop_mm,omitempty"`

	// BottleWidthMm is the bottle diameter used for collision geometry.
	BottleWidthMm float64 `json:"bottle_width_mm,omitempty"`

	// GripThetaDeg rotates the top-down gripper about vertical. Slots and the
	// stage can override it.
	GripThetaDeg float64 `json:"grip_theta_deg,omitempty"`

	// Arm and Gripper do every fridge move. They default to the cart's
	// arm_name / gripper_name, which is the left arm.
	Arm     string `json:"arm,omitempty"`
	Gripper string `json:"gripper,omitempty"`

	// StageObstacleFrames are configured obstacles that stand in for the
	// staged bottle (for example obstacle-right-bottle); the fridge gripper is
	// allowed to touch them while it grips at the stage.
	StageObstacleFrames []string `json:"stage_obstacle_frames,omitempty"`

	// PostPositions are arm-position-saver steps (same shape as a positions
	// step) run after a fridge session so the arm ends somewhere the demo's
	// saved joint moves can start from.
	PostPositions [][]string `json:"post_positions,omitempty"`

	// StateFile overrides where state is saved. By default it is
	// $VIAM_MODULE_DATA/fridge-state.json.
	StateFile string `json:"state_file,omitempty"`
}

// BeverageConfig is one drink option.
type BeverageConfig struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Kind is free text for the UI, e.g. "red", "white", "water".
	Kind string `json:"kind,omitempty"`
	// BottleHeightMm defaults to the cart's bottle_height.
	BottleHeightMm float64 `json:"bottle_height_mm,omitempty"`
}

// SlotConfig is one bottle position in the fridge. X, Y, Z are the center of
// the bottle's base in the world frame, in millimeters.
type SlotConfig struct {
	Name string  `json:"name"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Z    float64 `json:"z"`
	// Beverage is what this slot holds the first time the module runs (no
	// saved state yet). Empty means the slot starts empty.
	Beverage     string   `json:"beverage,omitempty"`
	GripThetaDeg *float64 `json:"grip_theta_deg,omitempty"`
}

// StageConfig is the vending position. X, Y, Z are the center of the
// bottle's base in the world frame.
type StageConfig struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
	// Beverage is what is staged the first time the module runs.
	Beverage     string   `json:"beverage,omitempty"`
	GripThetaDeg *float64 `json:"grip_theta_deg,omitempty"`
}

// Validate checks the config. defaultBottleHeight is the cart's
// bottle_height.
func (c *Config) Validate(defaultBottleHeight float64) error {
	if len(c.Beverages) == 0 {
		return fmt.Errorf("fridge: need at least one beverage")
	}
	ids := map[string]bool{}
	for i, b := range c.Beverages {
		if b.ID == "" {
			return fmt.Errorf("fridge: beverages[%d] needs an id", i)
		}
		if ids[b.ID] {
			return fmt.Errorf("fridge: duplicate beverage id %q", b.ID)
		}
		ids[b.ID] = true
		if b.BottleHeightMm <= 0 && defaultBottleHeight <= 0 {
			return fmt.Errorf("fridge: beverage %q has no bottle height", b.ID)
		}
	}
	if len(c.Slots) == 0 {
		return fmt.Errorf("fridge: need at least one slot")
	}
	names := map[string]bool{}
	for i, s := range c.Slots {
		if s.Name == "" {
			return fmt.Errorf("fridge: slots[%d] needs a name", i)
		}
		if s.Name == Stage {
			return fmt.Errorf("fridge: slot name %q is reserved", Stage)
		}
		if names[s.Name] {
			return fmt.Errorf("fridge: duplicate slot name %q", s.Name)
		}
		names[s.Name] = true
		if s.Beverage != "" && !ids[s.Beverage] {
			return fmt.Errorf("fridge: slot %q has unknown beverage %q", s.Name, s.Beverage)
		}
	}
	if c.Stage.Beverage != "" && !ids[c.Stage.Beverage] {
		return fmt.Errorf("fridge: stage has unknown beverage %q", c.Stage.Beverage)
	}
	if c.NeckGripFromTopMm < 0 || c.ApproachClearanceMm < 0 || c.PlaceDropMm < 0 || c.BottleWidthMm < 0 {
		return fmt.Errorf("fridge: distances must not be negative")
	}
	return nil
}

// StagedTimeout returns how long a bottle stays staged; 0 means forever.
func (c *Config) StagedTimeout() time.Duration {
	switch {
	case c.StagedTimeoutSec < 0:
		return 0
	case c.StagedTimeoutSec == 0:
		return defaultStagedTimeout
	default:
		return time.Duration(c.StagedTimeoutSec * float64(time.Second))
	}
}

func orDefault(v, d float64) float64 {
	if v > 0 {
		return v
	}
	return d
}

// NeckGripFromTop is the grip depth below the bottle top, in mm.
func (c *Config) NeckGripFromTop() float64 {
	return orDefault(c.NeckGripFromTopMm, defaultNeckGripFromTopMm)
}

// ApproachClearance is the hover distance above the grip point, in mm.
func (c *Config) ApproachClearance() float64 {
	return orDefault(c.ApproachClearanceMm, defaultApproachMm)
}

// GripPoint is where the fingers close on bev standing at s.
func (c *Config) GripPoint(s Spot, bev Beverage) Point {
	return Point{s.Base.X, s.Base.Y, s.Base.Z + bev.BottleHeightMm - c.NeckGripFromTop()}
}

// HoverPoint is above the grip point: the approach height, raised if needed
// so the bottle's base clears MinCarryBaseZ.
func (c *Config) HoverPoint(s Spot, bev Beverage) Point {
	g := c.GripPoint(s, bev)
	z := g.Z + c.ApproachClearance()
	if minZ := c.MinCarryBaseZ + bev.BottleHeightMm - c.NeckGripFromTop(); c.MinCarryBaseZ != 0 && z < minZ {
		z = minZ
	}
	return Point{g.X, g.Y, z}
}

// PlaceDrop is the release height above resting height, in mm.
func (c *Config) PlaceDrop() float64 {
	return orDefault(c.PlaceDropMm, defaultPlaceDropMm)
}

// BottleWidth is the bottle diameter, in mm.
func (c *Config) BottleWidth() float64 {
	return orDefault(c.BottleWidthMm, defaultBottleWidthMm)
}

// Point is a world-frame position in mm.
type Point struct{ X, Y, Z float64 }

// Spot is a resolved bottle location.
type Spot struct {
	Name string
	// Base is the center of the bottle's base.
	Base         Point
	GripThetaDeg float64
}

// Spot resolves a location name ("stage" or a slot name).
func (c *Config) Spot(name string) (Spot, bool) {
	if name == Stage {
		s := Spot{Name: Stage, Base: Point{c.Stage.X, c.Stage.Y, c.Stage.Z}, GripThetaDeg: c.GripThetaDeg}
		if c.Stage.GripThetaDeg != nil {
			s.GripThetaDeg = *c.Stage.GripThetaDeg
		}
		return s, true
	}
	for _, sl := range c.Slots {
		if sl.Name == name {
			s := Spot{Name: sl.Name, Base: Point{sl.X, sl.Y, sl.Z}, GripThetaDeg: c.GripThetaDeg}
			if sl.GripThetaDeg != nil {
				s.GripThetaDeg = *sl.GripThetaDeg
			}
			return s, true
		}
	}
	return Spot{}, false
}

// Beverage is a resolved drink option.
type Beverage struct {
	ID             string
	Name           string
	Kind           string
	BottleHeightMm float64
}

func (c *Config) beverage(id string, defaultHeight float64) (Beverage, bool) {
	for _, b := range c.Beverages {
		if b.ID == id {
			return Beverage{ID: b.ID, Name: b.Name, Kind: b.Kind, BottleHeightMm: orDefault(b.BottleHeightMm, defaultHeight)}, true
		}
	}
	return Beverage{}, false
}
