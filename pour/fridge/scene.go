package fridge

import (
	"fmt"
	"math"
	"sort"
)

// SceneObject is something in the fridge scene: a bottle the planner must
// avoid, or a visual-only marker (tag outline, empty hole). The same list
// feeds motion planning (WorldState) and the 3D scene (world state store),
// so what is drawn is what the planner was told about.
type SceneObject struct {
	// ID is stable for the object's lifetime ("bottle-T0-2", "tag-0").
	ID string
	// Kind is "bottle", "tag" or "hole".
	Kind     string
	Location string
	Beverage string
	Label    string
	// Center and Dims describe a box in the world frame. Its Z axis points
	// along Axis (straight up if zero) and it is turned YawDeg about that.
	Center Point
	Dims   Point
	YawDeg float64
	Axis   Point
	// Plan is true for objects motion planning must avoid.
	Plan bool
}

// tagOuterMm is the tag's quiet-zone square on the tile (1.875 in).
const tagOuterMm = 47.625

// Scene lists the fridge scene from the saved state. Locations named in
// exclude (e.g. the bottle the arm is about to grip) are left out. Bottles in
// holes of tiles never looked at are left out: their position is unknown.
func (m *Manager) Scene(exclude ...string) []SceneObject {
	s := m.Snapshot()
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[e] = true
	}
	w := m.cfg.BottleWidth()
	out := []SceneObject{}

	names := make([]string, 0, len(s.Locations))
	for name := range s.Locations {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if skip[name] {
			continue
		}
		spot, ok := m.knownSpot(s, name)
		if !ok {
			continue
		}
		id := s.Locations[name]
		if id == "" {
			if name == Stage {
				continue
			}
			out = append(out, SceneObject{
				ID: "hole-" + name, Kind: "hole", Location: name, Label: name + " (empty)",
				Center: spot.Base.add(spot.axis().scale(0.5)),
				Dims:   Point{w, w, 1},
				Axis:   spot.axis(),
			})
			continue
		}
		b := m.bev(id)
		h := b.BottleHeightMm
		label := b.Name
		if label == "" {
			label = b.ID
		}
		out = append(out, SceneObject{
			ID: "bottle-" + name, Kind: "bottle", Location: name, Beverage: b.ID,
			Label:  fmt.Sprintf("%s (%s)", label, name),
			Center: spot.Base.add(spot.axis().scale(h / 2)),
			Dims:   Point{w, w, h},
			Axis:   spot.axis(),
			Plan:   true,
		})
	}

	if sc := m.cfg.Stopper; sc != nil {
		// The stopper holder: a box from the stage surface up to just below
		// where the gripper closes on a stopper in it, so the other arm's
		// moves (and the glass) keep clear of it.
		size := XY{X: 70, Y: 70}
		if sc.HolderSizeMm != nil {
			size = *sc.HolderSizeMm
		}
		floor := m.cfg.Stage.Z
		top := sc.Holder.Z - 15
		if top > floor {
			out = append(out, SceneObject{
				ID: "stopper-holder", Kind: "holder", Label: "stopper holder",
				Center: Point{sc.Holder.X, sc.Holder.Y, (floor + top) / 2},
				Dims:   Point{size.X, size.Y, top - floor},
				Plan:   true,
			})
		}
	}

	tags := make([]string, 0, len(s.Tiles))
	for k := range s.Tiles {
		tags = append(tags, k)
	}
	sort.Strings(tags)
	for _, k := range tags {
		obs := s.Tiles[k]
		x, _ := flatAxes(obs.R)
		out = append(out, SceneObject{
			ID: "tag-" + k, Kind: "tag", Label: "tag " + k,
			Center: Point{obs.Pos.X, obs.Pos.Y, obs.Pos.Z - 0.5},
			Dims:   Point{tagOuterMm, tagOuterMm, 1},
			YawDeg: math.Atan2(x[1], x[0]) * 180 / math.Pi,
		})
	}
	return out
}
