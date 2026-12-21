package pour

import (
	"math"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/pointcloud"
	viz "go.viam.com/rdk/vision"
)

// pickupCloudMaxPoints caps the merged pickup cloud sent to the UI. The
// samples are thinned evenly to fit, so a DoCommand reply stays around 100KB.
const pickupCloudMaxPoints = 4000

// pickupCloud is the glass as the pickup saw it: every agreeing sample's
// cloud merged, in the world frame (mm). The UI shows it while the arm picks
// the glass up.
type pickupCloud struct {
	ID      int // increases with each pickup, so the UI knows to fetch again
	Samples int // agreeing samples merged in
	X, Y, Z []float64
}

// storePickupCloud merges the inlier samples of a successful LocateCup and
// keeps the result for the "pickup-cloud" command.
func (vc *VinoCart) storePickupCloud(objs []*viz.Object, res cupConsensus) {
	clouds := make([]pointcloud.PointCloud, 0, len(res.Inliers))
	for _, i := range res.Inliers {
		if i < len(objs) && objs[i] != nil && objs[i].PointCloud != nil {
			clouds = append(clouds, objs[i].PointCloud)
		}
	}
	x, y, z := mergeClouds(clouds, pickupCloudMaxPoints)

	vc.pickupCloudLock.Lock()
	defer vc.pickupCloudLock.Unlock()
	id := 1
	if vc.pickupCloud != nil {
		id = vc.pickupCloud.ID + 1
	}
	vc.pickupCloud = &pickupCloud{ID: id, Samples: len(clouds), X: x, Y: y, Z: z}
}

func (vc *VinoCart) latestPickupCloud() *pickupCloud {
	vc.pickupCloudLock.Lock()
	defer vc.pickupCloudLock.Unlock()
	return vc.pickupCloud
}

func (vc *VinoCart) pickupCloudID() int {
	if c := vc.latestPickupCloud(); c != nil {
		return c.ID
	}
	return 0
}

// mergeClouds concatenates the clouds' points, keeping every stride-th point
// so that at most maxPoints are returned. Coordinates are rounded to 0.1mm to
// keep the reply small.
func mergeClouds(clouds []pointcloud.PointCloud, maxPoints int) (x, y, z []float64) {
	total := 0
	for _, c := range clouds {
		total += c.Size()
	}
	if total == 0 || maxPoints <= 0 {
		return []float64{}, []float64{}, []float64{}
	}
	stride := int(math.Ceil(float64(total) / float64(maxPoints)))
	if stride < 1 {
		stride = 1
	}

	n := total/stride + 1
	x, y, z = make([]float64, 0, n), make([]float64, 0, n), make([]float64, 0, n)
	i := 0
	round := func(v float64) float64 { return math.Round(v*10) / 10 }
	for _, c := range clouds {
		c.Iterate(0, 0, func(p r3.Vector, _ pointcloud.Data) bool {
			if i%stride == 0 && len(x) < maxPoints {
				x = append(x, round(p.X))
				y = append(y, round(p.Y))
				z = append(z, round(p.Z))
			}
			i++
			return true
		})
	}
	return x, y, z
}

// pickupCloudReply is the "pickup-cloud" DoCommand result.
func (vc *VinoCart) pickupCloudReply() map[string]interface{} {
	c := vc.latestPickupCloud()
	if c == nil {
		return map[string]interface{}{"id": 0}
	}
	toAny := func(v []float64) []interface{} {
		out := make([]interface{}, len(v))
		for i, f := range v {
			out[i] = f
		}
		return out
	}
	return map[string]interface{}{
		"id":         c.ID,
		"samples":    c.Samples,
		"x":          toAny(c.X),
		"y":          toAny(c.Y),
		"z":          toAny(c.Z),
		"cup_height": vc.conf.CupHeight,
		"cup_width":  vc.conf.cupWidth(),
	}
}
