// Package fridge tracks the bottles in the refrigerated rack behind the wine
// cart and which one is staged at the vending location, and decides which
// bottle moves the cart has to make. It has no robot dependencies: the arm
// and camera work is done by an implementation of Robot.
//
// The fridge cover is made of tiles. Each tile has an AprilTag (tag25h9) at
// its center and bottle holes at fixed offsets from the tag. Hole positions
// are never configured directly: they come from looking at the tile's tag
// (see Config.HoleSpot).
package fridge

import (
	"fmt"
	"math"
	"time"
)

// Stage is the location name of the fixed vending position the bottle arm
// grabs the bottle from.
const Stage = "stage"

// MaxTagID is the highest tag25h9 ID.
const MaxTagID = 34

const (
	defaultStagedTimeout     = 15 * time.Minute
	defaultNeckGripFromTopMm = 35
	defaultApproachMm        = 120
	defaultCarryClearanceMm  = 20
	defaultPlaceDropMm       = 3
	defaultPickRetryMm       = 10
	defaultSlowPlaceMm       = 40
	defaultTravelSpeed       = 100
	defaultBottleWidthMm     = 80
	defaultTagSamples        = 5
	defaultMaxTagTiltDeg     = 20
	defaultMaxTagSpreadMm    = 3
)

// DefaultHoleOffsets are the four holes of the 9 x 12 in cover tile, in mm
// from the tag center in the tag's frame: x to the right and y down as the
// tag reads (the tile SVG's axes). Holes are numbered 1-4: top-left,
// top-right, bottom-left, bottom-right.
var DefaultHoleOffsets = []XY{
	{X: -57.15, Y: -66.675},
	{X: 57.15, Y: -66.675},
	{X: -57.15, Y: 66.675},
	{X: 57.15, Y: 66.675},
}

