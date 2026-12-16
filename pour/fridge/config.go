// Package fridge tracks the bottles in the refrigerated rack behind the wine
// cart and which one is staged at the vending location, and decides which
// bottle moves the cart has to make. It has no robot dependencies: the arm
// work is done by an implementation of Robot.
package fridge

import (
	"fmt"
	"math"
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

	// Grid is the CNC'd fridge cover: a grid of circular holes, one bottle
	// per hole. It is the only source of fridge slot positions; see
	// HoleCenter.
	Grid GridConfig `json:"grid"`

	// Layout is what each hole holds the first time the module runs (no
	// saved state yet) and after fridge-reset-state, keyed by hole name
	// ("R1C1"). Holes not listed start empty.
	Layout map[string]string `json:"layout,omitempty"`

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
	// lifted above before it is carried, so bottles come straight up out of
	// their holes. Defaults to grid.cover_top_z + carry_clearance_mm.
	MinCarryBaseZ float64 `json:"min_carry_base_z,omitempty"`

	// CarryClearanceMm is how far above the cover the bottle's base is
	// lifted. Default 20.
	CarryClearanceMm float64 `json:"carry_clearance_mm,omitempty"`

	// PlaceDropMm is how far above resting height the bottle is released.
	PlaceDropMm float64 `json:"place_drop_mm,omitempty"`

	// BottleWidthMm is the bottle diameter used for collision geometry.
	BottleWidthMm float64 `json:"bottle_width_mm,omitempty"`

	// GripThetaDeg rotates the top-down gripper about vertical (world
	// frame). The stage can override it.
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

// PlateFrame places the cover plate's coordinate system in the world: the
// plate origin's world X/Y (mm) and the plate's rotation about world Z. Use
// the same origin and axes as the plate's CAD drawing, so hole coordinates
// can be copied from it.
type PlateFrame struct {
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	ThetaDeg float64 `json:"theta_deg,omitempty"`
}

// XY is a position in plate coordinates (mm).
type XY struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// GridConfig describes the holes in the fridge cover. Holes are named
// "R<row>C<col>", 1-based. Columns step along the plate's +X axis and rows
// along its +Y axis, starting from FirstHole.
type GridConfig struct {
	Plate PlateFrame `json:"plate"`
	// FirstHole is the center of hole R1C1 in plate coordinates.
	FirstHole XY `json:"first_hole"`

	Rows       int     `json:"rows"`
	Cols       int     `json:"cols"`
	ColPitchMm float64 `json:"col_pitch_mm"`
	RowPitchMm float64 `json:"row_pitch_mm"`
	// EvenRowOffsetMm shifts rows 2, 4, ... along +X, for a staggered
	// (hexagonal) pattern. 0 for a square grid.
	EvenRowOffsetMm float64 `json:"even_row_offset_mm,omitempty"`

	// HoleDiameterMm is checked against bottle_width_mm.
	HoleDiameterMm float64 `json:"hole_diameter_mm,omitempty"`

	// BottleBaseZ is the world Z of the fridge floor the bottles stand on.
	BottleBaseZ float64 `json:"bottle_base_z"`
	// CoverTopZ is the world Z of the cover's top surface.
	CoverTopZ float64 `json:"cover_top_z"`

	// DisabledHoles are holes never used (unreachable, blocked, ...).
	DisabledHoles []string `json:"disabled_holes,omitempty"`
}

// HoleName is the name of the hole at a 1-based row and column.
func HoleName(row, col int) string {
	return fmt.Sprintf("R%dC%d", row, col)
}

// ParseHoleName is the inverse of HoleName.
func ParseHoleName(name string) (row, col int, ok bool) {
	var extra string
	n, _ := fmt.Sscanf(name+" .", "R%dC%d %s", &row, &col, &extra)
	if n != 3 || extra != "." || HoleName(row, col) != name {
		return 0, 0, false
	}
	return row, col, true
}

// HoleCenterOnPlate is a hole's center in plate coordinates.
func (g *GridConfig) HoleCenterOnPlate(row, col int) XY {
	x := g.FirstHole.X + float64(col-1)*g.ColPitchMm
	if row%2 == 0 {
		x += g.EvenRowOffsetMm
	}
	return XY{X: x, Y: g.FirstHole.Y + float64(row-1)*g.RowPitchMm}
}

// HoleCenter is the one place fridge positions come from: the world X/Y of
// the hole at a 1-based row and column, at the fridge floor (BottleBaseZ),
// where a bottle in that hole stands.
func (g *GridConfig) HoleCenter(row, col int) (Point, error) {
	if row < 1 || row > g.Rows || col < 1 || col > g.Cols {
		return Point{}, fmt.Errorf("hole %s is outside the %dx%d grid", HoleName(row, col), g.Rows, g.Cols)
	}
	p := g.HoleCenterOnPlate(row, col)
	th := g.Plate.ThetaDeg * math.Pi / 180
	sin, cos := math.Sincos(th)
	return Point{
		X: g.Plate.X + p.X*cos - p.Y*sin,
		Y: g.Plate.Y + p.X*sin + p.Y*cos,
		Z: g.BottleBaseZ,
	}, nil
}

func (g *GridConfig) disabled(name string) bool {
	for _, d := range g.DisabledHoles {
		if d == name {
			return true
		}
	}
	return false
}

// SlotNames lists the usable holes, row by row.
func (c *Config) SlotNames() []string {
	out := []string{}
	for r := 1; r <= c.Grid.Rows; r++ {
		for col := 1; col <= c.Grid.Cols; col++ {
			n := HoleName(r, col)
			if !c.Grid.disabled(n) {
				out = append(out, n)
			}
		}
	}
	return out
}

func (c *Config) isSlot(name string) bool {
	r, col, ok := ParseHoleName(name)
	return ok && r >= 1 && r <= c.Grid.Rows && col >= 1 && col <= c.Grid.Cols && !c.Grid.disabled(name)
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
	g := c.Grid
	if g.Rows < 1 || g.Cols < 1 {
		return fmt.Errorf("fridge: grid needs rows and cols")
	}
	if (g.Rows > 1 && g.RowPitchMm <= 0) || (g.Cols > 1 && g.ColPitchMm <= 0) {
		return fmt.Errorf("fridge: grid pitches must be positive")
	}
	if g.CoverTopZ < g.BottleBaseZ {
		return fmt.Errorf("fridge: grid cover_top_z is below bottle_base_z")
	}
	if g.HoleDiameterMm > 0 && c.BottleWidth() > g.HoleDiameterMm {
		return fmt.Errorf("fridge: bottle_width_mm %v is wider than the holes (%v)", c.BottleWidth(), g.HoleDiameterMm)
	}
	for _, d := range g.DisabledHoles {
		if r, col, ok := ParseHoleName(d); !ok || r > g.Rows || col > g.Cols {
			return fmt.Errorf("fridge: disabled hole %q is not in the grid", d)
		}
	}
	if len(c.SlotNames()) == 0 {
		return fmt.Errorf("fridge: every hole is disabled")
	}
	for hole, bev := range c.Layout {
		if !c.isSlot(hole) {
			return fmt.Errorf("fridge: layout hole %q is not a usable hole", hole)
		}
		if bev != "" && !ids[bev] {
			return fmt.Errorf("fridge: layout hole %q has unknown beverage %q", hole, bev)
		}
	}
	if c.Stage.Beverage != "" && !ids[c.Stage.Beverage] {
		return fmt.Errorf("fridge: stage has unknown beverage %q", c.Stage.Beverage)
	}
	if c.NeckGripFromTopMm < 0 || c.ApproachClearanceMm < 0 || c.PlaceDropMm < 0 || c.BottleWidthMm < 0 || c.CarryClearanceMm < 0 {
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
	if minZ := c.minCarryBaseZ() + bev.BottleHeightMm - c.NeckGripFromTop(); z < minZ {
		z = minZ
	}
	return Point{g.X, g.Y, z}
}

func (c *Config) minCarryBaseZ() float64 {
	if c.MinCarryBaseZ != 0 {
		return c.MinCarryBaseZ
	}
	return c.Grid.CoverTopZ + orDefault(c.CarryClearanceMm, 20)
}

// HoleGripPoint is the gripper position for bev in the hole at a 1-based
// row and column: above the hole center from HoleCenter, at neck height.
// It also returns the hover point above it.
func (c *Config) HoleGripPoint(row, col int, bev Beverage) (grip, hover Point, err error) {
	if _, err := c.Grid.HoleCenter(row, col); err != nil {
		return Point{}, Point{}, err
	}
	spot, ok := c.Spot(HoleName(row, col))
	if !ok {
		return Point{}, Point{}, fmt.Errorf("hole %s is disabled", HoleName(row, col))
	}
	return c.GripPoint(spot, bev), c.HoverPoint(spot, bev), nil
}

// Beverage resolves a beverage id, using defaultHeight when it has no
// bottle height of its own.
func (c *Config) Beverage(id string, defaultHeight float64) (Beverage, bool) {
	return c.beverage(id, defaultHeight)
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
	if !c.isSlot(name) {
		return Spot{}, false
	}
	r, col, _ := ParseHoleName(name)
	p, err := c.Grid.HoleCenter(r, col)
	if err != nil {
		return Spot{}, false
	}
	return Spot{Name: name, Base: p, GripThetaDeg: c.GripThetaDeg}, true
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
