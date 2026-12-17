package pour

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/spatialmath"
	viz "go.viam.com/rdk/vision"
)

// errCupUnstable means the cup camera saw a glass but the samples did not agree
// on where it is, even after the extra batch (for example the glass was still
// being placed, or a hand was merged into the cloud).
var errCupUnstable = errors.New("cup position unstable")

// cupTarget is where to pick the cup up, built from several samples.
type cupTarget struct {
	// Center is the median of the agreeing samples (world frame, mm).
	Center    r3.Vector
	Consensus cupConsensus
}

// LocateCup samples the SAM3 cup camera pickup_samples times (default 3). If
// the samples disagree by more than pickup_max_deviation_mm, it takes the same
// number again and keeps only the samples that agree. It returns errNoObjects
// when most samples see no cup and errCupUnstable when the samples still do not
// agree.
//
// showProgress marks the pickup path. Then:
//   - Unless pickup_no_confirm is set, once the samples agree one more batch
//     must find the glass within pickup_max_deviation_mm of the same place,
//     and its position is used. This catches a glass that was just set down
//     and whose cloud is still settling (or a hand still at it).
//   - The first sample that sees something switches the status to "sampling"
//     and the status reports how many samples are done, for the UI's progress
//     view. If no pickup point comes out of it, the status goes back to
//     "looking".
//
// The loop's wait for the glass to be taken away does neither.
func (vc *VinoCart) LocateCup(ctx context.Context, showProgress bool) (*cupTarget, error) {
	n := vc.conf.pickupSamples()
	lim := vc.conf.pickupLimits()
	confirm := showProgress && !vc.conf.PickupNoConfirm

	var progress *sampleProgress
	if showProgress {
		phases := 1
		if confirm {
			phases = 2
		}
		progress = &sampleProgress{vc: vc, perPhase: n, phases: phases}
	}

	t, err := vc.locateCup(ctx, n, lim, progress)
	if err == nil && confirm {
		progress.nextPhase()
		var again *cupTarget
		again, err = vc.locateCup(ctx, n, lim, progress)
		if err == nil {
			moved := xyDistance(t.Center, again.Center)
			if moved > lim.MaxDeviation {
				err = fmt.Errorf("%w: glass moved %0.1fmm between checks", errCupUnstable, moved)
			} else {
				vc.logger.Infof("LocateCup confirmed: %0.1fmm between checks", moved)
				t = again
			}
		}
	}
	progress.finish(err == nil)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (vc *VinoCart) locateCup(ctx context.Context, n int, lim cupLimits, progress *sampleProgress) (*cupTarget, error) {
	start := time.Now()
	objs, err := vc.sampleCups(ctx, n, progress)
	if err != nil {
		return nil, err
	}
	res := judgeCupSamples(cupObservations(objs), lim, false)
	vc.logger.Infof("LocateCup batch 1 in %v: %v", time.Since(start), res)

	if res.Verdict == cupNeedMore {
		more, err := vc.sampleCups(ctx, n, progress)
		if err != nil {
			return nil, err
		}
		objs = append(objs, more...)
		res = judgeCupSamples(cupObservations(objs), lim, true)
		vc.logger.Infof("LocateCup batch 2 in %v: %v", time.Since(start), res)
	}

	switch res.Verdict {
	case cupStable:
		if progress != nil {
			// Pickup path: keep the agreeing samples' clouds for the UI.
			vc.storePickupCloud(objs, res)
		}
		return &cupTarget{Center: res.Center, Consensus: res}, nil
	case cupAbsent:
		return nil, errNoObjects
	default:
		return nil, fmt.Errorf("%w: %v", errCupUnstable, res)
	}
}

// sampleCups reads the cup camera n times. An entry is nil when that sample saw
// no cup.
func (vc *VinoCart) sampleCups(ctx context.Context, n int, progress *sampleProgress) ([]*viz.Object, error) {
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
		last := out[len(out)-1]
		progress.sampled(last != nil && last.Size() > 0)
	}
	return out, nil
}

// sampleProgress reports pickup sampling to the status for the UI. A nil
// *sampleProgress reports nothing. Progress runs in phases of one batch each
// (finding the glass, then confirming it); within a phase it counts samples
// taken, capped at one batch, so an extra batch holds the phase at full.
type sampleProgress struct {
	vc       *VinoCart
	perPhase int // samples in one batch
	phases   int
	phase    int // current phase, from 0
	taken    int // samples taken in this phase
	active   bool
}

func (p *sampleProgress) nextPhase() {
	if p == nil {
		return
	}
	p.phase++
	p.taken = 0
}

// sampled records one sample. Progress starts at the first sample that sees
// something.
func (p *sampleProgress) sampled(detected bool) {
	if p == nil {
		return
	}
	p.taken++
	if !p.active && !detected {
		return
	}
	inPhase := p.taken
	if inPhase > p.perPhase {
		inPhase = p.perPhase
	}
	total := p.perPhase * p.phases
	done := p.phase*p.perPhase + inPhase
	if done > total {
		done = total
	}
	p.vc.setSampleProgress(done, total)
	if !p.active {
		p.active = true
		p.vc.setStatus("sampling")
	}
}

// finish puts the status back to "looking" when sampling showed progress but
// gave no pickup point. On success the caller moves on to "picking".
func (p *sampleProgress) finish(found bool) {
	if p == nil || !p.active || found {
		return
	}
	p.vc.setSampleProgress(0, 0)
	p.vc.setStatus("looking")
}

func cupObservations(objs []*viz.Object) []cupObservation {
	obs := make([]cupObservation, len(objs))
	for i, o := range objs {
		if o == nil || o.Size() == 0 {
			continue
		}
		md := o.MetaData()
		obs[i] = cupObservation{
			Detected: true,
			Center:   md.Center(),
			// Same width and height as AnalyzeObject.
			Width:  ((md.MaxX - md.MinX) + (md.MaxY - md.MinY)) / 2,
			Height: md.MaxZ - md.MinZ,
		}
	}
	return obs
}

// cupObstacle is the box the arm must not hit while approaching the cup: the
// configured glass (cup_width x cup_width x cup_height) standing on the table
// (z=0) at center. It is sized from the config, not from a camera cloud, so a
// sample that caught a hand or a still-settling cloud cannot inflate it until
// every grasp pose collides.
func (vc *VinoCart) cupObstacle(center r3.Vector) (spatialmath.Geometry, error) {
	w := vc.conf.cupWidth()
	h := vc.conf.CupHeight
	return spatialmath.NewBox(
		spatialmath.NewPoseFromPoint(r3.Vector{X: center.X, Y: center.Y, Z: h / 2}),
		r3.Vector{X: w, Y: w, Z: h},
		"cup",
	)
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