// Config is the "fridge" attribute of the vinocart service.
type Config struct {
	// Beverages are the options shown to guests.
	Beverages []BeverageConfig `json:"beverages"`

	// Tiles are the cover tiles in use, each found by its AprilTag.
	Tiles []TileConfig `json:"tiles"`

	// HoleOffsetsMm are the hole centers relative to a tile's tag, in the
	// tag's frame (x right, y down as the tag reads). Defaults to
	// DefaultHoleOffsets.
	HoleOffsetsMm []XY `json:"hole_offsets_mm,omitempty"`

	// CoverTopAboveFloorMm is the height of the cover's top surface (where
	// the tags are) above the fridge floor the bottles stand on.
	CoverTopAboveFloorMm float64 `json:"cover_top_above_floor_mm"`

	// FloorTiltDeg is how far the fridge floor is tilted from level. Bottles
	// stand perpendicular to it, so they lean by this much and are picked
	// and placed along their own axis, with the gripper tilted to match.
	// Measured, not taken from the tag: a tag's tilt reading is too noisy.
	FloorTiltDeg float64 `json:"floor_tilt_deg,omitempty"`
	// FloorTiltAzimuthDeg is the direction the bottles lean (downhill), in
	// degrees from world +X toward +Y. 0 means the floor is lowest toward +X.
	FloorTiltAzimuthDeg float64 `json:"floor_tilt_azimuth_deg,omitempty"`

	// WallTopAboveFloorMm is the height of the fridge walls above its
	// floor. Bottles are lifted until their base clears the higher of the
	// cover and the walls before they are carried.
	WallTopAboveFloorMm float64 `json:"wall_top_above_floor_mm,omitempty"`

	// TagTracker is a pose tracker (viam:apriltag:pose_tracker, tag25h9)
	// on a camera mounted on the fridge arm.
	TagTracker string `json:"tag_tracker"`

	// TagSamples is how many tag poses are read and averaged per look.
	// Default 5.
	TagSamples int `json:"tag_samples,omitempty"`
	// MaxTagTiltDeg rejects tag poses whose normal is further than this from
	// vertical. It catches a wrong camera frame or a misread tag, not normal
	// tilt noise (a small tag's tilt is its least accurate reading). Default
	// 20.
	MaxTagTiltDeg float64 `json:"max_tag_tilt_deg,omitempty"`
	// MaxTagSpreadMm rejects a look whose samples disagree by more than this.
	// Default 3.
	MaxTagSpreadMm float64 `json:"max_tag_spread_mm,omitempty"`
	// TagCacheSec reuses a tile's last look for this long. With 0 (default)
	// a tile is looked at once per fridge session (one swap, one return).
	TagCacheSec float64 `json:"tag_cache_sec,omitempty"`

	// Layout is what each hole holds the first time the module runs (no
	// saved state yet) and after fridge-reset-state, keyed by hole name
	// ("T0-1"). Holes not listed start empty.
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

	// MinCarryBaseZ overrides, as an absolute world Z, how high the bottom of
	// a gripped bottle is lifted before it is carried.
	MinCarryBaseZ float64 `json:"min_carry_base_z,omitempty"`

	// CarryClearanceMm is how far above the cover/walls (or the stage
	// surface) the bottle's base is lifted. Default 20.
	CarryClearanceMm float64 `json:"carry_clearance_mm,omitempty"`

	// CarryPullInMm shifts the full-height carry point above a fridge hole
	// horizontally (Z is ignored), normally toward the arm, so far holes do
	// not need the arm at full reach and full height at once. The bottle
	// gets there from just above the cover with a planned move.
	CarryPullInMm Point `json:"carry_pull_in_mm,omitempty"`

	// PlaceDropMm is how far above resting height the bottle is released.
	PlaceDropMm float64 `json:"place_drop_mm,omitempty"`

	// HolePlaceDropMm overrides PlaceDropMm for fridge holes. It may be
	// negative: the release point is then that far below the modeled floor,
	// for a floor that sits lower than the model (the pads slip a little on
	// the glass rather than drop the bottle). Unset: PlaceDropMm.
	HolePlaceDropMm *float64 `json:"hole_place_drop_mm,omitempty"`

	// TravelSpeedSetting is the xArm speed and acceleration for planned moves with
	// an empty gripper that don't go near a bottle: to the tag observe
	// pose, to just above a bottle, to park. Moves holding a bottle stay at
	// 50, and straight moves at a bottle at 25. Default 100.
	TravelSpeedSetting float64 `json:"travel_speed,omitempty"`

	// SlowPlaceMm is the last part of a place descent done at low speed, so
	// the bottle is set down gently. Default 40; negative turns it off.
	SlowPlaceMm float64 `json:"slow_place_mm,omitempty"`

	// PickRetryOffsetMm: when a pick from a fridge hole closes on nothing,
	// the pick is tried once more this far toward world +X and once toward
	// -X. Default 10; negative disables the retries.
	PickRetryOffsetMm float64 `json:"pick_retry_offset_mm,omitempty"`

	// BottleWidthMm is the bottle diameter used for collision geometry.
	BottleWidthMm float64 `json:"bottle_width_mm,omitempty"`

	// PourAfterSelect runs the full demo once a guest's selection is staged
	// (or at once if it already is), when a glass is on the table. Manual
	// mode only: in loop mode the loop pours whenever a glass shows up.
	PourAfterSelect bool `json:"pour_after_select,omitempty"`

	// Stopper, when set, takes stoppers off before pouring and puts them
	// back before a bottle leaves the stage.
	Stopper *StopperConfig `json:"stopper,omitempty"`

	// MaxHeadingErrorDeg is how far a tile's tag may read from its
	// heading_deg. Default 30.
	MaxHeadingErrorDeg float64 `json:"max_heading_error_deg,omitempty"`

	// StageLabelTurnDeg is how far a bottle is turned about its axis
	// between the fridge and the stage, in gripper-angle degrees (positive
	// turns it clockwise seen from above). Bottles stand in the fridge with
	// their labels facing the front; at the stage the label faces this much
	// further round, toward the guest. The turn is undone on the way back,
	// so a returned bottle faces the front again. Default 0.
	StageLabelTurnDeg float64 `json:"stage_label_turn_deg,omitempty"`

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

	// ParkPose, if set, is a gripper pose (world frame) the arm moves to,
	// with motion planning, after each fridge session.
	ParkPose *PoseConfig `json:"park_pose,omitempty"`

	// StateFile overrides where state is saved. By default it is
	// $VIAM_MODULE_DATA/fridge-state.json.
	StateFile string `json:"state_file,omitempty"`

	// defaultBottleHeight is the cart's bottle_height, set by Validate.
	defaultBottleHeight float64
}

// tallestBottle is the tallest configured bottle, in mm.
func (c *Config) tallestBottle() float64 {
	h := 0.0
	for _, b := range c.Beverages {
		h = math.Max(h, orDefault(b.BottleHeightMm, c.defaultBottleHeight))
	}
	return h
}

// BeverageConfig is one drink option.
type BeverageConfig struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Kind is free text for the UI, e.g. "red", "white", "water".
	Kind string `json:"kind,omitempty"`
	// BottleHeightMm defaults to the cart's bottle_height.
	BottleHeightMm float64 `json:"bottle_height_mm,omitempty"`
	// NoStopper: this bottle has no stopper to take off before pouring,
	// when the stopper block is configured.
	NoStopper bool `json:"no_stopper,omitempty"`
}

