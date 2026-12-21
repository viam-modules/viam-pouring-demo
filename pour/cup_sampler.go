package pour

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/pointcloud"
	"go.viam.com/rdk/spatialmath"
	viz "go.viam.com/rdk/vision"
)

// errMultipleCups means most samples held two or more glass-sized objects.
// The cart does not guess which to pick: one of them may already be poured.
var errMultipleCups = errors.New("more than one glass in view")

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

// LocateCup samples the SAM3 cup camera pickup_samples times (default 5). If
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
				err = withGuestMessage(
					fmt.Errorf("%w: glass moved %0.1fmm between checks", errCupUnstable, moved),
					"The glass moved between checks. Let it settle.")
			} else {
				vc.logger.Infof("LocateCup confirmed: %0.1fmm between checks", moved)
				t = again
			}
		}
	}
	progress.finish(err)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (vc *VinoCart) locateCup(ctx context.Context, n int, lim cupLimits, progress *sampleProgress) (*cupTarget, error) {
	start := time.Now()
	objs, obs, err := vc.sampleCups(ctx, n, lim, progress)
	if err != nil {
		return nil, err
	}
	res := judgeCupSamples(obs, lim, false)
	vc.logger.Infof("LocateCup batch 1 in %v: %v", time.Since(start), res)

	// Two glasses in view will not settle into one: don't spend a batch on it.
	if res.Verdict == cupNeedMore && !res.multipleGlasses() {
		moreObjs, moreObs, err := vc.sampleCups(ctx, n, lim, progress)
		if err != nil {
			return nil, err
		}
		objs = append(objs, moreObjs...)
		obs = append(obs, moreObs...)
		res = judgeCupSamples(obs, lim, true)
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
		if res.multipleGlasses() {
			return nil, withGuestMessage(fmt.Errorf("%w: %v", errMultipleCups, res), res.guestMessage())
		}
		return nil, withGuestMessage(fmt.Errorf("%w: %v", errCupUnstable, res), res.guestMessage())
	}
}

// sampleCups reads the cup camera n times and judges each sample (see
// observeCup). objs[i] is nil when sample i saw nothing; otherwise it is the
// cloud that sample i's position came from.
func (vc *VinoCart) sampleCups(ctx context.Context, n int, lim cupLimits, progress *sampleProgress) ([]*viz.Object, []cupObservation, error) {
	objs := make([]*viz.Object, 0, n)
	obs := make([]cupObservation, 0, n)
	for i := 0; i < n; i++ {
		if i > 0 {
			if err := sleepCtx(ctx, vc.conf.pickupSampleInterval()); err != nil {
				return nil, nil, err
			}
		}
		objects, err := vc.FindCups(ctx)
		if err != nil {
			return nil, nil, err
		}
		if len(objects) > 1 {
			return nil, nil, fmt.Errorf("too many objects %d", len(objects))
		}
		var o cupObservation
		var obj *viz.Object
		if len(objects) == 1 && objects[0].Size() > 0 {
			o, obj = vc.observeCup(objects[0], lim)
		}
		objs = append(objs, obj)
		obs = append(obs, o)
		// The progress view starts on a sample that could be the glass, not on
		// a hand or two glasses.
		progress.sampled(o.usable(lim))
	}
	return objs, obs, nil
}

// observeCup turns one cup cloud into an observation. The cloud is split by
// footprint (clusterGlasses): with exactly one glass-sized object, that object
// alone is the observation and its points are returned, so stray specks and
// anything standing apart do not move or widen it. With two or more, the
// sample is marked Multiple. With none, the whole cloud is judged as is (it
// will read too wide or too short).
func (vc *VinoCart) observeCup(obj *viz.Object, lim cupLimits) (cupObservation, *viz.Object) {
	pts := make([]r3.Vector, 0, obj.Size())
	obj.Iterate(0, 0, func(p r3.Vector, _ pointcloud.Data) bool {
		pts = append(pts, p)
		return true
	})
	glasses, counted := clusterGlasses(pts, lim, vc.conf.cupWidth())

	md := obj.MetaData()
	whole := cupObservation{
		Detected: true,
		Center:   md.Center(),
		// Same width and height as AnalyzeObject.
		Width:  ((md.MaxX - md.MinX) + (md.MaxY - md.MinY)) / 2,
		Height: md.MaxZ - md.MinZ,
	}

	switch len(glasses) {
	case 0:
		vc.logger.Infof("cup sample: %d objects, none glass-sized; whole cloud %0.0fx%0.0fmm at (%0.1f, %0.1f)",
			counted, whole.Width, whole.Height, whole.Center.X, whole.Center.Y)
		return whole, obj
	case 1:
		g := glasses[0]
		vc.logger.Infof("cup sample: %d objects, 1 glass %0.0fx%0.0fmm at (%0.1f, %0.1f) (%d of %d points)",
			counted, g.Width, g.Height, g.Center.X, g.Center.Y, len(g.Points), len(pts))
		if len(g.Points) == len(pts) {
			return cupObservation{Detected: true, Center: g.Center, Width: g.Width, Height: g.Height}, obj
		}
		pc := pointcloud.NewBasicEmpty()
		for _, i := range g.Points {
			if err := pc.Set(pts[i], nil); err != nil {
				vc.logger.Warnf("cup sample: keeping whole cloud: %v", err)
				return whole, obj
			}
		}
		return cupObservation{Detected: true, Center: g.Center, Width: g.Width, Height: g.Height},
			&viz.Object{PointCloud: pc}
	default:
		vc.logger.Infof("cup sample: %d glasses in view, at (%0.1f, %0.1f) and (%0.1f, %0.1f)",
			len(glasses), glasses[0].Center.X, glasses[0].Center.Y, glasses[1].Center.X, glasses[1].Center.Y)
		g := glasses[0]
		return cupObservation{Detected: true, Multiple: true, Center: g.Center, Width: g.Width, Height: g.Height}, obj
	}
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

// sampled records one sample. Progress starts at the first sample that could
// be the glass (see cupObservation.usable).
func (p *sampleProgress) sampled(usable bool) {
	if p == nil {
		return
	}
	p.taken++
	if !p.active && !usable {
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

// finish ends progress reporting for one LocateCup. On success the caller
// moves on to "picking". If the glass is gone, the status goes back to
// "looking". Any other failure after progress started keeps the progress view
// up, rolled back to 0, with a message for the guest; the next attempt clears
// it when it starts.
func (p *sampleProgress) finish(err error) {
	if p == nil || err == nil {
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	if !p.active {
		return
	}
	if errors.Is(err, errNoObjects) {
		p.vc.setStatus("looking")
		return
	}
	p.vc.showSampleError(guestMessageOf(err), p.perPhase*p.phases)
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
