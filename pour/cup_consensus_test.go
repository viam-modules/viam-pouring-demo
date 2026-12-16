package pour

import (
	"errors"
	"math"
	"testing"

	"github.com/golang/geo/r3"
)

func seen(x, y float64) cupObservation {
	return cupObservation{Detected: true, Center: r3.Vector{X: x, Y: y, Z: 50}, Width: 85}
}

func missed() cupObservation {
	return cupObservation{}
}

func near(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestJudgeCupSamplesFirstBatchStable(t *testing.T) {
	obs := []cupObservation{seen(500, 100), seen(502, 101), seen(499, 98), seen(501, 103), seen(503, 99)}
	res := judgeCupSamples(obs, 10, 120, false)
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
	res := judgeCupSamples(obs, 10, 120, false)
	if res.Verdict != cupNeedMore {
		t.Fatalf("verdict = %v, want need-more (%v)", res.Verdict, res)
	}
	if res.Spread < 30 {
		t.Fatalf("spread = %v, want the 40mm outlier reflected", res.Spread)
	}
}

func TestJudgeCupSamplesFirstBatchMissingFrameNeedsMore(t *testing.T) {
	obs := []cupObservation{seen(500, 100), missed(), seen(501, 100), seen(500, 101), seen(499, 100)}
	res := judgeCupSamples(obs, 10, 120, false)
	if res.Verdict != cupNeedMore {
		t.Fatalf("verdict = %v, want need-more (%v)", res.Verdict, res)
	}
}

func TestJudgeCupSamplesAbsent(t *testing.T) {
	obs := []cupObservation{missed(), seen(500, 100), missed(), missed(), seen(500, 100)}
	for _, final := range []bool{false, true} {
		res := judgeCupSamples(obs, 10, 120, final)
		if res.Verdict != cupAbsent {
			t.Fatalf("final=%v verdict = %v, want absent", final, res.Verdict)
		}
	}
	if res := judgeCupSamples(nil, 10, 120, true); res.Verdict != cupAbsent {
		t.Fatalf("no samples: verdict = %v, want absent", res.Verdict)
	}
}

func TestJudgeCupSamplesFinalDropsOutliers(t *testing.T) {
	obs := []cupObservation{
		seen(500, 100), seen(502, 101), seen(540, 100), seen(501, 99), seen(500, 102),
		seen(499, 100), missed(), seen(501, 101), seen(460, 130), seen(500, 100),
	}
	res := judgeCupSamples(obs, 10, 120, true)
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
	res := judgeCupSamples(obs, 10, 120, true)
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
	res := judgeCupSamples(obs, 10, 120, true)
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
	// Default batch size is 3.
	stable := []cupObservation{seen(500, 100), seen(503, 101), seen(499, 98)}
	if res := judgeCupSamples(stable, 10, 120, false); res.Verdict != cupStable {
		t.Fatalf("3 agreeing: verdict = %v, want stable (%v)", res.Verdict, res)
	}

	if res := judgeCupSamples([]cupObservation{seen(500, 100), missed(), missed()}, 10, 120, false); res.Verdict != cupAbsent {
		t.Fatalf("1 of 3 seen: verdict = %v, want absent", res.Verdict)
	}

	// One outlier in the first 3 means 3 more; 5 of 6 agreeing is enough.
	obs := []cupObservation{seen(500, 100), seen(540, 100), seen(501, 99)}
	if res := judgeCupSamples(obs, 10, 120, false); res.Verdict != cupNeedMore {
		t.Fatalf("outlier: verdict = %v, want need-more (%v)", res.Verdict, res)
	}
	obs = append(obs, seen(500, 101), seen(499, 100), seen(502, 100))
	if res := judgeCupSamples(obs, 10, 120, true); res.Verdict != cupStable {
		t.Fatalf("5 of 6: verdict = %v, want stable (%v)", res.Verdict, res)
	}

	// Only 4 of 6 agree: below 70%.
	obs = []cupObservation{seen(500, 100), seen(540, 100), seen(501, 99), seen(460, 100), seen(499, 100), seen(500, 101)}
	if res := judgeCupSamples(obs, 10, 120, true); res.Verdict != cupUnstable {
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
	return cupObservation{Detected: true, Center: r3.Vector{X: x, Y: y, Z: 50}, Width: 160}
}

func TestJudgeCupSamplesOversized(t *testing.T) {
	// A hand in the cloud: right place, far too wide. Never stable.
	obs := []cupObservation{seen(500, 100), wide(502, 100), seen(501, 99)}
	res := judgeCupSamples(obs, 10, 120, false)
	if res.Verdict != cupNeedMore || res.Oversized != 1 {
		t.Fatalf("1 oversized of 3: verdict = %v oversized = %d, want need-more 1 (%v)", res.Verdict, res.Oversized, res)
	}
	obs = append(obs, wide(500, 101), wide(499, 100), seen(500, 100))
	if res := judgeCupSamples(obs, 10, 120, true); res.Verdict != cupUnstable {
		t.Fatalf("3 oversized of 6: verdict = %v, want unstable (%v)", res.Verdict, res)
	}

	// Everything oversized is still "something is there", not absent.
	all := []cupObservation{wide(500, 100), wide(500, 100), wide(500, 100)}
	if res := judgeCupSamples(all, 10, 120, false); res.Verdict != cupNeedMore {
		t.Fatalf("all oversized, first batch: verdict = %v, want need-more", res.Verdict)
	}
	if res := judgeCupSamples(append(all, all...), 10, 120, true); res.Verdict != cupUnstable {
		t.Fatalf("all oversized, final: verdict = %v, want unstable", res.Verdict)
	}

	// maxWidth <= 0 turns the check off.
	if res := judgeCupSamples(all, 10, 0, false); res.Verdict != cupStable {
		t.Fatalf("width check off: verdict = %v, want stable", res.Verdict)
	}
}
