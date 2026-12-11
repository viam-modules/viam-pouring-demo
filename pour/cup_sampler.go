package pour

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/spatialmath"
	viz "go.viam.com/rdk/vision"
)

// errCupUnstable means the cup camera saw a glass but the samples did not agree
// on where it is, even after the extra batch (for example the glass was still
// being placed, or a hand was merged into the cloud).
var errCupUnstable = errors.New("cup position unstable")

// autoPickupPollInterval is the pause between looks while auto pickup waits for
// a glass to be placed or removed.
const autoPickupPollInterval = 500 * time.Millisecond

// cupTarget is where to pick the cup up, built from several samples.
type cupTarget struct {
	// Center is the median of the agreeing samples (world frame, mm).
	Center r3.Vector
	// Obj is the agreeing sample nearest Center, with its geometry moved onto
	// Center. It is added to the world state as an obstacle for the approach.
	Obj       *viz.Object
	Consensus cupConsensus
}

// LocateCup samples the SAM3 cup camera pickup_samples times (default 5). If
// the samples disagree by more than pickup_max_deviation_mm, it takes the same
// number again and keeps only the samples that agree. It returns errNoObjects
// when most samples see no cup and errCupUnstable when the samples still do not
// agree.
func (vc *VinoCart) LocateCup(ctx context.Context) (*cupTarget, error) {
	n := vc.conf.pickupSamples()
	maxDev := vc.conf.pickupMaxDeviationMM()

	start := time.Now()
	objs, err := vc.sampleCups(ctx, n)
	if err != nil {
		return nil, err
	}
	res := judgeCupSamples(cupObservations(objs), maxDev, false)
	vc.logger.Infof("LocateCup batch 1 in %v: %v", time.Since(start), res)

	if res.Verdict == cupNeedMore {
		more, err := vc.sampleCups(ctx, n)
		if err != nil {
			return nil, err
		}
		objs = append(objs, more...)
		res = judgeCupSamples(cupObservations(objs), maxDev, true)
		vc.logger.Infof("LocateCup batch 2 in %v: %v", time.Since(start), res)
	}

	switch res.Verdict {
	case cupStable:
		return newCupTarget(objs, res)
	case cupAbsent:
		return nil, errNoObjects
	default:
		return nil, fmt.Errorf("%w: %v", errCupUnstable, res)
	}
}

// sampleCups reads the cup camera n times. An entry is nil when that sample saw
// no cup.
func (vc *VinoCart) sampleCups(ctx context.Context, n int) ([]*viz.Object, error) {
	out := make([]*viz.Object, 0, n)
	for i := 0; i < n; i++ {
		if i > 0 {
			if err := sleepCtx(ctx, vc.conf.pickupSampleInterval()); err != nil {
				return nil, err
			}
		}
		objects, err := vc.FindCups(ctx)
		if err != nil {
			return nil, err
		}
		switch len(objects) {
		case 0:
			out = append(out, nil)
		case 1:
			out = append(out, objects[0])
		default:
			return nil, fmt.Errorf("too many objects %d", len(objects))
		}
	}
	return out, nil
}

func cupObservations(objs []*viz.Object) []cupObservation {
	obs := make([]cupObservation, len(objs))
	for i, o := range objs {
		if o == nil || o.Size() == 0 {
			continue
		}
		md := o.MetaData()
		obs[i] = cupObservation{Detected: true, Center: md.Center()}
	}
	return obs
}

