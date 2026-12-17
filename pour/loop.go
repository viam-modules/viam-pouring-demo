package pour

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// loopPollInterval is the pause between looks while the loop waits for a glass
// to be placed or removed.
const loopPollInterval = 500 * time.Millisecond

// loopRemovalConfirmations is how many LocateCup calls in a row must find no
// glass before the loop treats the poured glass as taken away. A filled glass
// can drop out of the segmentation for a moment; re-arming then would pick it
// up and pour into it again.
const loopRemovalConfirmations = 2

// loopRun is one run of the loop.
type loopRun struct {
	cancel context.CancelFunc
	// stop asks the loop to exit at its next idle point, so a glass already in
	// the gripper is still poured and put back.
	stop atomic.Bool
	done chan struct{}
}

// StartLoop starts the loop, or keeps a stopping one running.
// It fails while a manual command is moving the arms.
func (vc *VinoCart) StartLoop() error {
	vc.loopLock.Lock()
	defer vc.loopLock.Unlock()

	if vc.loop != nil {
		vc.loop.stop.Store(false)
		return nil
	}
	if vc.manual > 0 {
		return errors.New("a manual command is running; try loop again when it finishes")
	}
	vc.loopErr = ""

	ctx, cancel := context.WithCancel(context.Background())
	run := &loopRun{cancel: cancel, done: make(chan struct{})}
	vc.loop = run

	go func() {
		defer close(run.done)
		for {
			err := vc.runLoop(ctx, run)

			vc.loopLock.Lock()
			if err == nil && ctx.Err() == nil && !run.stop.Load() {
				// Turned back on while it was stopping: keep going.
				vc.loopLock.Unlock()
				continue
			}
			if err != nil {
				vc.loopErr = err.Error()
			}
			if vc.loop == run {
				vc.loop = nil
			}
			vc.loopLock.Unlock()
			break
		}
		vc.setStatus("manual mode")
	}()
	return nil
}

// StopLoop asks the loop to exit once it is idle.
func (vc *VinoCart) StopLoop() {
	vc.loopLock.Lock()
	defer vc.loopLock.Unlock()
	if vc.loop != nil {
		vc.loop.stop.Store(true)
	}
}

// killLoop cancels the loop at once and waits for it.
func (vc *VinoCart) killLoop() {
	vc.loopLock.Lock()
	run := vc.loop
	vc.loopLock.Unlock()
	if run == nil {
		return
	}
	run.cancel()
	<-run.done
}

// beginManualCommand marks a manual command as running, so the loop cannot start
// under it. It fails while the loop is running.
func (vc *VinoCart) beginManualCommand() (release func(), err error) {
	vc.loopLock.Lock()
	defer vc.loopLock.Unlock()
	if vc.loop != nil {
		return nil, errors.New(`loop is running; send {"loop": false} first (only status, stop and loop are allowed)`)
	}
	vc.manual++
	return func() {
		vc.loopLock.Lock()
		vc.manual--
		vc.loopLock.Unlock()
	}, nil
}

func (vc *VinoCart) loopRunning() bool {
	vc.loopLock.Lock()
	defer vc.loopLock.Unlock()
	return vc.loop != nil
}

// loopError is why the loop last stopped on a failure, or "" if it did not.
func (vc *VinoCart) loopError() string {
	vc.loopLock.Lock()
	defer vc.loopLock.Unlock()
	return vc.loopErr
}

// runLoop runs cycles until a stop is requested or a cycle fails. A failure
// ends the loop rather than restarting it: after a failed pick, pour or put
// back, Reset sets down whatever the gripper holds where the arm is, and a new
// cycle would pick that glass up and pour into it again. Someone has to look
// at the cart and turn the loop back on.
func (vc *VinoCart) runLoop(ctx context.Context, run *loopRun) error {
	vc.logger.Infof("loop started")
	defer vc.logger.Infof("loop stopped")

	stopRequested := func() bool { return ctx.Err() != nil || run.stop.Load() }
	for !stopRequested() {
		if err := vc.loopCycle(ctx, stopRequested); err != nil {
			if stopRequested() {
				// "stop", {"loop": false} or Close interrupted the cycle.
				vc.logger.Infof("loop cycle interrupted by stop: %v", err)
				return nil
			}
			vc.logger.Errorf("loop failed, back to manual mode: %v", err)
			return err
		}
	}
	return nil
}

// WaitForCupAndGo runs one loop cycle: wait for a glass the samples
// agree on, pick it up, pour, put it back, and wait for it to be taken away.
func (vc *VinoCart) WaitForCupAndGo(ctx context.Context) error {
	return vc.loopCycle(ctx, func() bool { return ctx.Err() != nil })
}

func (vc *VinoCart) loopCycle(ctx context.Context, stopRequested func() bool) error {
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
		t, err := vc.LocateCup(ctx, true)
		if err == nil {
			target = t
			break
		}
		// Nothing has moved yet, so camera errors are retried too.
		switch {
		case errors.Is(err, errMultipleCups):
			// Tell the guest on the progress view; keep watching until only
			// one glass is left.
			vc.logger.Infof("loop waiting for a glass: %v", err)
			vc.showSampleError(guestMessageOf(err), vc.pickupProgressTotal())
		case errors.Is(err, errNoObjects), errors.Is(err, errCupUnstable):
			vc.logger.Debugf("loop waiting for a glass: %v", err)
			vc.setStatusIfChanged("looking")
		default:
			vc.logger.Warnf("loop waiting for a glass, camera error: %v", err)
		}
		if err := sleepCtx(ctx, loopPollInterval); err != nil {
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
	absent := 0
	for {
		if stopRequested() {
			return ctx.Err()
		}
		_, err := vc.LocateCup(ctx, false)
		switch {
		case errors.Is(err, errNoObjects):
			absent++
			vc.logger.Infof("no glass seen (%d/%d)", absent, loopRemovalConfirmations)
			if absent >= loopRemovalConfirmations {
				vc.logger.Infof("glass taken away")
				return nil
			}
		case err == nil, errors.Is(err, errCupUnstable), errors.Is(err, errMultipleCups):
			// Still there, or a hand is reaching for it.
			absent = 0
		default:
			// A camera error says nothing either way; keep the count and look again.
			vc.logger.Warnf("waiting for the glass to be taken away, camera error: %v", err)
		}
		if err := sleepCtx(ctx, loopPollInterval); err != nil {
			return err
		}
	}
}