// StopperConfig turns on taking each bottle's stopper (a Vacu Vin vacuum
// stopper) off before a pour and putting it back before the bottle leaves
// the stage. The fridge arm lifts it off the staged bottle, sets it in a
// holder beside the stage, and later picks it up and presses it back in.
type StopperConfig struct {
	// Holder is where the gripper closes on a stopper sitting in its holder
	// (world frame, mm).
	Holder Point `json:"holder"`
	// GripAboveBottleMm is how far above the top of the bottle (its
	// configured height) the gripper closes on a stopper that is in the
	// bottle. Default 12.
	GripAboveBottleMm float64 `json:"grip_above_bottle_mm,omitempty"`
	// PullMm is how far the stopper is pulled straight up, slowly, to get it
	// out of the neck. Default 50.
	PullMm float64 `json:"pull_mm,omitempty"`
	// PressMm is how much further down than GripAboveBottleMm the gripper
	// pushes when putting a stopper back in. Default 5.
	PressMm float64 `json:"press_mm,omitempty"`
	// HoverMm is how far above a grip point moves to and from it start and
	// end (straight down and up from there). Default 80.
	HoverMm float64 `json:"hover_mm,omitempty"`
	// NoAlign turns off centring the bottle before the stopper comes off
	// or goes back on. Centring grips the neck at 90 degrees to the last
	// grip that set it down (the gripper centres it along its fingers),
	// lifts it AlignLiftMm and sets it back down, so the neck ends up right
	// under the stage position.
	NoAlign bool `json:"no_align,omitempty"`
	// AlignLiftMm is how far a centring grip lifts the bottle. Default 10.
	AlignLiftMm float64 `json:"align_lift_mm,omitempty"`
	// HolderSizeMm is the holder's footprint and height for collision
	// checking by the other arm (box from the stage surface up to just
	// below Holder). Default 70 x 70.
	HolderSizeMm *XY `json:"holder_size_mm,omitempty"`
}

func (s *StopperConfig) gripAbove() float64 { return orDefault(s.GripAboveBottleMm, 12) }

// AlignLift is how far a centring grip lifts the bottle, mm.
func (s *StopperConfig) AlignLift() float64 { return orDefault(s.AlignLiftMm, 10) }

// Pull is the extraction pull, mm.
func (s *StopperConfig) Pull() float64 { return orDefault(s.PullMm, 50) }

// Press is the extra push when re-inserting, mm.
func (s *StopperConfig) Press() float64 { return orDefault(s.PressMm, 5) }

// Hover is the approach distance above stopper grip points, mm.
func (s *StopperConfig) Hover() float64 { return orDefault(s.HoverMm, 80) }

// StopperGrip is where the gripper closes on bev's stopper while it is in
// the bottle at the stage.
func (c *Config) StopperGrip(bev Beverage) Point {
	st := c.StageSpot()
	return Point{st.Base.X, st.Base.Y, st.Base.Z + bev.BottleHeightMm + c.Stopper.gripAbove()}
}

// HasStopper reports whether bev's stopper is handled.
func (c *Config) HasStopper(bev Beverage) bool {
	return c.Stopper != nil && bev.Stopper
}

// TileConfig is one cover tile.
type TileConfig struct {
	TagID int `json:"tag_id"`
	// ObservePose is the fridge gripper's pose (world frame) from which the
	// arm camera sees this tile's tag, ideally from straight above at
	// 300-500 mm. Find it by jogging the arm.
	ObservePose PoseConfig `json:"observe_pose"`
	// DisabledHoles are 1-based hole numbers never used.
	DisabledHoles []int `json:"disabled_holes,omitempty"`
	// CorrectionMm is added to every hole of this tile (world frame, mm),
	// for the camera calibration error measured at the observe pose.
	CorrectionMm Point `json:"correction_mm,omitempty"`
	// GridIndex is where this tile shows on the admin page's 2 x 10 grid,
	// 0 (left) to 4 (right), as seen from the cart. Default: its place in
	// the tiles list.
	GridIndex *int `json:"grid_index,omitempty"`
	// HeadingDeg is which way the tile should face: the world yaw (degrees,
	// 0 = +X, 90 = +Y) of the tag's x axis (rightward as the tag reads).
	// A reading further off than max_heading_error_deg faults instead of
	// picking from the wrong holes (a tile put back turned round). fridge-
	// observe reports heading_deg to copy here. Unset: not checked.
	HeadingDeg *float64 `json:"heading_deg,omitempty"`
}

// PoseConfig is a world-frame pose: position in mm and an orientation
// vector in degrees. With no orientation it points straight down.
type PoseConfig struct {
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Z        float64 `json:"z"`
	OX       float64 `json:"o_x,omitempty"`
	OY       float64 `json:"o_y,omitempty"`
	OZ       float64 `json:"o_z,omitempty"`
	ThetaDeg float64 `json:"theta,omitempty"`
}

