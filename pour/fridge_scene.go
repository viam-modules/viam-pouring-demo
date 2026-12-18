package pour

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	commonpb "go.viam.com/api/common/v1"
	pb "go.viam.com/api/service/worldstatestore/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/resource"
	"go.viam.com/rdk/services/generic"
	"go.viam.com/rdk/services/worldstatestore"
)

// FridgeSceneModel is a world state store that shows the fridge scene in the
// 3D SCENE tab: the same bottles the cart passes to motion planning (staged
// bottle, bottles in looked-at holes), plus visual-only tag outlines and
// empty-hole markers. It reads the scene from the cart's "fridge-scene"
// DoCommand.
var FridgeSceneModel = NamespaceFamily.WithModel("fridge-scene")

func init() {
	resource.RegisterService(worldstatestore.API, FridgeSceneModel,
		resource.Registration[worldstatestore.Service, *FridgeSceneConfig]{Constructor: newFridgeScene})
}

// FridgeSceneConfig names the vinocart service to read from.
type FridgeSceneConfig struct {
	Cart string `json:"cart"`
	// PollSec is how often the scene is read. Default 1.
	PollSec float64 `json:"poll_sec,omitempty"`
}

// Validate requires the cart.
func (c *FridgeSceneConfig) Validate(path string) ([]string, []string, error) {
	if c.Cart == "" {
		return nil, nil, fmt.Errorf(`fridge-scene needs "cart"`)
	}
	return []string{generic.Named(c.Cart).String()}, nil, nil
}