func newCupTarget(objs []*viz.Object, res cupConsensus) (*cupTarget, error) {
	if len(res.Inliers) == 0 {
		return nil, fmt.Errorf("no agreeing cup samples: %v", res)
	}

	best := res.Inliers[0]
	bestDist := -1.0
	for _, i := range res.Inliers {
		md := objs[i].MetaData()
		d := xyDistance(md.Center(), res.Center)
		if bestDist < 0 || d < bestDist {
			best, bestDist = i, d
		}
	}
	rep := objs[best]
	if rep.Geometry == nil {
		return nil, fmt.Errorf("cup sample %d has no geometry", best)
	}

	md := rep.MetaData()
	repCenter := md.Center()
	shift := r3.Vector{X: res.Center.X - repCenter.X, Y: res.Center.Y - repCenter.Y}
	geom := rep.Geometry.Transform(spatialmath.NewPoseFromPoint(shift))
	geom.SetLabel("cup")

	return &cupTarget{
		Center:    res.Center,
		Obj:       &viz.Object{PointCloud: rep.PointCloud, Geometry: geom},
		Consensus: res,
	}, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ---- auto pickup

// autoRun is one run of the auto pickup loop.
type autoRun struct {
	cancel context.CancelFunc
	// stop asks the loop to exit at its next idle point, so a glass already in
	// the gripper is still poured and put back.
	stop atomic.Bool
	done chan struct{}
}

// StartAutoPickup starts the auto pickup loop, or keeps a stopping one running.
// It fails while a manual command is moving the arms.
func (vc *VinoCart) StartAutoPickup() error {
	vc.autoLock.Lock()
	defer vc.autoLock.Unlock()

	if vc.auto != nil {
		vc.auto.stop.Store(false)
		return nil
	}
	if vc.manual > 0 {
		return errors.New("a manual command is running; try auto pickup again when it finishes")
	}

	ctx, cancel := context.WithCancel(context.Background())
	run := &autoRun{cancel: cancel, done: make(chan struct{})}
	vc.auto = run

	go func() {
		defer close(run.done)
		for {
			vc.runAutoPickup(ctx, run)

			vc.autoLock.Lock()
			if ctx.Err() == nil && !run.stop.Load() {
				// Turned back on while it was stopping: keep going.
				vc.autoLock.Unlock()
				continue
			}
			if vc.auto == run {
				vc.auto = nil
			}
			vc.autoLock.Unlock()
			break
		}
		vc.setStatus("manual mode")
	}()
	return nil
}

// StopAutoPickup asks the auto pickup loop to exit once it is idle.
func (vc *VinoCart) StopAutoPickup() {
	vc.autoLock.Lock()
	defer vc.autoLock.Unlock()
	if vc.auto != nil {
		vc.auto.stop.Store(true)
	}
}

// killAutoPickup cancels the auto pickup loop at once and waits for it.
func (vc *VinoCart) killAutoPickup() {
	vc.autoLock.Lock()
	run := vc.auto
	vc.autoLock.Unlock()
	if run == nil {
		return
	}
	run.cancel()
	<-run.done
}

// beginManualCommand marks a manual command as running, so auto pickup cannot
// start under it. It fails while auto pickup is running.
func (vc *VinoCart) beginManualCommand() (release func(), err error) {
	vc.autoLock.Lock()
	defer vc.autoLock.Unlock()
	if vc.auto != nil {
		return nil, errors.New(`auto pickup is running; send {"auto-pickup": false} first (only status, stop and auto-pickup are allowed)`)
	}
	vc.manual++
	return func() {
		vc.autoLock.Lock()
		vc.manual--
		vc.autoLock.Unlock()
	}, nil
}

func (vc *VinoCart) autoPickupRunning() bool {
	vc.autoLock.Lock()
	defer vc.autoLock.Unlock()
	return vc.auto != nil
}

func (vc *VinoCart) runAutoPickup(ctx context.Context, run *autoRun) {
	vc.logger.Infof("auto pickup started")
	defer vc.logger.Infof("auto pickup stopped")

	stopRequested := func() bool { return ctx.Err() != nil || run.stop.Load() }
	for !stopRequested() {
		if err := vc.autoPickupCycle(ctx, stopRequested); err != nil {
			vc.logger.Errorf("auto pickup: %v", err)
			if sleepCtx(ctx, autoPickupPollInterval) != nil {
				return
			}
		}
	}
}

// WaitForCupAndGo runs one auto pickup cycle: wait for a glass the samples
// agree on, pick it up, pour, put it back, and wait for it to be taken away.
func (vc *VinoCart) WaitForCupAndGo(ctx context.Context) error {
	return vc.autoPickupCycle(ctx, func() bool { return ctx.Err() != nil })
}

func (vc *VinoCart) autoPickupCycle(ctx context.Context, stopRequested func() bool) error {
	vc.setStatus("looking")

	// Park the arms out of the camera's view once, then only watch the camera
	// until a glass is placed.
	if err := vc.Reset(ctx); err != nil {
		return err
	}

	var target *cupTarget
	for target == nil {
		if stopRequested() {
			return ctx.Err()
		}
		t, err := vc.LocateCup(ctx)
		switch {
		case err == nil:
			target = t
		case errors.Is(err, errNoObjects), errors.Is(err, errCupUnstable):
			vc.logger.Debugf("auto pickup waiting for a glass: %v", err)
			if err := sleepCtx(ctx, autoPickupPollInterval); err != nil {
				return err
			}
		default:
			return err
		}
	}

	if err := vc.pickUpCup(ctx, target); err != nil {
		return err
	}
	if err := vc.PourPrep(ctx); err != nil {
		return err
	}
	if err := vc.Pour(ctx); err != nil {
		return err
	}
	if err := vc.PutBack(ctx); err != nil {
		return err
	}

	vc.setStatus("waiting")
	vc.logger.Infof("waiting for the glass to be taken away")
	for {
		if stopRequested() {
			return ctx.Err()
		}
		_, err := vc.LocateCup(ctx)
		switch {
		case errors.Is(err, errNoObjects):
			return nil
		case err == nil, errors.Is(err, errCupUnstable):
			if err := sleepCtx(ctx, autoPickupPollInterval); err != nil {
				return err
			}
		default:
			return err
		}
	}
}