// Orientation returns the orientation vector, defaulting to straight down.
func (p PoseConfig) Orientation() (ox, oy, oz, theta float64) {
	if p.OX == 0 && p.OY == 0 && p.OZ == 0 {
		return 0, 0, -1, p.ThetaDeg
	}
	return p.OX, p.OY, p.OZ, p.ThetaDeg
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
	// PlaceOffsetMm is where the gripper lets a bottle go on the stage,
	// relative to X, Y: a bottle set down here shifts as it settles (the
	// table flexes under the arm), so it is released this far the other way
	// and comes to rest on the stage point, where picks and the stopper
	// moves aim. Z is ignored.
	PlaceOffsetMm Point `json:"place_offset_mm,omitempty"`
}

// StagePlaceOffset is the horizontal shift of a release on the stage.
func (c *Config) StagePlaceOffset() Point {
	return Point{X: c.Stage.PlaceOffsetMm.X, Y: c.Stage.PlaceOffsetMm.Y}
}

// XY is a 2D offset in mm.
type XY struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Point is a world-frame position or vector in mm.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

func (p Point) add(q Point) Point     { return Point{p.X + q.X, p.Y + q.Y, p.Z + q.Z} }
func (p Point) scale(k float64) Point { return Point{p.X * k, p.Y * k, p.Z * k} }
func (p Point) dot(q Point) float64   { return p.X*q.X + p.Y*q.Y + p.Z*q.Z }
func (p Point) sub(q Point) Point     { return Point{p.X - q.X, p.Y - q.Y, p.Z - q.Z} }
func (p Point) norm() float64         { return math.Sqrt(p.dot(p)) }
func (p Point) unit() Point           { return p.scale(1 / p.norm()) }
func vec(v [3]float64) Point          { return Point{v[0], v[1], v[2]} }

// Up is straight up.
var Up = Point{0, 0, 1}

// BottleAxis is the up direction of a bottle standing in the fridge: the
// floor's normal, tilted FloorTiltDeg toward FloorTiltAzimuthDeg.
func (c *Config) BottleAxis() Point {
	t := c.FloorTiltDeg * math.Pi / 180
	a := c.FloorTiltAzimuthDeg * math.Pi / 180
	return Point{math.Sin(t) * math.Cos(a), math.Sin(t) * math.Sin(a), math.Cos(t)}
}

// HoleName is the name of hole (1-based) of the tile with tag tagID.
func HoleName(tagID, hole int) string {
	return fmt.Sprintf("T%d-%d", tagID, hole)
}

// ParseHoleName is the inverse of HoleName.
func ParseHoleName(name string) (tagID, hole int, ok bool) {
	var extra string
	n, _ := fmt.Sscanf(name+" .", "T%d-%d %s", &tagID, &hole, &extra)
	if n != 3 || extra != "." || HoleName(tagID, hole) != name {
		return 0, 0, false
	}
	return tagID, hole, true
}

func (c *Config) holeOffsets() []XY {
	if len(c.HoleOffsetsMm) > 0 {
		return c.HoleOffsetsMm
	}
	return DefaultHoleOffsets
}

// Tile returns the tile with the given tag.
func (c *Config) Tile(tagID int) (TileConfig, bool) {
	for _, t := range c.Tiles {
		if t.TagID == tagID {
			return t, true
		}
	}
	return TileConfig{}, false
}

func (t TileConfig) disabled(hole int) bool {
	for _, d := range t.DisabledHoles {
		if d == hole {
			return true
		}
	}
	return false
}

// HoleCount is the number of holes per tile.
func (c *Config) HoleCount() int { return len(c.holeOffsets()) }

// SlotNames lists the usable holes, tile by tile in config order.
func (c *Config) SlotNames() []string {
	out := []string{}
	for _, t := range c.Tiles {
		for h := 1; h <= len(c.holeOffsets()); h++ {
			if !t.disabled(h) {
				out = append(out, HoleName(t.TagID, h))
			}
		}
	}
	return out
}

func (c *Config) isSlot(name string) bool {
	tagID, hole, ok := ParseHoleName(name)
	if !ok || hole < 1 || hole > len(c.holeOffsets()) {
		return false
	}
	t, ok := c.Tile(tagID)
	return ok && !t.disabled(hole)
}

