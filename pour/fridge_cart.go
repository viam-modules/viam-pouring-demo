package pour

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"

	"github.com/viam-modules/viam-pouring-demo/pour/fridge"
)

// errFridgeBlocked means the fridge has a fault an operator must clear, so
// the demo can't run.
var errFridgeBlocked = errors.New("fridge needs attention")

// acquireMotion takes the lock that serializes everything that moves the
// arms: demo steps, manual commands and fridge moves.
func (vc *VinoCart) acquireMotion(ctx context.Context) error {
	select {
	case vc.motionLock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (vc *VinoCart) releaseMotion() {
	<-vc.motionLock
}

// stoppable derives a context that the stop command cancels. Fridge
// sequences run under one, so stop ends the whole sequence, not just the
// move in progress.
func (vc *VinoCart) stoppable(parent context.Context) (context.Context, func()) {
	return vc.stoppableHalting(parent, true)
}

type stopEntry struct {
	cancel context.CancelFunc
	// halt: stopping this faults the fridge (a fridge sequence).
	halt bool
}

// stoppableHalting is stoppable; halt says whether stopping it should
// fault the fridge (true for fridge moves, false for a pour).
func (vc *VinoCart) stoppableHalting(parent context.Context, halt bool) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	vc.stopMu.Lock()
	if vc.stopCancels == nil {
		vc.stopCancels = map[int]stopEntry{}
	}
	vc.stopSeq++
	id := vc.stopSeq
	vc.stopCancels[id] = stopEntry{cancel: cancel, halt: halt}
	vc.stopMu.Unlock()
	return ctx, func() {
		vc.stopMu.Lock()
		delete(vc.stopCancels, id)
		vc.stopMu.Unlock()
		cancel()
	}
}

// stopFridgeSequences cancels every running stoppable sequence and reports
// whether one of them was a fridge move (so the fridge should halt).
func (vc *VinoCart) stopFridgeSequences() bool {
	vc.pourPending.Store(false)
	vc.stopMu.Lock()
	defer vc.stopMu.Unlock()
	halt := false
	for id, e := range vc.stopCancels {
		e.cancel()
		halt = halt || e.halt
		delete(vc.stopCancels, id)
	}
	return halt
}

func (vc *VinoCart) withMotion(ctx context.Context, f func() error) error {
	if err := vc.acquireMotion(ctx); err != nil {
		return err
	}
	defer vc.releaseMotion()
	return f()
}

func (vc *VinoCart) initFridge() error {
	if vc.conf.Fridge == nil {
		return nil
	}
	path := vc.conf.Fridge.StateFile
	if path == "" {
		path = fridge.DefaultStatePath()
	}
	m, err := fridge.NewManager(vc.conf.Fridge, vc.conf.BottleHeight, &fridge.Store{Path: path}, vc.logger.Sublogger("fridge"))
	if err != nil {
		return err
	}
	vc.fridge = m
	vc.fridgeRobot = &fridgeRobot{vc: vc, cfg: vc.conf.Fridge}
	vc.pourKick = make(chan struct{}, 1)

	ctx, cancel := context.WithCancel(context.Background())
	vc.fridgeCancel = cancel
	vc.fridgeWG.Add(1)
	go vc.fridgeWorker(ctx)
	return nil
}

// fridgeWorker does pending fridge work (a guest's choice, an expired staged
// bottle, recovery after a power failure) whenever the arms are free.
func (vc *VinoCart) fridgeWorker(ctx context.Context) {
	defer vc.fridgeWG.Done()
	for {
		wait := 30 * time.Second
		if d := vc.fridge.NextDeadline(); !d.IsZero() {
			if until := time.Until(d); until < wait {
				wait = until
			}
		}
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-vc.fridge.Kick():
		case <-vc.pourKick:
		case <-timer.C:
		}
		timer.Stop()

		if !vc.fridge.NeedsWork() && !vc.pourPending.Load() {
			continue
		}
		if err := vc.acquireMotion(ctx); err != nil {
			return
		}
		err := vc.fridgeStepLocked(ctx)
		if err != nil {
			vc.pourPending.Store(false) // don't pour after a failed swap
		} else if vc.pourPending.Load() && !vc.fridge.NeedsWork() {
			vc.pourPending.Store(false)
			if perr := vc.pourSelected(ctx); perr != nil {
				vc.logger.Errorf("pour after selection: %v", perr)
			}
		}
		vc.releaseMotion()
		if err != nil {
			vc.logger.Errorf("fridge: %v", err)
			// Don't spin on a persistent planning failure.
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
		}
	}
}

