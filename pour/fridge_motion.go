package pour

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/motionplan"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/services/motion"
	"go.viam.com/rdk/spatialmath"

	"github.com/viam-modules/viam-pouring-demo/pour/fridge"
)

const carriedBottleName = "fridge-carried-bottle"

// fridgeRobot moves bottles between the fridge and the stage with one arm
// (the left arm by default), always gripping the neck from directly above.
type fridgeRobot struct {
	vc  *VinoCart
	cfg *fridge.Config
}

var _ fridge.Robot = (*fridgeRobot)(nil)

func (fr *fridgeRobot) gripperName() string {
	return fr.vc.c.FridgeGripper.Name().ShortName()
}

// topDown is the gripper pointing straight down at p.
func topDown(p fridge.Point, thetaDeg float64) *referenceframe.PoseInFrame {
	return referenceframe.NewPoseInFrame("world", spatialmath.NewPose(
		r3.Vector{X: p.X, Y: p.Y, Z: p.Z},
		&spatialmath.OrientationVectorDegrees{OZ: -1, Theta: thetaDeg},
	))
}

// HoleGripPose is the top-down gripper pose that grips the neck of a bottle
// of the given beverage standing in fridge hole (row, col), 1-based. Hole
// positions only come from the grid (fridge.GridConfig.HoleCenter).
func HoleGripPose(cfg *fridge.Config, row, col int, bev fridge.Beverage) (grip, hover *referenceframe.PoseInFrame, err error) {
	g, h, err := cfg.HoleGripPoint(row, col, bev)
	if err != nil {
		return nil, nil, err
	}
	return topDown(g, cfg.GripThetaDeg), topDown(h, cfg.GripThetaDeg), nil
}

// bottleObstacles are boxes for the bottles standing at the given locations.
func (fr *fridgeRobot) bottleObstacles(others []fridge.Occupied) ([]*referenceframe.GeometriesInFrame, error) {
	w := fr.cfg.BottleWidth()
	geoms := []spatialmath.Geometry{}
	for _, o := range others {
		h := o.Beverage.BottleHeightMm
		g, err := spatialmath.NewBox(
			spatialmath.NewPoseFromPoint(r3.Vector{X: o.Spot.Base.X, Y: o.Spot.Base.Y, Z: o.Spot.Base.Z + h/2}),
			r3.Vector{X: w, Y: w, Z: h},
			"fridge-bottle-"+o.Spot.Name,
		)
		if err != nil {
			return nil, err
		}
		geoms = append(geoms, g)
	}
	if len(geoms) == 0 {
		return nil, nil
	}
	return []*referenceframe.GeometriesInFrame{referenceframe.NewGeometriesInFrame("world", geoms)}, nil
}

// carriedBottle is the gripped bottle hanging below the fingers, attached to
// the gripper frame (whose +Z points down while gripping top-down). It
// starts just below the grip point so it doesn't overlap the fingers.
func (fr *fridgeRobot) carriedBottle(bev fridge.Beverage) (*referenceframe.LinkInFrame, error) {
	w := fr.cfg.BottleWidth()
	below := bev.BottleHeightMm - fr.cfg.NeckGripFromTop()
	const gap = 10.0
	length := below - gap
	if length <= 0 {
		return nil, nil
	}
	g, err := spatialmath.NewBox(
		spatialmath.NewPoseFromPoint(r3.Vector{Z: gap + length/2}),
		r3.Vector{X: w, Y: w, Z: length},
		carriedBottleName,
	)
	if err != nil {
		return nil, err
	}
	return referenceframe.NewLinkInFrame(fr.gripperName(), spatialmath.NewZeroPose(), carriedBottleName, g), nil
}

// allows lets the gripper touch the obstacles that stand in for the staged
// bottle while it grips at the stage.
func (fr *fridgeRobot) allows(spot fridge.Spot) []motionplan.CollisionSpecification {
	if spot.Name != fridge.Stage || len(fr.cfg.StageObstacleFrames) == 0 {
		return nil
	}
	a := []motionplan.CollisionSpecificationAllowedFrameCollisions{}
	for _, f := range fr.cfg.StageObstacleFrames {
		a = append(a, motionplan.CollisionSpecificationAllowedFrameCollisions{Frame1: fr.gripperName(), Frame2: f})
	}
	return []motionplan.CollisionSpecification{{Allows: a}}
}

