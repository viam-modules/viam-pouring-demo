package pour

import (
	"errors"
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
	defaultPickupSamples          = 5
	defaultPickupMaxDeviationMM   = 10.0
	defaultPickupSampleIntervalMS = 100

	// pickupMinInlierFraction is the share of all samples (empty ones included)
	// that must agree on the cup position after the extra batch.
	pickupMinInlierFraction = 0.7

	// defaultPickupMaxWidthFactor times cup_width is the widest cloud still
	// taken as a glass alone. Measured with an 80mm cup_width: a glass sitting
	// still reads 82-131mm wide (vino1 and vino2), a hand placing it or the
	// depth still settling just after it is set down reads 136-174mm.
	defaultPickupMaxWidthFactor = 1.65

	// defaultPickupMinHeightFactor times cup_height is the shortest cloud still
	// taken as the whole glass. A glass sitting still reads 118-154mm tall with
	// a 109mm cup_height; clouds of 57-77mm are part of it (occluded, or seen
	// by one camera only), and their bounding-box center is off.
	defaultPickupMinHeightFactor = 0.75

	// defaultPickupMaxShapeDeviationMM is how far an agreeing sample's height
	// and width may each be from the agreeing samples' medians. A glass sitting
	// still varies by about +-12mm in width and +-5mm in height.
	defaultPickupMaxShapeDeviationMM = 20.0
)

// cupLimits are the checks a sample must pass to count toward the pickup
// point. A zero MaxWidth, MinHeight or MaxShapeDeviation turns that check off.
type cupLimits struct {
	// MaxDeviation: XY distance (mm) from the median position.
	MaxDeviation float64
	// MaxWidth: widest cloud taken as a glass alone (mm).
	MaxWidth float64
	// MinHeight: shortest cloud taken as the whole glass (mm).
	MinHeight float64
	// MaxShapeDeviation: height and width distance (mm) from the agreeing
	// samples' medians.
	MaxShapeDeviation float64
}

// cupObservation is one sample of the cup camera: whether a cup cloud came
// back, and if so the center of its bounding box in the world frame (mm), its
// width (mean of the X and Y extents, mm) and its height (Z extent, mm).
//
// Multiple marks a sample whose cloud held two or more glass-sized objects
// (see clusterGlasses). It counts as detected but is never used.
type cupObservation struct {
	Detected bool
	Multiple bool
	Center   r3.Vector
	Width    float64
	Height   float64
}

// usable reports whether o could be the glass on its own: detected, one
// glass-sized object, not too wide, not too short.
func (o cupObservation) usable(lim cupLimits) bool {
	switch {
	case !o.Detected, o.Multiple:
		return false
	case lim.MaxWidth > 0 && o.Width > lim.MaxWidth:
		return false
	case lim.MinHeight > 0 && o.Height < lim.MinHeight:
		return false
	}
	return true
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
	// Partial counts detected samples shorter than MinHeight: part of a glass.
	// Neither is ever an inlier, and neither counts as empty.
	Oversized int
	Partial   int
	// Multiple counts samples holding two or more glass-sized objects.
	Multiple int
	// Misshapen counts samples at the agreed position whose height or width
	// is off from the others by more than MaxShapeDeviation.
	Misshapen int
	// Inliers indexes the observations within MaxDeviation (XY) of Center.
	Inliers []int

	// Spread is the largest XY distance of any detected sample from the median
	// of all detected samples, before outliers are dropped.
	Spread float64
	// InlierSpread is the largest XY distance of an inlier from Center.
	InlierSpread float64

	// Height and Width are the medians of the inliers (mm).
	Height float64
	Width  float64

	Limits cupLimits
}

func (c cupConsensus) String() string {
	return fmt.Sprintf("%v: center=(%0.1f, %0.1f, %0.1f) size=%0.0fx%0.0fmm detected=%d/%d multiple=%d oversized=%d partial=%d misshapen=%d inliers=%d spread=%0.1fmm inlier_spread=%0.1fmm",
		c.Verdict, c.Center.X, c.Center.Y, c.Center.Z, c.Width, c.Height, c.Detected, c.Total,
		c.Multiple, c.Oversized, c.Partial, c.Misshapen, len(c.Inliers), c.Spread, c.InlierSpread)
}