// pourSelected runs the full demo for a guest's staged selection. Call it
// with the motion lock held. The glass can only be seen once the arms are
// back at prep (the cup camera is on the left arm, which has just been at
// the fridge), so this doesn't look first: FullDemo's Touch resets the arms
// and then looks, and with no glass it stops there.
func (vc *VinoCart) pourSelected(ctx context.Context) error {
	s := vc.fridge.Snapshot()
	if s.Fault != "" || s.Staged() == "" {
		return nil
	}
	if vc.loopCancel != nil {
		return nil // the loop pours
	}
	vc.logger.Infof("fridge: %q is staged; running the demo", s.Staged())
	ctx, done := vc.stoppableHalting(ctx, false)
	defer done()
	defer vc.setStatus("manual mode")
	err := vc.FullDemo(ctx)
	if errors.Is(err, errNoObjects) || (err != nil && strings.Contains(err.Error(), "matching object")) {
		vc.logger.Infof("fridge: no glass on the table, so not pouring %q", s.Staged())
		return nil
	}
	return err
}

// fridgeStepLocked runs one Step with the motion lock held, showing what the
// arm is doing in the cart status.
func (vc *VinoCart) fridgeStepLocked(ctx context.Context) error {
	if !vc.fridge.NeedsWork() {
		return nil
	}
	s := vc.fridge.Snapshot()
	status := "returning"
	switch {
	case s.Transit != nil:
		status = "recovering"
	case s.Desired != "" && s.Desired != s.Staged():
		status = "swapping"
	}
	prev := vc.getStatus()
	vc.setStatus(status)
	defer vc.setStatus(prev)
	ctx, done := vc.stoppable(ctx)
	defer done()
	_, err := vc.fridge.Step(ctx, vc.fridgeRobot)
	return err
}

// fridgeBeforeDemo runs at the start of FullDemo with the motion lock held.
// It makes sure a bottle is staged when a guest's glass is on the table, and
// otherwise does any pending fridge work. It returns errNoObjects when there
// is no glass, without moving the cup arm.
func (vc *VinoCart) fridgeBeforeDemo(ctx context.Context) error {
	s := vc.fridge.Snapshot()
	if s.Fault != "" {
		return fmt.Errorf("%w: %s", errFridgeBlocked, s.Fault)
	}
	expired := vc.fridge.NeedsWork() && s.Transit == nil && (s.Desired == "" || s.Desired == s.Staged())
	if s.Staged() != "" && !vc.fridge.NeedsWork() {
		return nil
	}

	cups, err := vc.FindCups(ctx)
	if err != nil {
		return err
	}
	if len(cups) == 0 {
		// Nobody waiting: let the fridge do its own work now.
		if err := vc.fridgeStepLocked(ctx); err != nil {
			return err
		}
		return errNoObjects
	}

	// A guest is waiting. Don't send a bottle that is about to be poured
	// back to the fridge just because its timer ran out.
	if expired {
		if err := vc.fridge.MarkServed(); err != nil {
			return err
		}
	}
	prev := vc.getStatus()
	vc.setStatus("swapping")
	defer vc.setStatus(prev)
	ctx, done := vc.stoppable(ctx)
	defer done()
	return vc.fridge.EnsureStaged(ctx, vc.fridgeRobot)
}