type fridgeScene struct {
	resource.Named
	resource.AlwaysRebuild

	cart   resource.Resource
	logger logging.Logger

	mu         sync.Mutex
	transforms map[string]*commonpb.Transform
	subs       map[chan worldstatestore.TransformChange]struct{}

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newFridgeScene(ctx context.Context, deps resource.Dependencies, conf resource.Config, logger logging.Logger) (worldstatestore.Service, error) {
	cfg, err := resource.NativeConfig[*FridgeSceneConfig](conf)
	if err != nil {
		return nil, err
	}
	cart, err := generic.FromProvider(deps, cfg.Cart)
	if err != nil {
		return nil, err
	}
	poll := time.Second
	if cfg.PollSec > 0 {
		poll = time.Duration(cfg.PollSec * float64(time.Second))
	}
	fs := &fridgeScene{
		Named:      conf.ResourceName().AsNamed(),
		cart:       cart,
		logger:     logger,
		transforms: map[string]*commonpb.Transform{},
		subs:       map[chan worldstatestore.TransformChange]struct{}{},
	}
	loopCtx, cancel := context.WithCancel(context.Background())
	fs.cancel = cancel
	fs.wg.Add(1)
	go fs.loop(loopCtx, poll)
	return fs, nil
}

func (fs *fridgeScene) loop(ctx context.Context, poll time.Duration) {
	defer fs.wg.Done()
	for {
		if err := fs.refresh(ctx); err != nil && ctx.Err() == nil {
			fs.logger.Debugf("fridge-scene refresh: %v", err)
		}
		if !sleepCtx(ctx, poll) {
			return
		}
	}
}

// refresh reads the cart's scene and publishes what changed.
func (fs *fridgeScene) refresh(ctx context.Context) error {
	res, err := fs.cart.DoCommand(ctx, map[string]interface{}{"fridge-scene": true})
	if err != nil {
		return err
	}
	objs, _ := res["objects"].([]interface{})
	next := map[string]*commonpb.Transform{}
	for _, o := range objs {
		m, ok := o.(map[string]interface{})
		if !ok {
			continue
		}
		t, err := sceneTransform(m)
		if err != nil {
			return err
		}
		next[string(t.Uuid)] = t
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()
	for id, t := range next {
		old, ok := fs.transforms[id]
		switch {
		case !ok:
			fs.emitLocked(worldstatestore.TransformChange{ChangeType: pb.TransformChangeType_TRANSFORM_CHANGE_TYPE_ADDED, Transform: t})
		case !proto.Equal(old, t):
			fs.emitLocked(worldstatestore.TransformChange{
				ChangeType:    pb.TransformChangeType_TRANSFORM_CHANGE_TYPE_UPDATED,
				Transform:     t,
				UpdatedFields: []string{"pose_in_observer_frame", "physical_object", "metadata"},
			})
		}
	}
	for id, old := range fs.transforms {
		if _, ok := next[id]; !ok {
			fs.emitLocked(worldstatestore.TransformChange{
				ChangeType: pb.TransformChangeType_TRANSFORM_CHANGE_TYPE_REMOVED,
				Transform:  &commonpb.Transform{Uuid: old.Uuid},
			})
		}
	}
	fs.transforms = next
	return nil
}

func (fs *fridgeScene) emitLocked(c worldstatestore.TransformChange) {
	for ch := range fs.subs {
		select {
		case ch <- c:
		default: // a slow viewer misses this change; it re-lists on reconnect
		}
	}
}

// axisZ is the box axis Z component, straight up if the cart didn't send
// an axis.
func axisZ(m map[string]interface{}) float64 {
	if _, ok := m["az"]; !ok {
		return 1
	}
	return num(m, "az")
}

func num(m map[string]interface{}, k string) float64 {
	v, _ := m[k].(float64)
	return v
}

// Colors by kind: bottles amber (planning obstacles), tags blue, empty holes
// grey.
var sceneColors = map[string][3]float64{
	"bottle": {230, 150, 40},
	"tag":    {40, 110, 230},
	"hole":   {150, 150, 150},
}

func sceneTransform(m map[string]interface{}) (*commonpb.Transform, error) {
	id, _ := m["id"].(string)
	if id == "" {
		return nil, errors.New("scene object without id")
	}
	kind, _ := m["kind"].(string)
	label, _ := m["label"].(string)
	plan, _ := m["plan"].(bool)
	c, ok := sceneColors[kind]
	if !ok {
		c = [3]float64{200, 200, 200}
	}
	opacity := 0.5
	if plan {
		opacity = 0.8
	}
	meta, err := structpb.NewStruct(map[string]interface{}{
		"color":   map[string]interface{}{"r": c[0], "g": c[1], "b": c[2]},
		"opacity": opacity,
		"label":   label,
		"plan":    plan,
	})
	if err != nil {
		return nil, err
	}
	return &commonpb.Transform{
		ReferenceFrame: "fridge-" + id,
		PoseInObserverFrame: &commonpb.PoseInFrame{
			ReferenceFrame: "world",
			Pose:           &commonpb.Pose{X: num(m, "x"), Y: num(m, "y"), Z: num(m, "z"), OX: num(m, "ax"), OY: num(m, "ay"), OZ: axisZ(m), Theta: num(m, "yaw")},
		},
		PhysicalObject: &commonpb.Geometry{
			Label: "fridge-" + id,
			GeometryType: &commonpb.Geometry_Box{Box: &commonpb.RectangularPrism{
				DimsMm: &commonpb.Vector3{X: num(m, "dx"), Y: num(m, "dy"), Z: num(m, "dz")},
			}},
		},
		Uuid:     []byte(id),
		Metadata: meta,
	}, nil
}

func (fs *fridgeScene) ListUUIDs(ctx context.Context, extra map[string]any) ([][]byte, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := make([][]byte, 0, len(fs.transforms))
	for _, t := range fs.transforms {
		out = append(out, t.Uuid)
	}
	return out, nil
}

func (fs *fridgeScene) GetTransform(ctx context.Context, uuid []byte, extra map[string]any) (*commonpb.Transform, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	t, ok := fs.transforms[string(uuid)]
	if !ok {
		return nil, fmt.Errorf("no transform %q", string(uuid))
	}
	return t, nil
}

func (fs *fridgeScene) StreamTransformChanges(ctx context.Context, extra map[string]any) (*worldstatestore.TransformChangeStream, error) {
	ch := make(chan worldstatestore.TransformChange, 64)
	fs.mu.Lock()
	fs.subs[ch] = struct{}{}
	fs.mu.Unlock()
	go func() {
		<-ctx.Done()
		fs.mu.Lock()
		delete(fs.subs, ch)
		fs.mu.Unlock()
	}()
	return worldstatestore.NewTransformChangeStreamFromChannel(ctx, ch), nil
}

func (fs *fridgeScene) DoCommand(ctx context.Context, cmd map[string]interface{}) (map[string]interface{}, error) {
	return nil, fmt.Errorf("fridge-scene has no commands")
}

func (fs *fridgeScene) Close(ctx context.Context) error {
	fs.cancel()
	fs.wg.Wait()
	return nil
}
