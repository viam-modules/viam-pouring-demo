package pour

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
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

// alongAxis is the gripper at p pointing down a bottle whose up direction
// is axis (straight down for an upright bottle, tilted with the fridge
// floor in a hole).
func alongAxis(p, axis fridge.Point, thetaDeg float64) *referenceframe.PoseInFrame {
	return referenceframe.NewPoseInFrame("world", spatialmath.NewPose(
		r3.Vector{X: p.X, Y: p.Y, Z: p.Z},
		&spatialmath.OrientationVectorDegrees{OX: -axis.X, OY: -axis.Y, OZ: -axis.Z, Theta: thetaDeg},
	))
}

// bottleObstacles are boxes for the bottles standing at the given locations.
func (fr *fridgeRobot) bottleObstacles(others []fridge.Occupied) ([]*referenceframe.GeometriesInFrame, error) {
	w := fr.cfg.BottleWidth()
	geoms := []spatialmath.Geometry{}
	for _, o := range others {
		h := o.Beverage.BottleHeightMm
		ax := o.Spot.UpAxis()
		c := o.Spot.Base.Add(ax.Scale(h / 2))
		g, err := spatialmath.NewBox(
			spatialmath.NewPose(r3.Vector{X: c.X, Y: c.Y, Z: c.Z},
				&spatialmath.OrientationVectorDegrees{OX: ax.X, OY: ax.Y, OZ: ax.Z}),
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
//
// With withFrames, those frames (e.g. the carried bottle) may touch them
// too: a bottle carried to the stage ends inside the box that stands for it.
func (fr *fridgeRobot) allows(spot fridge.Spot, withFrames ...string) []motionplan.CollisionSpecification {
	if spot.Name != fridge.Stage || len(fr.cfg.StageObstacleFrames) == 0 {
		return nil
	}
	a := []motionplan.CollisionSpecificationAllowedFrameCollisions{}
	for _, mover := range append([]string{fr.gripperName()}, withFrames...) {
		for _, f := range fr.cfg.StageObstacleFrames {
			a = append(a, motionplan.CollisionSpecificationAllowedFrameCollisions{Frame1: mover, Frame2: f})
		}
	}
	return []motionplan.CollisionSpecification{{Allows: a}}
}

// free is a planned move at the speed for moves with a bottle in the
// gripper (50).
func (fr *fridgeRobot) free(ctx context.Context, dst *referenceframe.PoseInFrame, ws *referenceframe.WorldState, tag string,
	allow ...motionplan.CollisionSpecification,
) error {
	return fr.freeAt(ctx, 50, dst, ws, tag, allow...)
}

// travel is a planned move with an empty gripper that doesn't go near a
// bottle (to look at a tag, to just above a bottle, to park), at
// travel_speed.
func (fr *fridgeRobot) travel(ctx context.Context, dst *referenceframe.PoseInFrame, ws *referenceframe.WorldState, tag string) error {
	return fr.freeAt(ctx, fr.cfg.TravelSpeed(), dst, ws, tag)
}

func (fr *fridgeRobot) freeAt(ctx context.Context, speed float64, dst *referenceframe.PoseInFrame, ws *referenceframe.WorldState, tag string,
	allow ...motionplan.CollisionSpecification,
) error {
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, speed, speed, fr.vc.logger)
	req := motion.MoveReq{
		ComponentName: fr.gripperName(),
		Destination:   dst,
		WorldState:    ws,
		Extra:         planTagExtra(tag),
	}
	if len(allow) > 0 {
		req.Constraints = &motionplan.Constraints{CollisionSpecification: allow}
	}
	_, err := fr.vc.c.Motion.Move(ctx, req)
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	return nil
}

// straight moves the gripper along a line (vertical, for every caller).
func (fr *fridgeRobot) straight(ctx context.Context, spot fridge.Spot, dst *referenceframe.PoseInFrame, tag string) error {
	return fr.straightSpeed(ctx, spot, dst, tag, 25)
}

// straightSpeed is straight at the given xArm speed and acceleration.
func (fr *fridgeRobot) straightSpeed(ctx context.Context, spot fridge.Spot, dst *referenceframe.PoseInFrame, tag string, speed float64) error {
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, speed, speed, fr.vc.logger)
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
	// Approach to just above the cap; for a far fridge hole the full carry
	// height straight above it can be out of reach.
	approach := alongAxis(fr.cfg.LiftPoint(from, bev), from.UpAxis(), from.GripThetaDeg)
	if err := fr.travel(ctx, approach, ws, "fridge-pick-approach-"+from.Name); err != nil {
		return err
	}

	// A bottle can sit off center (in its hole, or where it was set down at
	// the stage), so a miss is retried a little to either side, sliding
	// sideways at grip height with the gripper open.
	tries := append([]fridge.Point{{}}, fr.cfg.PickRetryOffsets()...)
	atGrip := false
	var spot fridge.Spot
	for i, off := range tries {
		spot = from
		spot.Base = spot.Base.Add(off)
		suffix := from.Name
		if i > 0 {
			suffix = fmt.Sprintf("%s-retry%d", from.Name, i)
			fr.vc.logger.Infof("fridge: missed %q at %s; retrying %+.0f mm in x", bev.ID, from.Name, off.X)
		}
		grip := alongAxis(fr.cfg.GripPoint(spot, bev), spot.UpAxis(), spot.GripThetaDeg)
		name := "fridge-pick-descend-" + suffix
		if atGrip {
			name = "fridge-pick-shift-" + suffix
		}
		if err := fr.straight(ctx, spot, grip, name); err != nil {
			if atGrip {
				return err
			}
			// As in Release: no straight path from this arm configuration;
			// plan to the grip pose upright instead. The gripper is empty.
			fr.vc.logger.Warnf("fridge: straight descent to %s failed (%v); planning an upright move instead", spot.Name, err)
			if err2 := fr.freeUpright(ctx, grip, ws, spot, name+"-planned"); err2 != nil {
				return errors.Join(err, err2)
			}
		}
		atGrip = true
		got, err := fr.grabbed(ctx)
		if err != nil {
			return err
		}
		if got {
			lift := alongAxis(fr.cfg.LiftPoint(spot, bev), spot.UpAxis(), spot.GripThetaDeg)
			if err := fr.straight(ctx, spot, lift, "fridge-pick-lift-"+suffix); err != nil {
				return err
			}
			// A grip on the edge of the cap can hold on closing and slip on
			// the way up; check again before carrying.
			holding, err := fr.IsHolding(ctx)
			if err != nil {
				return err
			}
			if holding {
				if !fr.cfg.TwoStage(spot, bev) {
					return nil
				}
				// Out of the hole: up to full carry height with a planned
				// move, pulling in toward the arm, over the other bottles.
				carry := alongAxis(fr.cfg.CarryPoint(spot, bev), spot.UpAxis(), spot.GripThetaDeg)
				return fr.freeHolding(ctx, carry, spot, bev, others, "fridge-pick-rise-"+suffix)
			}
			fr.vc.logger.Warnf("fridge: %q slipped out of the gripper lifting from %s", bev.ID, from.Name)
			atGrip = false // up at hover; the next try descends again
		}
		if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
			return err
		}
	}
	if atGrip {
		lift := alongAxis(fr.cfg.LiftPoint(spot, bev), spot.UpAxis(), spot.GripThetaDeg)
		if err := fr.straight(ctx, spot, lift, "fridge-pick-empty-retreat-"+from.Name); err != nil {
			return err
		}
	}
	return fmt.Errorf("at %s after %d tries: %w", from.Name, len(tries), fridge.ErrNothingGrabbed)
}