// useStagedBottleHeight points the bottle-top frame at the staged bottle's
// height, which can differ per beverage (water vs. wine).
func (vc *VinoCart) useStagedBottleHeight() {
	if vc.fridge == nil {
		return
	}
	b, ok := vc.fridge.StagedBeverage()
	if !ok || b.BottleHeightMm <= 0 {
		return
	}
	vc.setBottleHeight(b.BottleHeightMm)
}

// fridgeDoCommand handles the fridge commands. handled is false if cmd is not
// a fridge command.
func (vc *VinoCart) fridgeDoCommand(ctx context.Context, cmd map[string]interface{}) (map[string]interface{}, bool, error) {
	isFridgeCmd := false
	for _, k := range []string{"select-beverage", "fridge-status", "fridge-set", "fridge-clear-fault", "fridge-retry", "fridge-reset-state", "fridge-step", "fridge-restock", "fridge-observe", "fridge-hole-pose", "fridge-return", "fridge-scene", "fridge-uncork", "fridge-recork", "fridge-stopper-set", "fridge-admin-status", "fridge-stage-from", "fridge-store", "fridge-beverage-set"} {
		if _, ok := cmd[k]; ok {
			isFridgeCmd = true
		}
	}
	if !isFridgeCmd {
		return nil, false, nil
	}
	if vc.fridge == nil {
		return nil, true, fmt.Errorf("no fridge configured")
	}

	var err error
	switch {
	case cmd["select-beverage"] != nil:
		id, ok := cmd["select-beverage"].(string)
		if !ok {
			return nil, true, fmt.Errorf("select-beverage must be a beverage id")
		}
		err = vc.fridge.Select(id)
		if err == nil && vc.conf.Fridge.PourAfterSelect && vc.loopCancel == nil {
			vc.pourPending.Store(true)
			select {
			case vc.pourKick <- struct{}{}:
			default:
			}
		}
	case cmd["fridge-set"] != nil:
		args, ok := cmd["fridge-set"].(map[string]interface{})
		if !ok {
			return nil, true, fmt.Errorf(`fridge-set must be {"location": ..., "beverage": ...}`)
		}
		loc, _ := args["location"].(string)
		bev, _ := args["beverage"].(string)
		err = vc.fridge.SetLocation(loc, bev)
	case cmd["fridge-clear-fault"] == true:
		err = vc.fridge.ClearFault()
	case cmd["fridge-restock"] != nil:
		args, ok := cmd["fridge-restock"].(map[string]interface{})
		if !ok {
			return nil, true, fmt.Errorf(`fridge-restock must be {"T0-1": "pinot", "T0-2": "", ...}`)
		}
		layout := map[string]string{}
		for hole, v := range args {
			id, ok := v.(string)
			if !ok {
				return nil, true, fmt.Errorf("fridge-restock: %q must map to a beverage id or \"\"", hole)
			}
			layout[hole] = id
		}
		err = vc.fridge.Restock(layout)
	case cmd["fridge-observe"] != nil:
		if vc.loopCancel != nil {
			return nil, true, fmt.Errorf("fridge-observe moves the arm; use it in manual mode")
		}
		tagID, err := tagIDArg(cmd["fridge-observe"])
		if err != nil {
			return nil, true, err
		}
		var res map[string]interface{}
		err = vc.withMotion(ctx, func() error {
			ctx, done := vc.stoppable(ctx)
			defer done()
			obs, spots, err := vc.fridge.Observe(ctx, vc.fridgeRobot, tagID)
			if err != nil {
				return err
			}
			res = vc.tilePoses(obs, spots, "")
			return nil
		})
		return res, true, err
	case cmd["fridge-hole-pose"] != nil:
		args, _ := cmd["fridge-hole-pose"].(map[string]interface{})
		tagID, err := tagIDArg(args)
		if err != nil {
			return nil, true, err
		}
		bevID, _ := args["beverage"].(string)
		obs, ok := vc.fridge.LastObservation(tagID)
		if !ok {
			return nil, true, fmt.Errorf("tile %d hasn't been looked at yet; run fridge-observe", tagID)
		}
		res := vc.tilePoses(obs, vc.fridge.HoleSpots(obs), bevID)
		return res, true, nil
	case cmd["fridge-return"] == true:
		err = vc.fridge.RequestReturn()
	case cmd["fridge-admin-status"] == true:
		return vc.fridge.AdminStatus(), true, nil
	case cmd["fridge-stage-from"] != nil:
		loc, err2 := locationArg(cmd["fridge-stage-from"])
		if err2 != nil {
			return nil, true, err2
		}
		err = vc.fridge.AdminStageFrom(loc)
	case cmd["fridge-store"] != nil:
		loc, err2 := locationArg(cmd["fridge-store"])
		if err2 != nil {
			return nil, true, err2
		}
		err = vc.fridge.AdminStore(loc)
	case cmd["fridge-beverage-set"] != nil:
		args, ok := cmd["fridge-beverage-set"].(map[string]interface{})
		if !ok {
			return nil, true, fmt.Errorf(`fridge-beverage-set must be {"id", "name", "kind", "bottle_height_mm", "no_stopper"}`)
		}
		b := fridge.BeverageConfig{}
		b.ID, _ = args["id"].(string)
		b.Name, _ = args["name"].(string)
		b.Kind, _ = args["kind"].(string)
		b.BottleHeightMm, _ = args["bottle_height_mm"].(float64)
		b.NoStopper, _ = args["no_stopper"].(bool)
		err = vc.fridge.SetBeverage(b)
	case cmd["fridge-uncork"] == true:
		err = vc.withMotion(ctx, func() error {
			ctx, done := vc.stoppable(ctx)
			defer done()
			return vc.fridge.Uncork(ctx, vc.fridgeRobot)
		})
	case cmd["fridge-recork"] == true:
		err = vc.withMotion(ctx, func() error {
			ctx, done := vc.stoppable(ctx)
			defer done()
			return vc.fridge.Recork(ctx, vc.fridgeRobot)
		})
	case cmd["fridge-stopper-set"] != nil:
		args, ok := cmd["fridge-stopper-set"].(map[string]interface{})
		off, ok2 := args["off"].(bool)
		if !ok || !ok2 {
			return nil, true, fmt.Errorf(`fridge-stopper-set must be {"off": true|false}`)
		}
		err = vc.fridge.SetStopperOff(off)
	case cmd["fridge-scene"] == true:
		return map[string]interface{}{"objects": sceneToMaps(vc.fridge.Scene())}, true, nil
	case cmd["fridge-retry"] == true:
		err = vc.fridge.Retry()
	case cmd["fridge-reset-state"] == true:
		err = vc.fridge.ResetToConfig()
	case cmd["fridge-step"] == true:
		if vc.loopCancel != nil {
			return nil, true, fmt.Errorf("fridge-step is for manual mode; the worker does this in loop mode")
		}
		err = vc.withMotion(ctx, func() error { return vc.fridgeStepLocked(ctx) })
	}
	return map[string]interface{}{"fridge": vc.fridge.Status()}, true, err
}

