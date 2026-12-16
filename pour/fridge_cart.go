package pour

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.viam.com/rdk/referenceframe"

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
		case <-timer.C:
		}
		timer.Stop()

		if !vc.fridge.NeedsWork() {
			continue
		}
		if err := vc.acquireMotion(ctx); err != nil {
			return
		}
		err := vc.fridgeStepLocked(ctx)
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
	for _, k := range []string{"select-beverage", "fridge-status", "fridge-set", "fridge-clear-fault", "fridge-retry", "fridge-reset-state", "fridge-step", "fridge-restock", "fridge-hole-pose"} {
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
			return nil, true, fmt.Errorf(`fridge-restock must be {"R1C1": "pinot", "R1C2": "", ...}`)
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
	case cmd["fridge-hole-pose"] != nil:
		return vc.fridgeHolePose(cmd["fridge-hole-pose"])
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

// fridgeHolePose answers {"fridge-hole-pose": {"row": 1, "col": 2,
// "beverage": "pinot"}} with the world grip and hover poses, without moving
// anything, to check the grid against the CAD model.
func (vc *VinoCart) fridgeHolePose(arg interface{}) (map[string]interface{}, bool, error) {
	args, ok := arg.(map[string]interface{})
	if !ok {
		return nil, true, fmt.Errorf(`fridge-hole-pose must be {"row": 1, "col": 1, "beverage": "..."}`)
	}
	row, _ := args["row"].(float64)
	col, _ := args["col"].(float64)
	bevID, _ := args["beverage"].(string)
	bev := fridge.Beverage{ID: bevID, BottleHeightMm: vc.conf.BottleHeight}
	if bevID != "" {
		b, ok := vc.conf.Fridge.Beverage(bevID, vc.conf.BottleHeight)
		if !ok {
			return nil, true, fmt.Errorf("unknown beverage %q", bevID)
		}
		bev = b
	}
	grip, hover, err := HoleGripPose(vc.conf.Fridge, int(row), int(col), bev)
	if err != nil {
		return nil, true, err
	}
	toMap := func(p *referenceframe.PoseInFrame) map[string]interface{} {
		pt := p.Pose().Point()
		o := p.Pose().Orientation().OrientationVectorDegrees()
		return map[string]interface{}{
			"x": pt.X, "y": pt.Y, "z": pt.Z,
			"o_x": o.OX, "o_y": o.OY, "o_z": o.OZ, "theta": o.Theta,
		}
	}
	return map[string]interface{}{
		"hole":  fridge.HoleName(int(row), int(col)),
		"grip":  toMap(grip),
		"hover": toMap(hover),
	}, true, nil
}