// freeUpright is a planned move keeping the gripper's orientation within
// 10 degrees, with the spot's allowed overlaps.
func (fr *fridgeRobot) freeUpright(ctx context.Context, dst *referenceframe.PoseInFrame, ws *referenceframe.WorldState, spot fridge.Spot, tag string) error {
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, 25, 25, fr.vc.logger)
	_, err := fr.vc.c.Motion.Move(ctx, motion.MoveReq{
		ComponentName: fr.gripperName(),
		Destination:   dst,
		WorldState:    ws,
		Constraints: &motionplan.Constraints{
			OrientationConstraint:  []motionplan.OrientationConstraint{{OrientationToleranceDegs: 10}},
			CollisionSpecification: fr.allows(spot),
		},
		Extra: planTagExtra(tag),
	})
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	return nil
}

// grabbed closes the gripper and confirms with IsHoldingSomething.
func (fr *fridgeRobot) grabbed(ctx context.Context) (bool, error) {
	got, err := fr.vc.c.FridgeGripper.Grab(ctx, nil)
	if err != nil {
		return false, err
	}
	holding, err := fr.IsHolding(ctx)
	if err != nil {
		fr.vc.logger.Warnf("fridge: IsHoldingSomething failed (%v); using Grab's answer %v", err, got)
		return got, nil
	}
	if got != holding {
		fr.vc.logger.Warnf("fridge: Grab said %v but IsHoldingSomething says %v; using IsHoldingSomething", got, holding)
	}
	return holding, nil
}

