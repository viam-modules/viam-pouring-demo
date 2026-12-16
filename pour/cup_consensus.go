package pour

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/golang/geo/r3"
)

// Cup-pickup sampling defaults. The SAM3 merged-cup cloud jitters from frame to
// frame (segmentation edges, depth noise, a hand still in view while the glass
// is placed), so the pickup point comes from several samples, not one.
const (
	defaultPickupSamples          = 3
	defaultPickupMaxDeviationMM   = 10.0
	defaultPickupSampleIntervalMS = 100

	// pickupMinInlierFraction is the share of all samples (empty ones included)
	// that must agree on the cup position after the extra batch.
	pickupMinInlierFraction = 0.7

	// defaultPickupMaxWidthFactor times cup_width is the widest cloud still
	// taken as a glass alone. A glass sitting still measures up to ~1.3x
	// cup_width (partial, noisy cloud); a hand placing it, or the RealSense
	// depth still settling just after it is set down, gives 1.6-2.2x.
	defaultPickupMaxWidthFactor = 1.5
)

// cupObservation is one sample of the cup camera: whether a cup cloud came
// back, and if so the center of its bounding box in the world frame (mm) and
// its width (mean of the X and Y extents, mm).
type cupObservation struct {
	Detected bool
	Center   r3.Vector
	Width    float64
}

type cupVerdict int

const (
	// cupStable: the samples agree; Center is safe to pick from.
	cupStable cupVerdict = iota
	// cupNeedMore: the first batch disagreed; take another batch.
	cupNeedMore
	// cupAbsent: most samples saw no cup.
	cupAbsent
	// cupUnstable: even with the extra batch the samples do not agree.
	cupUnstable
)

func (v cupVerdict) String() string {
	switch v {
	case cupStable:
		return "stable"
	case cupNeedMore:
		return "need-more"
	case cupAbsent:
		return "absent"
	case cupUnstable:
		return "unstable"
	default:
		return fmt.Sprintf("cupVerdict(%d)", int(v))
	}
}

// cupConsensus summarizes a set of cup observations.
type cupConsensus struct {
	Verdict cupVerdict

	// Center is the per-axis median of the inlier centers. Only X and Y drive
	// the pickup; Z is replaced by the configured cup height.
	Center r3.Vector

	Total    int
	Detected int
	// Oversized counts detected samples wider than MaxWidth: something is
	// there, but not a glass on its own (a hand, or a cloud still settling).
	// They are never inliers, and they don't count as empty either.
	Oversized int
	// Inliers indexes the observations within MaxDeviation (XY) of Center.
	Inliers []int

	// Spread is the largest XY distance of any detected sample from the median
	// of all detected samples, before outliers are dropped.
	Spread float64
	// InlierSpread is the largest XY distance of an inlier from Center.
	InlierSpread float64

	MaxDeviation float64
	MaxWidth     float64
}

func (c cupConsensus) String() string {
	return fmt.Sprintf("%v: center=(%0.1f, %0.1f, %0.1f) detected=%d/%d oversized=%d inliers=%d spread=%0.1fmm inlier_spread=%0.1fmm max_dev=%0.1fmm max_width=%0.1fmm",
		c.Verdict, c.Center.X, c.Center.Y, c.Center.Z, c.Detected, c.Total, c.Oversized, len(c.Inliers),
		c.Spread, c.InlierSpread, c.MaxDeviation, c.MaxWidth)
}

// judgeCupSamples decides whether a set of cup observations is good enough to
// pick from.
//
// With final=false (the first batch) every sample must see the cup and every
// sample must be within maxDeviation of the median in XY; otherwise the caller
// should take another batch (cupNeedMore). With final=true (first and extra
// batch together) outliers are dropped, and the inliers must make up at least
// pickupMinInlierFraction of all samples. In both cases, if half or more of the
// samples are empty the cup is reported absent.
//
// A sample wider than maxWidth (when maxWidth > 0) is something that is not a
// glass alone. It still counts as detected, so it never makes the cup look
// absent (a hand reaching for a poured glass must not read as "taken away"),
// but it is never used for the position.
func judgeCupSamples(obs []cupObservation, maxDeviation, maxWidth float64, final bool) cupConsensus {
	res := cupConsensus{Total: len(obs), MaxDeviation: maxDeviation, MaxWidth: maxWidth}

	usable := make([]int, 0, len(obs))
	for i, o := range obs {
		if !o.Detected {
			continue
		}
		res.Detected++
		if maxWidth > 0 && o.Width > maxWidth {
			res.Oversized++
			continue
		}
		usable = append(usable, i)
	}

	if len(obs) == 0 || res.Detected*2 <= res.Total {
		res.Verdict = cupAbsent
		return res
	}
	if len(usable) == 0 {
		if final {
			res.Verdict = cupUnstable
		} else {
			res.Verdict = cupNeedMore
		}
		return res
	}

	median := medianCenter(obs, usable)
	res.Spread = maxXYDistance(obs, usable, median)

	inliers := withinXY(obs, usable, median, maxDeviation)
	// Re-center on the inliers alone so a far outlier cannot drag the median,
	// then re-select against the new center.
	if len(inliers) > 0 {
		median = medianCenter(obs, inliers)
		inliers = withinXY(obs, usable, median, maxDeviation)
	}
	res.Inliers = inliers
	if len(inliers) > 0 {
		res.Center = medianCenter(obs, inliers)
		res.InlierSpread = maxXYDistance(obs, inliers, res.Center)
	}

	allAgree := res.Detected == res.Total &&
		len(inliers) == res.Total &&
		res.InlierSpread <= maxDeviation

	switch {
	case allAgree:
		res.Verdict = cupStable
	case !final:
		res.Verdict = cupNeedMore
	case float64(len(inliers)) >= math.Ceil(pickupMinInlierFraction*float64(res.Total)) &&
		res.InlierSpread <= maxDeviation:
		res.Verdict = cupStable
	default:
		res.Verdict = cupUnstable
	}
	return res
}

func xyDistance(a, b r3.Vector) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}

func withinXY(obs []cupObservation, idxs []int, center r3.Vector, maxDeviation float64) []int {
	out := []int{}
	for _, i := range idxs {
		if xyDistance(obs[i].Center, center) <= maxDeviation {
			out = append(out, i)
		}
	}
	return out
}

func maxXYDistance(obs []cupObservation, idxs []int, center r3.Vector) float64 {
	m := 0.0
	for _, i := range idxs {
		m = math.Max(m, xyDistance(obs[i].Center, center))
	}
	return m
}

// medianCenter returns the per-axis median of the centers at idxs.
func medianCenter(obs []cupObservation, idxs []int) r3.Vector {
	xs := make([]float64, 0, len(idxs))
	ys := make([]float64, 0, len(idxs))
	zs := make([]float64, 0, len(idxs))
	for _, i := range idxs {
		xs = append(xs, obs[i].Center.X)
		ys = append(ys, obs[i].Center.Y)
		zs = append(zs, obs[i].Center.Z)
	}
	return r3.Vector{X: median(xs), Y: median(ys), Z: median(zs)}
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// isNoCupError reports whether err is the SAM3 merged-cup camera saying it
// found no cup. When a segmenter finds nothing the camera returns an error
// ("vision service ...: got 0 matching object(s), need at least 1") instead of
// an empty cloud; it crosses a module boundary as a plain RPC error, so the
// message is all there is to match on.
func isNoCupError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "got 0 matching object")
}