func (fr *fridgeRobot) free(ctx context.Context, dst *referenceframe.PoseInFrame, ws *referenceframe.WorldState, tag string) error {
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, 50, 50, fr.vc.logger)
	_, err := fr.vc.c.Motion.Move(ctx, motion.MoveReq{
		ComponentName: fr.gripperName(),
		Destination:   dst,
		WorldState:    ws,
		Extra:         planTagExtra(tag),
	})
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	return nil
}

// straight moves the gripper along a line (vertical, for every caller).
func (fr *fridgeRobot) straight(ctx context.Context, spot fridge.Spot, dst *referenceframe.PoseInFrame, tag string) error {
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, 25, 25, fr.vc.logger)
	_, err := fr.vc.c.Motion.Move(ctx, motion.MoveReq{
		ComponentName: fr.gripperName(),
		Destination:   dst,
		Constraints: &motionplan.Constraints{
			LinearConstraint:       LinearConstraint.LinearConstraint,
			CollisionSpecification: fr.allows(spot),
		},
		Extra: planTagExtra(tag),
	})
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	return nil
}

func (fr *fridgeRobot) Pick(ctx context.Context, from fridge.Spot, bev fridge.Beverage, others []fridge.Occupied) error {
	hover := topDown(fr.cfg.HoverPoint(from, bev), from.GripThetaDeg)
	grip := topDown(fr.cfg.GripPoint(from, bev), from.GripThetaDeg)

	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	obstacles, err := fr.bottleObstacles(others)
	if err != nil {
		return err
	}
	ws, err := referenceframe.NewWorldState(obstacles, nil)
	if err != nil {
		return err
	}
	if err := fr.free(ctx, hover, ws, "fridge-pick-approach-"+from.Name); err != nil {
		return err
	}
	if err := fr.straight(ctx, from, grip, "fridge-pick-descend-"+from.Name); err != nil {
		return err
	}
	got, err := fr.vc.c.FridgeGripper.Grab(ctx, nil)
	if err != nil {
		return err
	}
	if !got {
		openErr := fr.vc.c.FridgeGripper.Open(ctx, nil)
		upErr := fr.straight(ctx, from, hover, "fridge-pick-empty-retreat-"+from.Name)
		return errors.Join(fmt.Errorf("at %s: %w", from.Name, fridge.ErrNothingGrabbed), openErr, upErr)
	}
	return fr.straight(ctx, from, hover, "fridge-pick-lift-"+from.Name)
}

func (fr *fridgeRobot) Carry(ctx context.Context, to fridge.Spot, bev fridge.Beverage, others []fridge.Occupied) error {
	obstacles, err := fr.bottleObstacles(others)
	if err != nil {
		return err
	}
	transforms := []*referenceframe.LinkInFrame{}
	carried, err := fr.carriedBottle(bev)
	if err != nil {
		return err
	}
	if carried != nil {
		transforms = append(transforms, carried)
	}
	ws, err := referenceframe.NewWorldState(obstacles, transforms)
	if err != nil {
		return err
	}
	return fr.free(ctx, topDown(fr.cfg.HoverPoint(to, bev), to.GripThetaDeg), ws, "fridge-carry-"+to.Name)
}

func (fr *fridgeRobot) Release(ctx context.Context, to fridge.Spot, bev fridge.Beverage) error {
	g := fr.cfg.GripPoint(to, bev)
	g.Z += fr.cfg.PlaceDrop()
	if err := fr.straight(ctx, to, topDown(g, to.GripThetaDeg), "fridge-place-descend-"+to.Name); err != nil {
		return err
	}
	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	if !sleepCtx(ctx, 300*time.Millisecond) {
		return ctx.Err()
	}
	return fr.straight(ctx, to, topDown(fr.cfg.HoverPoint(to, bev), to.GripThetaDeg), "fridge-place-retreat-"+to.Name)
}

func (fr *fridgeRobot) IsHolding(ctx context.Context) (bool, error) {
	s, err := fr.vc.c.FridgeGripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return false, err
	}
	return s.IsHoldingSomething, nil
}

// Finish parks the arm with the configured post_positions so the demo's
// saved joint moves start from a known pose.
func (fr *fridgeRobot) Finish(ctx context.Context) error {
	for _, step := range fr.vc.c.FridgePostPositions {
		if err := fr.vc.goTo(ctx, step...); err != nil {
			return err
		}
	}
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, 50, 50, fr.vc.logger)
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