func (fr *fridgeRobot) Carry(ctx context.Context, to fridge.Spot, bev fridge.Beverage, others []fridge.Occupied) error {
	dst := alongAxis(fr.cfg.CarryPoint(to, bev), to.UpAxis(), to.GripThetaDeg)
	return fr.freeHolding(ctx, dst, to, bev, others, "fridge-carry-"+to.Name)
}

// freeHolding is a planned move with a bottle in the gripper: the other
// bottles are obstacles and the carried bottle is attached to the gripper.
// near is the spot being left or reached, for the stage's allowed overlaps.
func (fr *fridgeRobot) freeHolding(ctx context.Context, dst *referenceframe.PoseInFrame, near fridge.Spot, bev fridge.Beverage, others []fridge.Occupied, tag string) error {
	return fr.freeHoldingOriented(ctx, dst, near, bev, others, tag, 0)
}

// freeHoldingOriented is freeHolding; with orientTolDeg > 0 the gripper
// keeps its orientation within that many degrees the whole way.
func (fr *fridgeRobot) freeHoldingOriented(ctx context.Context, dst *referenceframe.PoseInFrame, near fridge.Spot, bev fridge.Beverage, others []fridge.Occupied, tag string, orientTolDeg float64) error {
	obstacles, err := fr.bottleObstacles(others)
	if err != nil {
		return err
	}
	transforms := []*referenceframe.LinkInFrame{}
	carried, err := fr.carriedBottle(bev)
	if err != nil {
		return err
	}
	allow := []motionplan.CollisionSpecification{}
	if carried != nil {
		transforms = append(transforms, carried)
		allow = fr.allows(near, carriedBottleName)
	}
	ws, err := referenceframe.NewWorldState(obstacles, transforms)
	if err != nil {
		return err
	}
	if orientTolDeg <= 0 {
		return fr.free(ctx, dst, ws, tag, allow...)
	}
	SetXarmSpeedLog(ctx, fr.vc.c.FridgeArm, 25, 25, fr.vc.logger)
	_, err = fr.vc.c.Motion.Move(ctx, motion.MoveReq{
		ComponentName: fr.gripperName(),
		Destination:   dst,
		WorldState:    ws,
		Constraints: &motionplan.Constraints{
			OrientationConstraint:  []motionplan.OrientationConstraint{{OrientationToleranceDegs: orientTolDeg}},
			CollisionSpecification: allow,
		},
		Extra: planTagExtra(tag),
	})
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	return nil
}

