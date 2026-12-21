package pour

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/golang/geo/r3"
)

func seen(x, y float64) cupObservation {
	return cupObservation{Detected: true, Center: r3.Vector{X: x, Y: y, Z: 50}, Width: 85, Height: 125}
}

func missed() cupObservation {
	return cupObservation{}
}

// testLimits are the defaults for an 80mm x 109mm cup.
var testLimits = cupLimits{MaxDeviation: 10, MaxWidth: 132, MinHeight: 82, MaxShapeDeviation: 20}

// sized is a sample with a measured height and width (mm).
func sized(x, y, h, w float64) cupObservation {
	return cupObservation{Detected: true, Center: r3.Vector{X: x, Y: y, Z: 50}, Width: w, Height: h}
}

func near(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestJudgeCupSamplesFirstBatchStable(t *testing.T) {
	obs := []cupObservation{seen(500, 100), seen(502, 101), seen(499, 98), seen(501, 103), seen(503, 99)}
	res := judgeCupSamples(obs, testLimits, false)
	if res.Verdict != cupStable {
		t.Fatalf("verdict = %v, want stable (%v)", res.Verdict, res)
	}
	if !near(res.Center.X, 501) || !near(res.Center.Y, 100) {
		t.Fatalf("center = %v, want median (501, 100)", res.Center)
	}
	if len(res.Inliers) != 5 {
		t.Fatalf("inliers = %d, want 5", len(res.Inliers))
	}
}

func TestJudgeCupSamplesFirstBatchOutlierNeedsMore(t *testing.T) {
	// One sample 40mm off (e.g. a hand merged into the cloud).
	obs := []cupObservation{seen(500, 100), seen(502, 101), seen(540, 100), seen(501, 99), seen(500, 102)}
	res := judgeCupSamples(obs, testLimits, false)
	if res.Verdict != cupNeedMore {
		t.Fatalf("verdict = %v, want need-more (%v)", res.Verdict, res)
	}
	if res.Spread < 30 {
		t.Fatalf("spread = %v, want the 40mm outlier reflected", res.Spread)
	}
}

func TestJudgeCupSamplesFirstBatchMissingFrameNeedsMore(t *testing.T) {
	obs := []cupObservation{seen(500, 100), missed(), seen(501, 100), seen(500, 101), seen(499, 100)}
	res := judgeCupSamples(obs, testLimits, false)
	if res.Verdict != cupNeedMore {
		t.Fatalf("verdict = %v, want need-more (%v)", res.Verdict, res)
	}
}

func TestJudgeCupSamplesAbsent(t *testing.T) {
	obs := []cupObservation{missed(), seen(500, 100), missed(), missed(), seen(500, 100)}
	for _, final := range []bool{false, true} {
		res := judgeCupSamples(obs, testLimits, final)
		if res.Verdict != cupAbsent {
			t.Fatalf("final=%v verdict = %v, want absent", final, res.Verdict)
		}
	}
	if res := judgeCupSamples(nil, testLimits, true); res.Verdict != cupAbsent {
		t.Fatalf("no samples: verdict = %v, want absent", res.Verdict)
	}
}

func TestJudgeCupSamplesFinalDropsOutliers(t *testing.T) {
	obs := []cupObservation{
		seen(500, 100), seen(502, 101), seen(540, 100), seen(501, 99), seen(500, 102),
		seen(499, 100), missed(), seen(501, 101), seen(460, 130), seen(500, 100),
	}
	res := judgeCupSamples(obs, testLimits, true)
	if res.Verdict != cupStable {
		t.Fatalf("verdict = %v, want stable (%v)", res.Verdict, res)
	}
	if len(res.Inliers) != 7 {
		t.Fatalf("inliers = %d, want 7", len(res.Inliers))
	}
	// The outliers must not pull the estimate.
	if xyDistance(res.Center, r3.Vector{X: 500, Y: 100}) > 1.5 {
		t.Fatalf("center = %v, want about (500, 100)", res.Center)
	}
}

func TestJudgeCupSamplesFinalUnstable(t *testing.T) {
	// The glass is still moving: positions drift steadily across 60mm.
	obs := []cupObservation{}
	for i := 0; i < 10; i++ {
		obs = append(obs, seen(500+float64(i)*6, 100))
	}
	res := judgeCupSamples(obs, testLimits, true)
	if res.Verdict != cupUnstable {
		t.Fatalf("verdict = %v, want unstable (%v)", res.Verdict, res)
	}
}

func TestJudgeCupSamplesFinalTooFewInliers(t *testing.T) {
	// 6 of 10 agree: below the 70% bar.
	obs := []cupObservation{
		seen(500, 100), seen(500, 100), seen(501, 100), seen(500, 101), seen(499, 100), seen(500, 99),
		seen(560, 100), seen(440, 100), seen(500, 160), missed(),
	}
	res := judgeCupSamples(obs, testLimits, true)
	if res.Verdict != cupUnstable {
		t.Fatalf("verdict = %v, want unstable (%v)", res.Verdict, res)
	}
}

func TestMedian(t *testing.T) {
	if got := median([]float64{3, 1, 2}); !near(got, 2) {
		t.Fatalf("odd median = %v", got)
	}
	if got := median([]float64{4, 1, 3, 2}); !near(got, 2.5) {
		t.Fatalf("even median = %v", got)
	}
	if got := median(nil); got != 0 {
		t.Fatalf("empty median = %v", got)
	}
}

func TestJudgeCupSamplesThreeSampleBatches(t *testing.T) {
	// Three-sample batches (pickup_samples: 3).
	stable := []cupObservation{seen(500, 100), seen(503, 101), seen(499, 98)}
	if res := judgeCupSamples(stable, testLimits, false); res.Verdict != cupStable {
		t.Fatalf("3 agreeing: verdict = %v, want stable (%v)", res.Verdict, res)
	}

	if res := judgeCupSamples([]cupObservation{seen(500, 100), missed(), missed()}, testLimits, false); res.Verdict != cupAbsent {
		t.Fatalf("1 of 3 seen: verdict = %v, want absent", res.Verdict)
	}

	// One outlier in the first 3 means 3 more; 5 of 6 agreeing is enough.
	obs := []cupObservation{seen(500, 100), seen(540, 100), seen(501, 99)}
	if res := judgeCupSamples(obs, testLimits, false); res.Verdict != cupNeedMore {
		t.Fatalf("outlier: verdict = %v, want need-more (%v)", res.Verdict, res)
	}
	obs = append(obs, seen(500, 101), seen(499, 100), seen(502, 100))
	if res := judgeCupSamples(obs, testLimits, true); res.Verdict != cupStable {
		t.Fatalf("5 of 6: verdict = %v, want stable (%v)", res.Verdict, res)
	}

	// Only 4 of 6 agree: below 70%.
	obs = []cupObservation{seen(500, 100), seen(540, 100), seen(501, 99), seen(460, 100), seen(499, 100), seen(500, 101)}
	if res := judgeCupSamples(obs, testLimits, true); res.Verdict != cupUnstable {
		t.Fatalf("4 of 6: verdict = %v, want unstable (%v)", res.Verdict, res)
	}
}

func TestIsNoCupError(t *testing.T) {
	if isNoCupError(nil) {
		t.Fatal("nil is not a no-cup error")
	}
	segErr := errors.New("rpc error: code = Unknown desc = vision service rdk:service:vision/sam3-segmenter-left: got 0 matching object(s), need at least 1")
	if !isNoCupError(segErr) {
		t.Fatal("segmenter 'got 0 matching object(s)' should mean no cup")
	}
	if isNoCupError(errors.New("rpc error: code = Unavailable desc = connection refused")) {
		t.Fatal("a connection error is not a no-cup error")
	}
}

func wide(x, y float64) cupObservation {
	return cupObservation{Detected: true, Center: r3.Vector{X: x, Y: y, Z: 50}, Width: 160, Height: 125}
}

func TestJudgeCupSamplesOversized(t *testing.T) {
	// A hand in the cloud: right place, far too wide. Never stable.
	obs := []cupObservation{seen(500, 100), wide(502, 100), seen(501, 99)}
	res := judgeCupSamples(obs, testLimits, false)
	if res.Verdict != cupNeedMore || res.Oversized != 1 {
		t.Fatalf("1 oversized of 3: verdict = %v oversized = %d, want need-more 1 (%v)", res.Verdict, res.Oversized, res)
	}
	obs = append(obs, wide(500, 101), wide(499, 100), seen(500, 100))
	if res := judgeCupSamples(obs, testLimits, true); res.Verdict != cupUnstable {
		t.Fatalf("3 oversized of 6: verdict = %v, want unstable (%v)", res.Verdict, res)
	}

	// Everything oversized is still "something is there", not absent.
	all := []cupObservation{wide(500, 100), wide(500, 100), wide(500, 100)}
	if res := judgeCupSamples(all, testLimits, false); res.Verdict != cupNeedMore {
		t.Fatalf("all oversized, first batch: verdict = %v, want need-more", res.Verdict)
	}
	if res := judgeCupSamples(append(all, all...), testLimits, true); res.Verdict != cupUnstable {
		t.Fatalf("all oversized, final: verdict = %v, want unstable", res.Verdict)
	}

	// maxWidth <= 0 turns the check off.
	if res := judgeCupSamples(all, cupLimits{MaxDeviation: 10}, false); res.Verdict != cupStable {
		t.Fatalf("width check off: verdict = %v, want stable", res.Verdict)
	}
}

// The rest replay sample sizes logged on vino2 on 2026-12-17. The logs give
// each sample's height and width; positions are made up within the reported
// spread.

func TestJudgeCupSamplesVino2FailedPickup(t *testing.T) {
	// 17:15:31-33: the glass had just been set down. Two clouds were the
	// bottom half of it, one was glass and more. Positions agreed within
	// 8.8mm, so this batch was picked from and the gripper missed.
	obs := []cupObservation{sized(334, 309, 57.6, 104.8), sized(336, 311, 61.0, 103.6), sized(331, 305, 140.3, 119.2)}
	res := judgeCupSamples(obs, testLimits, false)
	if res.Verdict == cupStable {
		t.Fatalf("partial clouds must not be picked from: %v", res)
	}
	if res.Partial != 2 {
		t.Fatalf("partial = %d, want 2 (%v)", res.Partial, res)
	}
}

func TestJudgeCupSamplesVino2StillGlass(t *testing.T) {
	// 16:43:21-35: a poured glass standing still. Widths 106-131mm were above
	// the old 120mm limit, so this read as "oversized" and never stable.
	obs := []cupObservation{
		sized(387, 295, 125.6, 122.9), sized(386, 295, 122.8, 118.2), sized(387, 294, 122.2, 108.9),
	}
	if res := judgeCupSamples(obs, testLimits, false); res.Verdict != cupStable {
		t.Fatalf("still glass: verdict = %v, want stable (%v)", res.Verdict, res)
	}
	obs = []cupObservation{
		sized(387, 295, 129.5, 131.2), sized(386, 295, 131.8, 130.0), sized(387, 294, 124.3, 125.0),
	}
	if res := judgeCupSamples(obs, testLimits, false); res.Verdict != cupStable {
		t.Fatalf("still glass, widest: verdict = %v, want stable (%v)", res.Verdict, res)
	}
}

func TestJudgeCupSamplesVino2MixedShapes(t *testing.T) {
	// 17:13: clouds flip between part of the glass (~74x85), glass plus
	// something (~140x137) and glass-like (~120x100). Only about a third look
	// like the glass, so it must not be picked from.
	obs := []cupObservation{
		sized(333, 304, 74.0, 85.9), sized(333, 304, 142.1, 138.1), sized(334, 304, 125.6, 105.9),
		sized(332, 305, 138.5, 160.6), sized(333, 304, 121.5, 110.5), sized(333, 304, 74.2, 85.6),
	}
	res := judgeCupSamples(obs, testLimits, true)
	if res.Verdict != cupUnstable {
		t.Fatalf("mixed shapes: verdict = %v, want unstable (%v)", res.Verdict, res)
	}
}

func TestJudgeCupSamplesShapeMustAgree(t *testing.T) {
	// Same place, but one sample is much shorter (still above MinHeight):
	// not the same glass outline, so take another batch.
	obs := []cupObservation{sized(500, 100, 125, 95), sized(501, 100, 124, 97), sized(500, 101, 90, 96)}
	res := judgeCupSamples(obs, testLimits, false)
	if res.Verdict != cupNeedMore || res.Misshapen != 1 {
		t.Fatalf("verdict = %v misshapen = %d, want need-more 1 (%v)", res.Verdict, res.Misshapen, res)
	}
	if !near(res.Height, 124.5) {
		t.Fatalf("median height = %v, want 124.5", res.Height)
	}
}

func TestJudgeCupSamplesMultipleGlasses(t *testing.T) {
	two := cupObservation{Detected: true, Multiple: true, Center: r3.Vector{X: 300, Y: 290}, Width: 85, Height: 125}
	obs := []cupObservation{two, two, seen(300, 290), two, two, two}
	res := judgeCupSamples(obs, testLimits, true)
	if res.Verdict == cupStable || !res.multipleGlasses() || res.Multiple != 5 {
		t.Fatalf("two glasses: verdict = %v multiple = %d, want not stable, multiple (%v)", res.Verdict, res.Multiple, res)
	}
	if seen(1, 1).usable(testLimits) != true || two.usable(testLimits) {
		t.Fatal("usable: a single glass is, two glasses are not")
	}
}

func TestJudgeCupSamplesFiveSampleBatches(t *testing.T) {
	// Default batch size is 5: one outlier means 5 more; 7 of 10 agreeing is
	// enough, 6 of 10 is not.
	obs := []cupObservation{seen(500, 100), seen(501, 100), seen(540, 100), seen(500, 101), seen(499, 100)}
	if res := judgeCupSamples(obs, testLimits, false); res.Verdict != cupNeedMore {
		t.Fatalf("outlier: verdict = %v, want need-more (%v)", res.Verdict, res)
	}
	seven := append(append([]cupObservation{}, obs...), seen(500, 100), seen(501, 99), seen(460, 100), seen(500, 160), seen(500, 100))
	if res := judgeCupSamples(seven, testLimits, true); res.Verdict != cupStable || len(res.Inliers) != 7 {
		t.Fatalf("7 of 10: verdict = %v inliers = %d, want stable 7 (%v)", res.Verdict, len(res.Inliers), res)
	}
	six := append(append([]cupObservation{}, obs...), seen(500, 100), seen(560, 99), seen(460, 100), seen(500, 160), seen(500, 100))
	if res := judgeCupSamples(six, testLimits, true); res.Verdict != cupUnstable {
		t.Fatalf("6 of 10: verdict = %v, want unstable (%v)", res.Verdict, res)
	}
}

func TestGuestMessages(t *testing.T) {
	two := cupObservation{Detected: true, Multiple: true, Center: r3.Vector{X: 300, Y: 290}, Width: 85, Height: 125}
	cases := []struct {
		obs  []cupObservation
		want string
	}{
		{[]cupObservation{two, two, seen(300, 290)}, "Two glasses"},
		{[]cupObservation{wide(500, 100), wide(500, 100), seen(500, 100)}, "besides the glass"},
		{[]cupObservation{sized(500, 100, 60, 90), sized(500, 100, 58, 90), seen(500, 100)}, "Only part"},
		{[]cupObservation{seen(500, 100), seen(560, 100), seen(440, 100)}, "didn't agree"},
	}
	for _, c := range cases {
		msg := judgeCupSamples(c.obs, testLimits, true).guestMessage()
		if !strings.Contains(msg, c.want) {
			t.Errorf("message %q, want it to mention %q", msg, c.want)
		}
	}

	err := withGuestMessage(fmt.Errorf("%w: details", errCupUnstableForTest), "Keep the glass still.")
	if !errors.Is(err, errCupUnstableForTest) || guestMessageOf(err) != "Keep the glass still." {
		t.Fatalf("guest error: is=%v msg=%q", errors.Is(err, errCupUnstableForTest), guestMessageOf(err))
	}
	if guestMessageOf(errors.New("x")) == "" {
		t.Fatal("a plain error still gets a message")
	}
}

var errCupUnstableForTest = errors.New("unstable")
