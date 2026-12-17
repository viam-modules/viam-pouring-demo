package pour

import (
	"math"
	"sort"

	"github.com/golang/geo/r3"
)

// The merged-cup camera returns every object SAM3 segments as one cloud. Two
// glasses side by side, or a glass plus a stray speck, come back as one wide
// cloud whose bounding box is centered between them (on vino2: 166mm wide,
// centered between a poured glass and a new one). clusterGlasses splits a
// cloud by its footprint on the table so each glass can be judged on its own.
const (
	// clusterCellMM is the grid cell for splitting a cloud by its footprint
	// (XY). Points in touching cells (8 neighbors) are one cluster.
	clusterCellMM = 10.0
	// clusterMergeFactor x cup_width: clusters whose bounding-box centers are
	// this close are parts of one glass (a cloud broken by a reflection or a
	// gap; the two halves of a camera-facing arc are ~0.67 x cup_width apart).
	// Two glasses' centers are at least one cup_width apart.
	clusterMergeFactor = 0.8
	// clusterMinShare of a cloud's points makes a cluster count. Smaller ones
	// are specks and edges, ignored.
	clusterMinShare  = 0.1
	clusterMinPoints = 20
)

// cupCluster is one object in a cup cloud: its bounding-box center, width
// (mean of X and Y extents), height (Z extent) and points (indexes into the
// cloud).
type cupCluster struct {
	Center r3.Vector
	Width  float64
	Height float64
	Points []int
}

// clusterGlasses splits pts by footprint and returns the glass-sized clusters,
// largest first, and how many clusters were big enough to count at all. A
// cluster is glass-sized when it is at least lim.MinHeight tall and at most
// lim.MaxWidth wide (each check off when zero).
func clusterGlasses(pts []r3.Vector, lim cupLimits, cupWidth float64) (glasses []cupCluster, counted int) {
	if len(pts) == 0 {
		return nil, 0
	}
	clusters := mergeNearClusters(pts, footprintClusters(pts, clusterCellMM), clusterMergeFactor*cupWidth)

	minPoints := int(math.Max(clusterMinPoints, clusterMinShare*float64(len(pts))))
	for _, c := range clusters {
		if len(c.Points) < minPoints {
			continue
		}
		counted++
		if lim.MinHeight > 0 && c.Height < lim.MinHeight {
			continue
		}
		if lim.MaxWidth > 0 && c.Width > lim.MaxWidth {
			continue
		}
		glasses = append(glasses, c)
	}
	sort.Slice(glasses, func(i, j int) bool { return len(glasses[i].Points) > len(glasses[j].Points) })
	return glasses, counted
}

// footprintClusters groups points whose XY grid cells touch (8 neighbors).
func footprintClusters(pts []r3.Vector, cell float64) [][]int {
	type key struct{ x, y int }
	cells := map[key][]int{}
	for i, p := range pts {
		k := key{int(math.Floor(p.X / cell)), int(math.Floor(p.Y / cell))}
		cells[k] = append(cells[k], i)
	}

	seen := map[key]bool{}
	var out [][]int
	for start := range cells {
		if seen[start] {
			continue
		}
		seen[start] = true
		var members []int
		queue := []key{start}
		for len(queue) > 0 {
			k := queue[len(queue)-1]
			queue = queue[:len(queue)-1]
			members = append(members, cells[k]...)
			for dx := -1; dx <= 1; dx++ {
				for dy := -1; dy <= 1; dy++ {
					n := key{k.x + dx, k.y + dy}
					if _, ok := cells[n]; ok && !seen[n] {
						seen[n] = true
						queue = append(queue, n)
					}
				}
			}
		}
		sort.Ints(members)
		out = append(out, members)
	}
	return out
}

// mergeNearClusters joins clusters whose bounding-box centers are within
// maxDist in XY, repeating until none are, and returns their shapes.
func mergeNearClusters(pts []r3.Vector, groups [][]int, maxDist float64) []cupCluster {
	clusters := make([]cupCluster, 0, len(groups))
	for _, g := range groups {
		clusters = append(clusters, shapeOf(pts, g))
	}
	for merged := true; merged; {
		merged = false
		for i := 0; i < len(clusters) && !merged; i++ {
			for j := i + 1; j < len(clusters); j++ {
				if xyDistance(clusters[i].Center, clusters[j].Center) <= maxDist {
					joined := append(append([]int{}, clusters[i].Points...), clusters[j].Points...)
					sort.Ints(joined)
					clusters[i] = shapeOf(pts, joined)
					clusters = append(clusters[:j], clusters[j+1:]...)
					merged = true
					break
				}
			}
		}
	}
	return clusters
}

func shapeOf(pts []r3.Vector, idx []int) cupCluster {
	lo := r3.Vector{X: math.Inf(1), Y: math.Inf(1), Z: math.Inf(1)}
	hi := r3.Vector{X: math.Inf(-1), Y: math.Inf(-1), Z: math.Inf(-1)}
	for _, i := range idx {
		p := pts[i]
		lo = r3.Vector{X: math.Min(lo.X, p.X), Y: math.Min(lo.Y, p.Y), Z: math.Min(lo.Z, p.Z)}
		hi = r3.Vector{X: math.Max(hi.X, p.X), Y: math.Max(hi.Y, p.Y), Z: math.Max(hi.Z, p.Z)}
	}
	return cupCluster{
		Center: lo.Add(hi).Mul(0.5),
		Width:  ((hi.X - lo.X) + (hi.Y - lo.Y)) / 2,
		Height: hi.Z - lo.Z,
		Points: idx,
	}
}