func (fr *fridgeRobot) Release(ctx context.Context, to fridge.Spot, bev fridge.Beverage, others []fridge.Occupied) error {
	lift := alongAxis(fr.cfg.LiftPoint(to, bev), to.UpAxis(), to.GripThetaDeg)
	if fr.cfg.TwoStage(to, bev) {
		// From the carry point down to just above the hole, around the
		// other bottles; then straight down into it.
		if err := fr.freeHolding(ctx, lift, to, bev, others, "fridge-place-lower-"+to.Name); err != nil {
			return err
		}
	}
	// Down the bottle's axis to just above resting height, the last part
	// slowly so the bottle is set down rather than dropped. On the stage the
	// release point is shifted so the bottle settles on the stage point.
	g := fr.cfg.GripPoint(to, bev).Add(to.UpAxis().Scale(fr.cfg.PlaceDropAt(to)))
	if to.Name == fridge.Stage {
		g = g.Add(fr.cfg.StagePlaceOffset())
	}
	place := alongAxis(g, to.UpAxis(), to.GripThetaDeg)
	if slow := fr.cfg.SlowPlace(); slow > 0 {
		above := alongAxis(g.Add(to.UpAxis().Scale(slow)), to.UpAxis(), to.GripThetaDeg)
		if err := fr.straight(ctx, to, above, "fridge-place-descend-"+to.Name); err != nil {
			fr.vc.logger.Warnf("fridge: straight descent to %s failed (%v); planning an upright move instead", to.Name, err)
			if err2 := fr.freeHoldingOriented(ctx, above, to, bev, others, "fridge-place-descend-planned-"+to.Name, 10); err2 != nil {
				return errors.Join(err, err2)
			}
		}
		if err := fr.straightSpeed(ctx, to, place, "fridge-place-settle-"+to.Name, 8); err != nil {
			return err
		}
	} else if err := fr.straight(ctx, to, place, "fridge-place-descend-"+to.Name); err != nil {
		// The carry can end in an arm configuration (elbow near its limit)
		// from which no straight descent exists. Plan to the same pose
		// instead, keeping the bottle upright, which lets the arm re-fold.
		fr.vc.logger.Warnf("fridge: straight descent to %s failed (%v); planning an upright move instead", to.Name, err)
		if err2 := fr.freeHoldingOriented(ctx, place, to, bev, others, "fridge-place-descend-planned-"+to.Name, 10); err2 != nil {
			return errors.Join(err, err2)
		}
	}
	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	if !sleepCtx(ctx, 300*time.Millisecond) {
		return ctx.Err()
	}
	return fr.straight(ctx, to, lift, "fridge-place-retreat-"+to.Name)
}

func (fr *fridgeRobot) Raise(ctx context.Context, s fridge.Spot, bev fridge.Beverage) error {
	cur, err := fr.vc.c.Motion.GetPose(ctx, fr.gripperName(), "world", nil, nil)
	if err != nil {
		return err
	}
	p := cur.Pose().Point()
	target := fr.cfg.LiftPoint(s, bev)
	if p.Z >= target.Z-2 {
		return nil
	}
	ax := s.UpAxis()
	dst := fridge.Point{X: p.X, Y: p.Y, Z: p.Z}.Add(ax.Scale((target.Z - p.Z) / ax.Z))
	fr.vc.logger.Infof("fridge: lifting %q straight up out of %s from z %.0f to %.0f", bev.ID, s.Name, p.Z, dst.Z)
	// Straight up from where the gripper is, keeping its orientation.
	pose := referenceframe.NewPoseInFrame("world", spatialmath.NewPose(
		r3.Vector{X: dst.X, Y: dst.Y, Z: dst.Z}, cur.Pose().Orientation()))
	return fr.straight(ctx, s, pose, "fridge-raise-"+s.Name)
}

// stopperPose is the gripper pointing straight down at p with the stage's
// gripper angle.
func (fr *fridgeRobot) stopperPose(p fridge.Point) *referenceframe.PoseInFrame {
	return alongAxis(p, fridge.Up, fr.cfg.StageSpot().GripThetaDeg)
}

var holderSpot = fridge.Spot{Name: "stopper-holder"}

func (fr *fridgeRobot) Align(ctx context.Context, bev fridge.Beverage, thetasDeg []float64) error {
	lift := fr.cfg.Stopper.AlignLift()
	for i, th := range thetasDeg {
		spot := fr.cfg.StageSpot()
		spot.GripThetaDeg = th
		grip := fr.cfg.GripPoint(spot, bev)
		hover := fr.cfg.HoverPoint(spot, bev)
		tag := fmt.Sprintf("align%d", i+1)

		if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
			return err
		}
		if err := fr.travel(ctx, alongAxis(hover, fridge.Up, th), nil, "fridge-"+tag+"-approach"); err != nil {
			return err
		}
		if err := fr.straight(ctx, spot, alongAxis(grip, fridge.Up, th), "fridge-"+tag+"-descend"); err != nil {
			return err
		}
		// Closing centres the neck between the fingers.
		got, err := fr.grabbed(ctx)
		if err != nil {
			return err
		}
		if !got {
			_ = fr.vc.c.FridgeGripper.Open(ctx, nil)
			upErr := fr.straight(ctx, spot, alongAxis(hover, fridge.Up, th), "fridge-"+tag+"-empty-retreat")
			return errors.Join(errors.New("no bottle on the stage to centre"), upErr)
		}
		// Off the stage and back down, slowly, so it settles where the
		// fingers put it.
		if err := fr.straightSpeed(ctx, spot, alongAxis(grip.Add(fridge.Up.Scale(lift)), fridge.Up, th), "fridge-"+tag+"-lift", 10); err != nil {
			return err
		}
		down := grip.Add(fr.cfg.StagePlaceOffset())
		if err := fr.straightSpeed(ctx, spot, alongAxis(down, fridge.Up, th), "fridge-"+tag+"-set-down", 8); err != nil {
			return err
		}
		if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
			return err
		}
		if !sleepCtx(ctx, 300*time.Millisecond) {
			return ctx.Err()
		}
		if err := fr.straight(ctx, spot, alongAxis(hover, fridge.Up, th), "fridge-"+tag+"-retreat"); err != nil {
			return err
		}
	}
	return nil
}