// Validate checks the config. defaultBottleHeight is the cart's
// bottle_height.
func (c *Config) Validate(defaultBottleHeight float64) error {
	c.defaultBottleHeight = defaultBottleHeight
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
	if c.TagTracker == "" {
		return fmt.Errorf("fridge: need a tag_tracker (viam:apriltag:pose_tracker)")
	}
	if c.CoverTopAboveFloorMm <= 0 {
		return fmt.Errorf("fridge: need cover_top_above_floor_mm")
	}
	if len(c.Tiles) == 0 {
		return fmt.Errorf("fridge: need at least one tile")
	}
	tags := map[int]bool{}
	for i, t := range c.Tiles {
		if t.TagID < 0 || t.TagID > MaxTagID {
			return fmt.Errorf("fridge: tiles[%d] tag_id %d is not a tag25h9 id (0-%d)", i, t.TagID, MaxTagID)
		}
		if tags[t.TagID] {
			return fmt.Errorf("fridge: two tiles use tag %d", t.TagID)
		}
		tags[t.TagID] = true
		for _, h := range t.DisabledHoles {
			if h < 1 || h > len(c.holeOffsets()) {
				return fmt.Errorf("fridge: tile %d disables hole %d, which doesn't exist", t.TagID, h)
			}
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
	if c.FloorTiltDeg < 0 || c.FloorTiltDeg > 30 {
		return fmt.Errorf("fridge: floor_tilt_deg must be 0-30")
	}
	if c.Stopper != nil {
		h := c.Stopper.Holder
		if h.X == 0 && h.Y == 0 && h.Z == 0 {
			return fmt.Errorf("fridge: stopper.holder is required")
		}
		for _, v := range []float64{c.Stopper.GripAboveBottleMm, c.Stopper.PullMm, c.Stopper.PressMm, c.Stopper.HoverMm} {
			if v < 0 {
				return fmt.Errorf("fridge: stopper distances must not be negative")
			}
		}
	}
	for _, t := range c.Tiles {
		if t.GridIndex != nil && (*t.GridIndex < 0 || *t.GridIndex > 4) {
			return fmt.Errorf("fridge: tile %d grid_index must be 0-4", t.TagID)
		}
	}
	if c.TravelSpeedSetting > 200 {
		return fmt.Errorf("fridge: travel_speed must be at most 200")
	}
	for _, v := range []float64{c.NeckGripFromTopMm, c.ApproachClearanceMm, c.PlaceDropMm, c.BottleWidthMm, c.TravelSpeedSetting,
		c.CarryClearanceMm, c.WallTopAboveFloorMm, c.MaxTagTiltDeg, c.MaxTagSpreadMm, c.TagCacheSec} {
		if v < 0 {
			return fmt.Errorf("fridge: distances, angles and times must not be negative")
		}
	}
	if c.TagSamples < 0 {
		return fmt.Errorf("fridge: tag_samples must not be negative")
	}
	if c.HolePlaceDropMm != nil && *c.HolePlaceDropMm < -30 {
		return fmt.Errorf("fridge: hole_place_drop_mm must be at least -30")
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

// PlaceDrop is the release height above resting height, in mm.
func (c *Config) PlaceDrop() float64 {
	return orDefault(c.PlaceDropMm, defaultPlaceDropMm)
}

// PlaceDropAt is the release height above resting height at s, in mm:
// HolePlaceDropMm for a fridge hole when set, otherwise PlaceDrop.
func (c *Config) PlaceDropAt(s Spot) float64 {
	if s.HoleZ != 0 && c.HolePlaceDropMm != nil {
		return *c.HolePlaceDropMm
	}
	return c.PlaceDrop()
}

// TravelSpeed is the xArm speed for empty planned moves away from bottles.
func (c *Config) TravelSpeed() float64 {
	return orDefault(c.TravelSpeedSetting, defaultTravelSpeed)
}

// SlowPlace is the length of the slow end of a place descent, in mm; 0 off.
func (c *Config) SlowPlace() float64 {
	if c.SlowPlaceMm < 0 {
		return 0
	}
	return orDefault(c.SlowPlaceMm, defaultSlowPlaceMm)
}

// PickRetryOffsets are the world-X shifts tried, in order, when a pick from
// a fridge hole closes on nothing. Empty when retries are disabled.
func (c *Config) PickRetryOffsets() []Point {
	if c.PickRetryOffsetMm < 0 {
		return nil
	}
	d := orDefault(c.PickRetryOffsetMm, defaultPickRetryMm)
	return []Point{{X: d}, {X: -d}}
}

// BottleWidth is the bottle diameter, in mm.
func (c *Config) BottleWidth() float64 {
	return orDefault(c.BottleWidthMm, defaultBottleWidthMm)
}

// TagSampleCount is how many tag poses to read per look.
func (c *Config) TagSampleCount() int {
	if c.TagSamples > 0 {
		return c.TagSamples
	}
	return defaultTagSamples
}

// Spot is a resolved bottle location.
type Spot struct {
	Name string
	// Base is the center of the bottle's base.
	Base         Point
	GripThetaDeg float64
	// LabelDeg is which way a bottle's label faces at this spot, in the
	// same angle units as GripThetaDeg: 0 in the fridge (the front), the
	// stage label turn at the stage.
	LabelDeg float64
	// ClearZ is the world Z a bottle's base must rise above to leave this
	// spot: the cover or fridge walls for a hole, the surface for the stage.
	ClearZ float64
	// HoleZ, for a fridge hole, is the world Z of the cover top: a bottle
	// whose base is above it is out of its hole. Picks and places then rise
	// only that far along the bottle axis, and reach the full carry height
	// (ClearZ) with a planned move that can also pull in toward the arm, so
	// far holes stay in reach. 0 means one straight move all the way up.
	HoleZ float64
	// Axis is the up direction of a bottle standing here (unit vector):
	// straight up at the stage, tilted with the floor in the fridge. The
	// gripper points down it and moves along it to pick and place.
	Axis Point
}

// UpAxis is s.Axis as a unit vector, defaulting to straight up.
func (s Spot) UpAxis() Point {
	if s.Axis.norm() == 0 {
		return Up
	}
	return s.Axis.unit()
}

func (s Spot) axis() Point { return s.UpAxis() }

// Add returns p + q.
func (p Point) Add(q Point) Point { return p.add(q) }

// Scale returns p * k.
func (p Point) Scale(k float64) Point { return p.scale(k) }

// StageSpot is the stage location.
func (c *Config) StageSpot() Spot {
	s := Spot{Name: Stage, Base: Point{c.Stage.X, c.Stage.Y, c.Stage.Z}, GripThetaDeg: c.GripThetaDeg, LabelDeg: c.StageLabelTurnDeg, ClearZ: c.Stage.Z, Axis: Up}
	if c.Stage.GripThetaDeg != nil {
		s.GripThetaDeg = *c.Stage.GripThetaDeg
	}
	return s
}

// PlaceTheta is the gripper angle that puts a bottle picked at from (with
// from's angle) down at to with its label facing to's way. The label keeps
// its angle relative to the gripper while held, so the gripper turns by
// the difference in label directions. Result in (-180, 180].
func PlaceTheta(from, to Spot) float64 {
	return wrapDeg(from.GripThetaDeg + to.LabelDeg - from.LabelDeg)
}

func wrapDeg(d float64) float64 {
	d = math.Mod(d, 360)
	if d <= -180 {
		d += 360
	} else if d > 180 {
		d -= 360
	}
	return d
}

// GripPoint is where the fingers close on bev standing at s: up the
// bottle's axis from its base, NeckGripFromTop below the top.
func (c *Config) GripPoint(s Spot, bev Beverage) Point {
	return s.Base.add(s.axis().scale(bev.BottleHeightMm - c.NeckGripFromTop()))
}

// HoverPoint is further up the bottle's axis from the grip point: the
// approach distance, or more if needed so a gripped bottle's base clears
// the spot (cover, walls) by CarryClearanceMm. Picks and places move
// straight between the two along the axis.
func (c *Config) HoverPoint(s Spot, bev Beverage) Point {
	g := c.GripPoint(s, bev)
	ax := s.axis()
	d := c.ApproachClearance()
	minBase := s.ClearZ + orDefault(c.CarryClearanceMm, defaultCarryClearanceMm)
	if c.MinCarryBaseZ != 0 {
		minBase = c.MinCarryBaseZ
	}
	// lifting by d along the axis raises the base by d*ax.Z
	if need := (minBase - s.Base.Z) / ax.Z; d < need {
		d = need
	}
	return g.add(ax.scale(d))
}

// LiftPoint is the gripper position, along the bottle axis above s, at which
// a gripped bottle's base clears the hole (the cover top plus the carry
// clearance), and at least the approach clearance above the grip. Without
// a HoleZ (the stage) it is the HoverPoint.
func (c *Config) LiftPoint(s Spot, bev Beverage) Point {
	hover := c.HoverPoint(s, bev)
	if s.HoleZ == 0 {
		return hover
	}
	g := c.GripPoint(s, bev)
	ax := s.axis()
	d := c.ApproachClearance()
	minBase := s.HoleZ + orDefault(c.CarryClearanceMm, defaultCarryClearanceMm)
	if need := (minBase - s.Base.Z) / ax.Z; d < need {
		d = need
	}
	if full := hover.sub(g).norm(); d >= full {
		return hover
	}
	return g.add(ax.scale(d))
}

// CarryPoint is where a bottle leaving or arriving at s is held at full
// carry height: the HoverPoint, shifted by CarryPullInMm for fridge holes.
func (c *Config) CarryPoint(s Spot, bev Beverage) Point {
	h := c.HoverPoint(s, bev)
	if s.HoleZ == 0 {
		return h
	}
	return h.add(Point{X: c.CarryPullInMm.X, Y: c.CarryPullInMm.Y})
}

// TwoStage reports whether s is left and reached through a LiftPoint
// distinct from its CarryPoint.
func (c *Config) TwoStage(s Spot, bev Beverage) bool {
	return c.LiftPoint(s, bev).sub(c.CarryPoint(s, bev)).norm() > 0.5
}

// Beverage is a resolved drink option.
type Beverage struct {
	ID             string
	Name           string
	Kind           string
	BottleHeightMm float64
	// Stopper: the bottle wears a stopper (see Config.Stopper).
	Stopper bool
}

func resolveBeverage(b BeverageConfig, defaultHeight float64) Beverage {
	return Beverage{ID: b.ID, Name: b.Name, Kind: b.Kind, BottleHeightMm: orDefault(b.BottleHeightMm, defaultHeight), Stopper: !b.NoStopper}
}

func (c *Config) beverage(id string, defaultHeight float64) (Beverage, bool) {
	for _, b := range c.Beverages {
		if b.ID == id {
			return Beverage{ID: b.ID, Name: b.Name, Kind: b.Kind, BottleHeightMm: orDefault(b.BottleHeightMm, defaultHeight), Stopper: !b.NoStopper}, true
		}
	}
	return Beverage{}, false
}

// Beverage resolves a beverage id, using defaultHeight when it has no
// bottle height of its own.
func (c *Config) Beverage(id string, defaultHeight float64) (Beverage, bool) {
	return c.beverage(id, defaultHeight)
}

// TagSample is one reading of a tag's pose in the world frame: the tag
// center, and R whose columns are the tag's x, y, z axes in world
// coordinates. The tag frame is the AprilTag library's: x right and y down
// as the tag reads, z into the tag.
type TagSample struct {
	Pos Point
	R   [3][3]float64
}

// TileObservation is a tile's tag pose from one look, averaged over its
// samples.
type TileObservation struct {
	TagID    int           `json:"tag_id"`
	Pos      Point         `json:"pos"`
	R        [3][3]float64 `json:"r"`
	Time     time.Time     `json:"time"`
	Samples  int           `json:"samples"`
	SpreadMm float64       `json:"spread_mm"`
	TiltDeg  float64       `json:"tilt_deg"`
}

func col(r [3][3]float64, j int) [3]float64 { return [3]float64{r[0][j], r[1][j], r[2][j]} }

func norm(v [3]float64) float64 { return math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2]) }

// tiltDeg is the angle between the tag's z axis (into the tag) and world
// straight down.
func tiltDeg(r [3][3]float64) float64 {
	z := col(r, 2)
	n := norm(z)
	if n == 0 {
		return 180
	}
	return math.Acos(math.Max(-1, math.Min(1, -z[2]/n))) * 180 / math.Pi
}

// CombineSamples validates one look at a tag and averages it. It needs at
// least half the requested samples, every sample's tag lying flat (normal
// within MaxTagTiltDeg of down, so the camera frame and tag face are the
// right way round), and samples agreeing within MaxTagSpreadMm.
func (c *Config) CombineSamples(tagID int, samples []TagSample, now time.Time) (TileObservation, error) {
	want := c.TagSampleCount()
	if len(samples) == 0 || 2*len(samples) < want {
		return TileObservation{}, fmt.Errorf("tag %d seen in %d of %d samples", tagID, len(samples), want)
	}
	maxTilt := orDefault(c.MaxTagTiltDeg, defaultMaxTagTiltDeg)
	var sumP Point
	var sumR [3][3]float64
	worst := 0.0
	for _, s := range samples {
		t := tiltDeg(s.R)
		if t > maxTilt {
			return TileObservation{}, fmt.Errorf("tag %d is tilted %.1f deg from flat (max %.1f); check the camera frame or the tag", tagID, t, maxTilt)
		}
		worst = math.Max(worst, t)
		sumP.X += s.Pos.X
		sumP.Y += s.Pos.Y
		sumP.Z += s.Pos.Z
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				sumR[i][j] += s.R[i][j]
			}
		}
	}
	n := float64(len(samples))
	mean := Point{sumP.X / n, sumP.Y / n, sumP.Z / n}
	spread := 0.0
	for _, s := range samples {
		spread = math.Max(spread, math.Sqrt(sq(s.Pos.X-mean.X)+sq(s.Pos.Y-mean.Y)+sq(s.Pos.Z-mean.Z)))
	}
	if maxSpread := orDefault(c.MaxTagSpreadMm, defaultMaxTagSpreadMm); spread > maxSpread {
		return TileObservation{}, fmt.Errorf("tag %d readings disagree by %.1f mm (max %.1f)", tagID, spread, maxSpread)
	}
	r, err := orthonormalize(sumR)
	if err != nil {
		return TileObservation{}, fmt.Errorf("tag %d: %w", tagID, err)
	}
	return TileObservation{TagID: tagID, Pos: mean, R: r, Time: now, Samples: len(samples), SpreadMm: spread, TiltDeg: worst}, nil
}