// LockMotion takes the motion lock for callers outside the service (the
// command-line tools) and returns the function that releases it.
func (vc *VinoCart) LockMotion(ctx context.Context) (func(), error) {
	if err := vc.acquireMotion(ctx); err != nil {
		return nil, err
	}
	return vc.releaseMotion, nil
}

// tagIDArg reads {"tag_id": N}.
func tagIDArg(arg interface{}) (int, error) {
	m, ok := arg.(map[string]interface{})
	if !ok {
		return 0, fmt.Errorf(`expected {"tag_id": N}`)
	}
	v, ok := m["tag_id"].(float64)
	if !ok {
		return 0, fmt.Errorf(`expected {"tag_id": N}`)
	}
	return int(v), nil
}

// locationArg reads {"location": "T0-3"} or a bare "T0-3".
func locationArg(v interface{}) (string, error) {
	switch a := v.(type) {
	case string:
		return a, nil
	case map[string]interface{}:
		if loc, ok := a["location"].(string); ok {
			return loc, nil
		}
	}
	return "", fmt.Errorf(`expected {"location": "T0-1"}`)
}

// tilePoses reports a tile look and, for each hole, the bottle base and the
// gripper's grip and hover poses for a bottle of the given beverage (the
// cart's bottle_height if none), so they can be checked against the real
// holes before anything is picked.
func (vc *VinoCart) tilePoses(obs fridge.TileObservation, spots []fridge.Spot, bevID string) map[string]interface{} {
	bev := fridge.Beverage{ID: bevID, BottleHeightMm: vc.conf.BottleHeight}
	if b, ok := vc.fridge.Beverage(bevID); ok {
		bev = b
	}
	pt := func(p fridge.Point) map[string]interface{} {
		return map[string]interface{}{"x": p.X, "y": p.Y, "z": p.Z}
	}
	holes := map[string]interface{}{}
	for _, sp := range spots {
		holes[sp.Name] = map[string]interface{}{
			"bottle_axis": pt(sp.UpAxis()),
			"bottle_base": pt(sp.Base),
			"grip":        pt(vc.conf.Fridge.GripPoint(sp, bev)),
			"hover":       pt(vc.conf.Fridge.HoverPoint(sp, bev)),
			"lift":        pt(vc.conf.Fridge.LiftPoint(sp, bev)),
			"carry":       pt(vc.conf.Fridge.CarryPoint(sp, bev)),
		}
	}
	return map[string]interface{}{
		"tag_id":      obs.TagID,
		"tag":         pt(obs.Pos),
		"samples":     obs.Samples,
		"spread_mm":   obs.SpreadMm,
		"tilt_deg":    obs.TiltDeg,
		"heading_deg": obs.HeadingDeg(),
		"holes":       holes,
	}
}