func (fr *fridgeRobot) Uncork(ctx context.Context, bev fridge.Beverage) error {
	sc := fr.cfg.Stopper
	stage := fr.cfg.StageSpot()
	grip := fr.cfg.StopperGrip(bev)
	above := grip.Add(fridge.Up.Scale(sc.Hover()))
	holder := sc.Holder
	holderAbove := holder.Add(fridge.Up.Scale(sc.Hover()))

	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	if err := fr.travel(ctx, fr.stopperPose(above), nil, "stopper-approach-bottle"); err != nil {
		return err
	}
	if err := fr.straight(ctx, stage, fr.stopperPose(grip), "stopper-descend-bottle"); err != nil {
		return err
	}
	got, err := fr.grabbed(ctx)
	if err != nil {
		return err
	}
	if !got {
		_ = fr.vc.c.FridgeGripper.Open(ctx, nil)
		upErr := fr.straight(ctx, stage, fr.stopperPose(above), "stopper-empty-retreat")
		return errors.Join(errors.New("gripper closed on nothing at the stopper"), upErr)
	}
	// Ease it out of the neck.
	if err := fr.straightSpeed(ctx, stage, fr.stopperPose(grip.Add(fridge.Up.Scale(sc.Pull()))), "stopper-pull", 10); err != nil {
		return err
	}
	if holding, err := fr.IsHolding(ctx); err != nil {
		return err
	} else if !holding {
		return errors.New("the stopper slipped out of the gripper while pulling it")
	}
	if sc.Hover() > sc.Pull() {
		if err := fr.straight(ctx, stage, fr.stopperPose(above), "stopper-lift"); err != nil {
			return err
		}
	}
	// Across to the holder at the lift height (a short straight move, not a
	// planned one, so the arm can't wander), then straight down into it.
	high := fridge.Point{X: holder.X, Y: holder.Y, Z: math.Max(above.Z, holderAbove.Z)}
	if err := fr.straight(ctx, stage, fr.stopperPose(high), "stopper-to-holder"); err != nil {
		return err
	}
	if err := fr.straight(ctx, holderSpot, fr.stopperPose(holder), "stopper-into-holder"); err != nil {
		return err
	}
	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	if !sleepCtx(ctx, 300*time.Millisecond) {
		return ctx.Err()
	}
	return fr.straight(ctx, holderSpot, fr.stopperPose(holderAbove), "stopper-holder-retreat")
}