func sq(v float64) float64 { return v * v }

// flatAxes returns the tag's x and y axes projected onto the world XY plane:
// heading only. y is rebuilt perpendicular to x, keeping the tag's
// handedness, so a tilt can't skew or shrink the hole pattern.
// HeadingDeg is the world yaw of the tag's x axis (rightward as the tag
// reads), in (-180, 180].
func (o TileObservation) HeadingDeg() float64 {
	x, _ := flatAxes(o.R)
	return math.Atan2(x[1], x[0]) * 180 / math.Pi
}

// CheckHeading reports an error if obs faces too far from tile's
// heading_deg (unset: no check).
func (c *Config) CheckHeading(tile TileConfig, obs TileObservation) error {
	if tile.HeadingDeg == nil {
		return nil
	}
	max := orDefault(c.MaxHeadingErrorDeg, 30)
	got := obs.HeadingDeg()
	if d := math.Abs(wrapDeg(got - *tile.HeadingDeg)); d > max {
		return fmt.Errorf("tile %d faces %.0f deg instead of %.0f deg (%.0f deg off, more than %.0f): it may have been put back turned round; turn it to face the cart, then fridge-clear-fault",
			tile.TagID, got, *tile.HeadingDeg, d, max)
	}
	return nil
}

func flatAxes(r [3][3]float64) (x, y [3]float64) {
	x = [3]float64{r[0][0], r[1][0], 0}
	n := math.Hypot(x[0], x[1])
	if n == 0 {
		return col(r, 0), col(r, 1)
	}
	x[0], x[1] = x[0]/n, x[1]/n
	// y is x turned 90 degrees in the plane, on the side the tag's y points.
	y = [3]float64{-x[1], x[0], 0}
	if y[0]*r[0][1]+y[1]*r[1][1] < 0 {
		y[0], y[1] = -y[0], -y[1]
	}
	return x, y
}

