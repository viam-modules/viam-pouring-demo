package pour

import (
	"math"
	"testing"

	"github.com/golang/geo/r3"
)

// glassPoints is a made-up glass cloud: the camera-facing half of a cylinder
// (radius r, height h) standing on the table at (cx, cy), with an optional gap
// in the middle of the arc (a reflection).
func glassPoints(cx, cy, r, h float64, gapDeg float64) []r3.Vector {
	var pts []r3.Vector
	for a := -90.0; a <= 90.0; a += 3 {
		if math.Abs(a) < gapDeg/2 {
			continue
		}
		rad := a * math.Pi / 180
		for z := 0.0; z <= h; z += 5 {
			pts = append(pts, r3.Vector{X: cx - r*math.Cos(rad), Y: cy + r*math.Sin(rad), Z: z})
		}
	}
	return pts
}

func TestClusterGlassesOneGlass(t *testing.T) {
	glasses, counted := clusterGlasses(glassPoints(350, 300, 40, 120, 0), testLimits, 80)
	if counted != 1 || len(glasses) != 1 {
		t.Fatalf("counted = %d glasses = %d, want 1 1", counted, len(glasses))
	}
	if g := glasses[0]; math.Abs(g.Center.Y-300) > 1 || g.Height < 110 {
		t.Fatalf("glass = %+v", g)
	}
}

func TestClusterGlassesTwoGlasses(t *testing.T) {
	// Like vino2 21:19: a poured glass at (365, 295) and a new one at about
	// (300, 290). As one cloud it reads ~166mm wide, centered between them.
	pts := append(glassPoints(290, 290, 40, 120, 0), glassPoints(376, 295, 40, 120, 0)...)
	glasses, counted := clusterGlasses(pts, testLimits, 80)
	if counted != 2 || len(glasses) != 2 {
		t.Fatalf("counted = %d glasses = %d, want 2 2", counted, len(glasses))
	}
}

func TestClusterGlassesIgnoresSpecks(t *testing.T) {
	// A glass plus a few stray points 200mm away: the specks must not widen
	// the glass or move its center.
	pts := glassPoints(350, 300, 40, 120, 0)
	for i := 0; i < 8; i++ {
		pts = append(pts, r3.Vector{X: 350, Y: 500 + float64(i), Z: 10})
	}
	glasses, counted := clusterGlasses(pts, testLimits, 80)
	if counted != 1 || len(glasses) != 1 {
		t.Fatalf("counted = %d glasses = %d, want 1 1", counted, len(glasses))
	}
	if math.Abs(glasses[0].Center.Y-300) > 1 {
		t.Fatalf("center = %v, want y 300", glasses[0].Center)
	}
}

func TestClusterGlassesJoinsBrokenGlass(t *testing.T) {
	// A 40-degree gap splits the arc; the halves are one glass.
	glasses, counted := clusterGlasses(glassPoints(350, 300, 40, 120, 40), testLimits, 80)
	if counted != 1 || len(glasses) != 1 {
		t.Fatalf("counted = %d glasses = %d, want 1 1", counted, len(glasses))
	}
}

func TestClusterGlassesTooShort(t *testing.T) {
	// Only the bottom of a glass: counted, but not glass-sized.
	glasses, counted := clusterGlasses(glassPoints(350, 300, 40, 60, 0), testLimits, 80)
	if counted != 1 || len(glasses) != 0 {
		t.Fatalf("counted = %d glasses = %d, want 1 0", counted, len(glasses))
	}
}