func (fr *fridgeRobot) Recork(ctx context.Context, bev fridge.Beverage) error {
	sc := fr.cfg.Stopper
	stage := fr.cfg.StageSpot()
	grip := fr.cfg.StopperGrip(bev)
	above := grip.Add(fridge.Up.Scale(sc.Hover()))
	holder := sc.Holder
	holderAbove := holder.Add(fridge.Up.Scale(sc.Hover()))

	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	if err := fr.travel(ctx, fr.stopperPose(holderAbove), nil, "stopper-approach-holder"); err != nil {
		return err
	}
	if err := fr.straight(ctx, holderSpot, fr.stopperPose(holder), "stopper-descend-holder"); err != nil {
		return err
	}
	got, err := fr.grabbed(ctx)
	if err != nil {
		return err
	}
	if !got {
		_ = fr.vc.c.FridgeGripper.Open(ctx, nil)
		upErr := fr.straight(ctx, holderSpot, fr.stopperPose(holderAbove), "stopper-empty-retreat")
		return errors.Join(errors.New("no stopper in the holder"), upErr)
	}
	high := fridge.Point{X: holder.X, Y: holder.Y, Z: math.Max(above.Z, holderAbove.Z)}
	if err := fr.straight(ctx, holderSpot, fr.stopperPose(high), "stopper-lift-holder"); err != nil {
		return err
	}
	// Straight across to above the bottle, then down.
	if err := fr.straight(ctx, stage, fr.stopperPose(above), "stopper-to-bottle"); err != nil {
		return err
	}
	// Down to just above the neck, then slowly press it in.
	if err := fr.straight(ctx, stage, fr.stopperPose(grip.Add(fridge.Up.Scale(sc.Pull()))), "stopper-descend-bottle"); err != nil {
		return err
	}
	if err := fr.straightSpeed(ctx, stage, fr.stopperPose(grip.Add(fridge.Up.Scale(-sc.Press()))), "stopper-press", 10); err != nil {
		return err
	}
	if err := fr.vc.c.FridgeGripper.Open(ctx, nil); err != nil {
		return err
	}
	if !sleepCtx(ctx, 300*time.Millisecond) {
		return ctx.Err()
	}
	return fr.straight(ctx, stage, fr.stopperPose(above), "stopper-bottle-retreat")
}

func (fr *fridgeRobot) IsHolding(ctx context.Context) (bool, error) {
	s, err := fr.vc.c.FridgeGripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return false, err
	}
	return s.IsHoldingSomething, nil
}

// ObserveTag moves the arm (planned, collision-checked) to the tile's
// observe pose and reads the tag's pose from the pose tracker several
// times, each transformed into the world frame.
func (fr *fridgeRobot) ObserveTag(ctx context.Context, tile fridge.TileConfig) ([]fridge.TagSample, error) {
	if err := fr.travel(ctx, poseFromConfig(tile.ObservePose), nil, fmt.Sprintf("fridge-observe-tag%d", tile.TagID)); err != nil {
		return nil, err
	}
	// Let the arm settle and the camera deliver a frame taken at rest.
	if !sleepCtx(ctx, 250*time.Millisecond) {
		return nil, ctx.Err()
	}
	id := strconv.Itoa(tile.TagID)
	out := []fridge.TagSample{}
	for i := 0; i < fr.cfg.TagSampleCount(); i++ {
		poses, err := fr.vc.c.FridgeTagTracker.Poses(ctx, []string{id}, nil)
		if err != nil {
			return nil, err
		}
		if p, ok := poses[id]; ok && p != nil {
			w, err := fr.vc.c.Rfs.TransformPose(ctx, p, "world", nil)
			if err != nil {
				return nil, err
			}
			out = append(out, tagSample(w.Pose()))
		}
		if !sleepCtx(ctx, 150*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
	return out, nil
}

// tagSample converts a world-frame tag pose to the fridge package's form:
// the rotation matrix's columns are the tag's axes in world coordinates.
func tagSample(p spatialmath.Pose) fridge.TagSample {
	pt := p.Point()
	rm := p.Orientation().RotationMatrix()
	var r [3][3]float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			r[i][j] = rm.At(i, j)
		}
	}
	return fridge.TagSample{Pos: fridge.Point{X: pt.X, Y: pt.Y, Z: pt.Z}, R: r}
}

func poseFromConfig(p fridge.PoseConfig) *referenceframe.PoseInFrame {
	ox, oy, oz, th := p.Orientation()
	return referenceframe.NewPoseInFrame("world", spatialmath.NewPose(
		r3.Vector{X: p.X, Y: p.Y, Z: p.Z},
		&spatialmath.OrientationVectorDegrees{OX: ox, OY: oy, OZ: oz, Theta: th},
	))
}

// Finish moves the arm to park_pose, if configured, with motion planning.
func (fr *fridgeRobot) Finish(ctx context.Context) error {
	if fr.cfg.ParkPose != nil {
		if err := fr.travel(ctx, poseFromConfig(*fr.cfg.ParkPose), nil, "fridge-park"); err != nil {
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