// multipleGlasses reports whether most detected samples held two or more
// glasses: the cart must not guess which one to pick (one may be full).
func (c cupConsensus) multipleGlasses() bool {
	return c.Detected > 0 && c.Multiple*2 > c.Detected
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
// A sample wider than MaxWidth (something besides the glass) or shorter than
// MinHeight (part of the glass) still counts as detected, so it never makes
// the cup look absent (a hand reaching for a poured glass must not read as
// "taken away"), but it is never used for the position. Samples at the agreed
// position must also agree on height and width (MaxShapeDeviation): matching
// positions alone let partial clouds through, and a partial cloud's center is
// off.
func judgeCupSamples(obs []cupObservation, lim cupLimits, final bool) cupConsensus {
	res := cupConsensus{Total: len(obs), Limits: lim}
	maxDeviation := lim.MaxDeviation

	usable := make([]int, 0, len(obs))
	for i, o := range obs {
		if !o.Detected {
			continue
		}
		res.Detected++
		switch {
		case o.Multiple:
			res.Multiple++
		case lim.MaxWidth > 0 && o.Width > lim.MaxWidth:
			res.Oversized++
		case lim.MinHeight > 0 && o.Height < lim.MinHeight:
			res.Partial++
		default:
			usable = append(usable, i)
		}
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
	if lim.MaxShapeDeviation > 0 && len(inliers) > 0 {
		shaped := sameShape(obs, inliers, lim.MaxShapeDeviation)
		res.Misshapen = len(inliers) - len(shaped)
		inliers = shaped
	}
	res.Inliers = inliers
	if len(inliers) > 0 {
		res.Center = medianCenter(obs, inliers)
		res.InlierSpread = maxXYDistance(obs, inliers, res.Center)
		res.Height, res.Width = medianShape(obs, inliers)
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

// sameShape keeps the samples whose height and width are each within maxDev
// of the medians of idxs.
func sameShape(obs []cupObservation, idxs []int, maxDev float64) []int {
	h, w := medianShape(obs, idxs)
	out := []int{}
	for _, i := range idxs {
		if math.Abs(obs[i].Height-h) <= maxDev && math.Abs(obs[i].Width-w) <= maxDev {
			out = append(out, i)
		}
	}
	return out
}

// medianShape returns the median height and width of the samples at idxs.
func medianShape(obs []cupObservation, idxs []int) (height, width float64) {
	hs := make([]float64, 0, len(idxs))
	ws := make([]float64, 0, len(idxs))
	for _, i := range idxs {
		hs = append(hs, obs[i].Height)
		ws = append(ws, obs[i].Width)
	}
	return median(hs), median(ws)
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

// guestMessage says, for the kiosk, why a set of samples gave no pickup
// point: short, plain, and something the guest can act on.
func (c cupConsensus) guestMessage() string {
	switch {
	case c.multipleGlasses():
		return "Two glasses in view. Remove one to continue."
	case c.Detected > 0 && c.Oversized*2 > c.Detected:
		return "Something besides the glass is in view. Keep hands clear of it."
	case c.Detected > 0 && c.Partial*2 > c.Detected:
		return "Only part of the glass is visible. Set it in the middle of the white area."
	default:
		return "The readings didn't agree. Keep the glass still."
	}
}

// guestError carries a message for the kiosk along with the error.
type guestError struct {
	err   error
	guest string
}

func (e *guestError) Error() string { return e.err.Error() }
func (e *guestError) Unwrap() error { return e.err }

// withGuestMessage attaches a kiosk message to err.
func withGuestMessage(err error, guest string) error {
	return &guestError{err: err, guest: guest}
}

// guestMessageOf returns the kiosk message attached to err, or a general one.
func guestMessageOf(err error) string {
	var g *guestError
	if errors.As(err, &g) {
		return g.guest
	}
	return "Something went wrong measuring the glass."
}
