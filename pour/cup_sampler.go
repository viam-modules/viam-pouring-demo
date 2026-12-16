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
	Center r3.Vector
	// Obj is the agreeing sample nearest Center, with its geometry moved onto
	// Center. It is added to the world state as an obstacle for the approach.
	Obj       *viz.Object
	Consensus cupConsensus
}

// LocateCup samples the SAM3 cup camera pickup_samples times (default 3). If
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
