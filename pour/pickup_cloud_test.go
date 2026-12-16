package pour

import (
	"testing"

	"github.com/golang/geo/r3"
	"go.viam.com/test"

	"go.viam.com/rdk/pointcloud"
)

func cloudWith(t *testing.T, n int, x float64) pointcloud.PointCloud {
	t.Helper()
	pc := pointcloud.NewBasicEmpty()
	for i := 0; i < n; i++ {
		test.That(t, pc.Set(r3.Vector{X: x, Y: float64(i), Z: 1.234}, nil), test.ShouldBeNil)
	}
	return pc
}

func TestMergeClouds(t *testing.T) {
	// Under the cap: every point from every cloud, rounded to 0.1mm.
	x, y, z := mergeClouds([]pointcloud.PointCloud{cloudWith(t, 10, 1), cloudWith(t, 5, 2)}, 100)
	test.That(t, len(x), test.ShouldEqual, 15)
	test.That(t, len(y), test.ShouldEqual, 15)
	test.That(t, len(z), test.ShouldEqual, 15)
	test.That(t, z[0], test.ShouldEqual, 1.2)

	// Over the cap: thinned evenly across all clouds, never more than the cap.
	x, _, _ = mergeClouds([]pointcloud.PointCloud{cloudWith(t, 300, 1), cloudWith(t, 300, 2)}, 100)
	test.That(t, len(x), test.ShouldBeLessThanOrEqualTo, 100)
	test.That(t, len(x), test.ShouldBeGreaterThanOrEqualTo, 90)
	ones, twos := 0, 0
	for _, v := range x {
		if v == 1 {
			ones++
		} else {
			twos++
		}
	}
	test.That(t, ones, test.ShouldBeGreaterThan, 40)
	test.That(t, twos, test.ShouldBeGreaterThan, 40)

	// Nothing to merge.
	x, _, _ = mergeClouds(nil, 100)
	test.That(t, len(x), test.ShouldEqual, 0)
}