// fridgeSceneObstacles are the fridge scene's planning obstacles (bottles at
// the stage and in known holes), for a Move's WorldState. Locations in
// exclude are left out.
func (vc *VinoCart) fridgeSceneObstacles(exclude ...string) ([]*referenceframe.GeometriesInFrame, error) {
	if vc.fridge == nil {
		return nil, nil
	}
	geoms := []spatialmath.Geometry{}
	for _, o := range vc.fridge.Scene(exclude...) {
		if !o.Plan {
			continue
		}
		ax := sceneAxis(o)
		g, err := spatialmath.NewBox(
			spatialmath.NewPose(r3.Vector{X: o.Center.X, Y: o.Center.Y, Z: o.Center.Z},
				&spatialmath.OrientationVectorDegrees{OX: ax.X, OY: ax.Y, OZ: ax.Z, Theta: o.YawDeg}),
			r3.Vector{X: o.Dims.X, Y: o.Dims.Y, Z: o.Dims.Z},
			"fridge-"+o.ID,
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

// sceneAxis is a scene object's box Z axis, straight up if unset.
func sceneAxis(o fridge.SceneObject) fridge.Point {
	if o.Axis == (fridge.Point{}) {
		return fridge.Up
	}
	return o.Axis
}

// sceneToMaps is the fridge-scene DoCommand answer, read by the fridge-scene
// world state store.
func sceneToMaps(objs []fridge.SceneObject) []interface{} {
	out := []interface{}{}
	for _, o := range objs {
		ax := sceneAxis(o)
		out = append(out, map[string]interface{}{
			"ax":       ax.X,
			"ay":       ax.Y,
			"az":       ax.Z,
			"id":       o.ID,
			"kind":     o.Kind,
			"location": o.Location,
			"beverage": o.Beverage,
			"label":    o.Label,
			"x":        o.Center.X,
			"y":        o.Center.Y,
			"z":        o.Center.Z,
			"dx":       o.Dims.X,
			"dy":       o.Dims.Y,
			"dz":       o.Dims.Z,
			"yaw":      o.YawDeg,
			"plan":     o.Plan,
		})
	}
	return out
}