// orthonormalize turns a summed rotation matrix back into a rotation
// (Gram-Schmidt on the x and y columns, z = x cross y).
func orthonormalize(m [3][3]float64) ([3][3]float64, error) {
	x, y := col(m, 0), col(m, 1)
	nx := norm(x)
	if nx == 0 {
		return m, fmt.Errorf("degenerate rotation")
	}
	for i := range x {
		x[i] /= nx
	}
	d := x[0]*y[0] + x[1]*y[1] + x[2]*y[2]
	for i := range y {
		y[i] -= d * x[i]
	}
	ny := norm(y)
	if ny == 0 {
		return m, fmt.Errorf("degenerate rotation")
	}
	for i := range y {
		y[i] /= ny
	}
	z := [3]float64{x[1]*y[2] - x[2]*y[1], x[2]*y[0] - x[0]*y[2], x[0]*y[1] - x[1]*y[0]}
	var r [3][3]float64
	for i := 0; i < 3; i++ {
		r[i][0], r[i][1], r[i][2] = x[i], y[i], z[i]
	}
	return r, nil
}

// HoleSpot is the one place hole positions come from: the hole's offset
// from the tag, carried into the world by the tag's observed position and
// heading. The cover is level, so only the tag's yaw is used: its x and y
// axes are flattened onto the horizontal plane, which keeps tilt noise out of
// the hole positions. The bottle's base is the cover height below the tag.
func (c *Config) HoleSpot(obs TileObservation, hole int) (Spot, error) {
	offs := c.holeOffsets()
	if hole < 1 || hole > len(offs) {
		return Spot{}, fmt.Errorf("tile %d has no hole %d", obs.TagID, hole)
	}
	fx, fy := flatAxes(obs.R)
	ax := c.BottleAxis()
	// The tile's axes: the tag's heading, tilted into the floor's plane.
	inPlane := func(v Point) Point { return v.sub(ax.scale(v.dot(ax))).unit() }
	x, y := inPlane(vec(fx)), inPlane(vec(fy))
	correction := Point{}
	if t, ok := c.Tile(obs.TagID); ok {
		correction = t.CorrectionMm
	}
	// A hole's center on the cover, then down the axis to the floor.
	baseOf := func(o XY) Point {
		return obs.Pos.add(x.scale(o.X)).add(y.scale(o.Y)).sub(ax.scale(c.CoverTopAboveFloorMm)).add(correction)
	}
	base := baseOf(offs[hole-1])

	// Before it is carried, a bottle is lifted until its base clears the
	// cover, the walls, and the top of the tallest bottle that could stand
	// in this tile's highest hole (on a sloped floor, the uphill side).
	clear := obs.Pos.Z
	if c.WallTopAboveFloorMm > 0 {
		clear = math.Max(clear, obs.Pos.Z-c.CoverTopAboveFloorMm+c.WallTopAboveFloorMm)
	}
	if tall := c.tallestBottle(); tall > 0 {
		for _, o := range offs {
			clear = math.Max(clear, baseOf(o).add(ax.scale(tall)).Z)
		}
	}
	return Spot{
		Name:         HoleName(obs.TagID, hole),
		Base:         base,
		GripThetaDeg: c.GripThetaDeg,
		ClearZ:       clear,
		HoleZ:        obs.Pos.Z,
		Axis:         ax,
	}, nil
}
