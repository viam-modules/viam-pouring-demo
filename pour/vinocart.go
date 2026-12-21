package pour

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"go.uber.org/multierr"

	"github.com/golang/geo/r3"

	"go.viam.com/rdk/app"
	"go.viam.com/rdk/components/camera"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/data"
	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/motionplan/armplanning"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/resource"
	"go.viam.com/rdk/rimage"
	"go.viam.com/rdk/robot"
	"go.viam.com/rdk/services/generic"
	"go.viam.com/rdk/services/motion"
	"go.viam.com/rdk/spatialmath"
	"go.viam.com/rdk/utils"
	viz "go.viam.com/rdk/vision"

	"github.com/erh/vmodutils"
	"github.com/erh/vmodutils/touch"
)

//go:embed vinoweb/dist
var vinowebStaticFS embed.FS

const bottleName = "bottle-top"
const cupTopName = "cup-top"
const gripperToCupCenterHack float64 = -35

// planDir is where bad plan debug files are written.
//
// Data manager can be configured with this path in additional_sync_paths so
// files are uploaded to Viam cloud and then deleted from disk.
var planDir = func() string {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "/tmp/viam-plans"
	}

	return filepath.Join(cacheDir, "viam-plans")
}()

var VinoCartModel = NamespaceFamily.WithModel("vinocart")
var errNoObjects = fmt.Errorf("no objects")

func init() {
	resource.RegisterService(generic.API, VinoCartModel, resource.Registration[resource.Resource, *Config]{Constructor: newVinoCart})
}

func newVinoCart(ctx context.Context, deps resource.Dependencies, conf resource.Config, logger logging.Logger) (resource.Resource, error) {
	config, err := resource.NativeConfig[*Config](conf)
	if err != nil {
		return nil, err
	}

	c, err := Pour1ComponentsFromDependencies(config, deps)
	if err != nil {
		return nil, err
	}

	robotClient, err := vmodutils.ConnectToMachineFromEnv(ctx, logger)
	if err != nil {
		return nil, err
	}

	var viamClient *app.ViamClient
	viamClient, err = app.CreateViamClientFromEnvVars(ctx, nil, logger)
	if err != nil {
		logger.Warnf("can't connect to app: %v", err)
	}

	// create directory where images for training data will live
	if err := os.MkdirAll(trainingDataDirName, 0755); err != nil {
		return nil, fmt.Errorf("failed to create directory: %w", err)
	}

	g, err := NewVinoCart(ctx, config, c, robotClient, viamClient, logger)
	if err != nil {
		return nil, err
	}

	logger.Info("the pouring module has been constructed")
	return g, nil
}

func NewVinoCart(ctx context.Context, conf *Config, c *Pour1Components, client robot.Robot, viamClient *app.ViamClient, logger logging.Logger) (*VinoCart, error) {
	vc := &VinoCart{
		conf:        conf,
		c:           c,
		robotClient: client,
		viamClient:  viamClient,
		logger:      logger,
		pourInspector: &pourInsepctor{
			c.GlassFullnessService,
			viamClient.DataClient(),
			c.Cam.Name(),
			logger,
		},
	}

	vc.bottleTop = referenceframe.NewLinkInFrame(
		vc.conf.BottleGripper,
		spatialmath.NewPose(r3.Vector{X: vc.conf.BottleHeight - 70, Y: -7, Z: 0}, &spatialmath.OrientationVectorDegrees{OX: 1}),
		bottleName,
		nil,
	)

	vc.cupTop = referenceframe.NewLinkInFrame(
		vc.conf.GripperName,
		spatialmath.NewPose(
			// Shared cup-top pose for both carts, millimeters from the cup gripper.
			r3.Vector{X: 45, Y: -55, Z: -10},
			&spatialmath.OrientationVectorDegrees{OX: 1},
		),
		cupTopName,
		nil,
	)

	vc.pourExtraFrames = []*referenceframe.LinkInFrame{vc.bottleTop}

	vc.status = "manual mode"

	realFS, err := fs.Sub(vinowebStaticFS, "vinoweb/dist")
	if err != nil {
		return nil, err
	}

	_, vc.server, err = vmodutils.PrepInModuleServer(realFS, logger.Sublogger("accesslog"), nil)
	if err != nil {
		return nil, err
	}
	go func() {
		vc.server.Addr = ":9999"
		vc.logger.Infof("web listening on %s", vc.server.Addr)
		if err := vc.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			vc.logger.Errorf("web server on %s stopped: %v", vc.server.Addr, err)
		}
	}()

	// Started last so a failed construction never leaves the loop running.
	if conf.Loop {
		vc.status = "starting"
		if err := vc.StartLoop(); err != nil {
			return nil, err
		}
	}

	return vc, nil
}

type VinoCart struct {
	resource.AlwaysRebuild

	name   resource.Name
	logger logging.Logger
	conf   *Config

	robotClient robot.Robot
	viamClient  *app.ViamClient

	c *Pour1Components

	bottleTop       *referenceframe.LinkInFrame
	cupTop          *referenceframe.LinkInFrame
	pourExtraFrames []*referenceframe.LinkInFrame

	loopLock sync.Mutex
	loop     *loopRun // non-nil while the loop is running
	loopErr  string   // why the loop last stopped on a failure
	manual   int      // manual DoCommands in progress

	statusLock sync.Mutex
	status     string
	// Pickup sampling progress, for the UI while status is "sampling".
	// sampleError is set when the last attempt failed; the UI shows it under
	// the progress ring, rolled back to 0.
	sampleDone  int
	sampleTotal int
	sampleError string
	// Pour progress for the UI while status is "pouring": the pour camera's
	// change from its first frame as a percent of glass_pour_motion_threshold
	// (100 once the pour is detected). pourKnown is false when the pour has
	// no such measure (ML fullness model, pour-max).
	pourPercent float64
	pourKnown   bool

	pickupCloudLock sync.Mutex
	pickupCloud     *pickupCloud // the last pickup's merged sample clouds

	latestPour    time.Time
	pourInspector *pourInsepctor
	cancelPour    context.CancelFunc

	server *http.Server
}

func (vc *VinoCart) Name() resource.Name {
	return vc.name
}

func (vc *VinoCart) Close(ctx context.Context) error {
	vc.killLoop()

	var viamClientErr error
	if vc.viamClient != nil {
		viamClientErr = vc.viamClient.Close()
	}

	return multierr.Combine(vc.robotClient.Close(ctx), vc.server.Close(), viamClientErr)
}

func (vc *VinoCart) Status(ctx context.Context) (map[string]interface{}, error) {
	return vc.statusMap(), nil
}

func (vc *VinoCart) statusMap() map[string]interface{} {
	vc.statusLock.Lock()
	status, done, total, sampleErr := vc.status, vc.sampleDone, vc.sampleTotal, vc.sampleError
	pourPercent, pourKnown := vc.pourPercent, vc.pourKnown
	vc.statusLock.Unlock()

	m := map[string]interface{}{
		"status":          status,
		"loop":            vc.loopRunning(),
		"pickup_cloud_id": vc.pickupCloudID(),
	}
	if status == "sampling" {
		m["sample"] = done
		m["samples"] = total
		if sampleErr != "" {
			m["sample_error"] = sampleErr
		}
	}
	if status == "pouring" && pourKnown {
		m["pour_percent"] = pourPercent
	}
	if e := vc.loopError(); e != "" {
		m["loop_error"] = e
	}
	return m
}

func (vc *VinoCart) DoCommand(ctx context.Context, cmd map[string]interface{}) (map[string]interface{}, error) {
	if cmd["status"] == true {
		return vc.statusMap(), nil
	}

	if cmd["stop"] == true {
		// Stop also turns the loop off so the arms don't start again by themselves.
		vc.StopLoop()
		return nil, multierr.Combine(vc.c.Arm.Stop(ctx, nil), vc.c.BottleArm.Stop(ctx, nil))
	}

	if cmd["pickup-cloud"] == true {
		// Read-only, so allowed while the loop runs: the UI fetches the merged
		// samples of the last pickup when pickup_cloud_id changes.
		return vc.pickupCloudReply(), nil
	}

	if on, ok := cmd["loop"].(bool); ok {
		if on {
			if err := vc.StartLoop(); err != nil {
				return nil, err
			}
		} else {
			// Exits once idle: a glass already picked up is still poured and put back.
			vc.StopLoop()
		}
		return vc.statusMap(), nil
	}

	// Claims the arms for this command; fails while the loop is running.
	release, err := vc.beginManualCommand()
	if err != nil {
		return nil, err
	}
	defer release()

	if cmd["locate-cup"] == true {
		// Samples the cup camera without moving, to check or tune pickup sampling.
		t, err := vc.LocateCup(ctx, false)
		if err != nil {
			return nil, err
		}
		c := t.Consensus
		return map[string]interface{}{
			"x":                c.Center.X,
			"y":                c.Center.Y,
			"z":                c.Center.Z,
			"samples":          c.Total,
			"detected":         c.Detected,
			"inliers":          len(c.Inliers),
			"spread_mm":        c.Spread,
			"inlier_spread_mm": c.InlierSpread,
		}, nil
	}

	defer func() {
		vc.setStatus("manual mode")
	}()

	if cmd["reset"] == true {
		return nil, vc.Reset(ctx)
	}

	if cmd["touch"] == true {
		return nil, vc.Touch(ctx)
	}

	if cmd["pour-prep"] == true {
		return nil, vc.PourPrep(ctx)
	}

	if cmd["pour"] == true {
		return nil, vc.Pour(ctx)
	}

	if cmd["pour-max"] == true {
		return nil, vc.PourMax(ctx)
	}

	if cmd["put-back"] == true {
		return nil, vc.PutBack(ctx)
	}

	if cmd["demo"] == true {
		return nil, vc.FullDemo(ctx)
	}
	if cmd["test_position"] != nil {
		positionCmd, ok := cmd["test_position"].(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("test_position must be a map")
		}

		stage, ok := positionCmd["stage"].(string)
		if !ok {
			return nil, fmt.Errorf("test_position.stage must be a string")
		}

		step, ok := positionCmd["step"].(string)
		if !ok {
			return nil, fmt.Errorf("test_position.step must be a string")
		}

		return nil, vc.doAll(ctx, stage, step, 50)
	}

	if cmd["under-pour"] == true {
		return nil, vc.pourInspector.labelPour(ctx, vc.latestPour, underPour)
	}

	if cmd["good-pour"] == true {
		return nil, vc.pourInspector.labelPour(ctx, vc.latestPour, goodPour)
	}

	if cmd["over-pour"] == true {
		return nil, vc.pourInspector.labelPour(ctx, vc.latestPour, overPour)
	}

	if cmd["stop-pour"] == true {
		return nil, vc.CancelPour()
	}

	return nil, fmt.Errorf("need a command")
}

func (vc *VinoCart) setSampleProgress(done, total int) {
	vc.statusLock.Lock()
	defer vc.statusLock.Unlock()
	vc.sampleDone, vc.sampleTotal = done, total
	if done > 0 {
		vc.sampleError = "" // a new attempt has started
	}
}

// showSampleError keeps the progress view up after a failed attempt: progress
// back to 0 of total, and msg for the guest.
func (vc *VinoCart) showSampleError(msg string, total int) {
	vc.statusLock.Lock()
	vc.sampleDone, vc.sampleTotal, vc.sampleError = 0, total, msg
	vc.statusLock.Unlock()
	vc.setStatusIfChanged("sampling")
}

// pickupProgressTotal is how many samples the progress view counts to.
func (vc *VinoCart) pickupProgressTotal() int {
	if vc.conf.PickupNoConfirm {
		return vc.conf.pickupSamples()
	}
	return 2 * vc.conf.pickupSamples()
}

func (vc *VinoCart) setPourProgress(percent float64, known bool) {
	vc.statusLock.Lock()
	defer vc.statusLock.Unlock()
	vc.pourPercent, vc.pourKnown = math.Max(0, math.Min(100, percent)), known
}

// setStatusIfChanged sets the status only when it differs, so a status
// re-asserted on every poll is logged once.
func (vc *VinoCart) setStatusIfChanged(s string) {
	vc.statusLock.Lock()
	same := vc.status == s
	vc.statusLock.Unlock()
	if !same {
		vc.setStatus(s)
	}
}

func (vc *VinoCart) setStatus(s string) {
	vc.logger.Infof("setStatus: %v", s)
	vc.statusLock.Lock()
	defer vc.statusLock.Unlock()
	vc.status = s
	if s != "sampling" {
		vc.sampleDone, vc.sampleError = 0, ""
	}
}

func (vc *VinoCart) FullDemo(ctx context.Context) error {
	err := vc.Touch(ctx)
	if err != nil {
		return err
	}
	err = vc.PourPrep(ctx)
	if err != nil {
		return err
	}
	err = vc.Pour(ctx)
	if err != nil {
		return err
	}
	return vc.PutBack(ctx)
}

func (vc *VinoCart) Reset(ctx context.Context) error {
	defer func() {
		if err := cleanupImages(dirnameForPour(vc.latestPour)); err != nil {
			vc.logger.Errorf("failed to cleanup images: %v\n", err)
		}
	}()

	g := errgroup.Group{}

	cupHoldingStatus, err := vc.c.Gripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return err
	}
	bottleHoldingStatus, err := vc.c.BottleGripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return err
	}
	g.Go(func() error {
		var err error
		if cupHoldingStatus.IsHoldingSomething {
			err = vc.doAll(ctx, "reset", "left-holding-pre", 50)
			if err != nil {
				return err
			}

			err = vc.moveToCurrentXYAtCupHeight(ctx)
			if err != nil {
				return err
			}

			err = vc.c.Gripper.Open(ctx, nil)
			if err != nil {
				return err
			}

			time.Sleep(time.Millisecond * 500)
			err = vc.doAll(ctx, "reset", "left-holding-post", 50)
			if err != nil {
				return err
			}
		}
		return nil
	})

	g.Go(func() error {
		var err error
		if bottleHoldingStatus.IsHoldingSomething {
			err = vc.doAll(ctx, "reset", "right-holding-pre", 50)
			if err != nil {
				return err
			}

			err = vc.c.BottleGripper.Open(ctx, nil)
			if err != nil {
				return err
			}

			time.Sleep(time.Millisecond * 500)

			err = vc.doAll(ctx, "reset", "right-holding-post", 50)
			if err != nil {
				return err
			}

		}
		return nil
	})

	err2 := g.Wait()
	if err2 != nil {
		return err2
	}
	err3 := vc.doAll(ctx, "touch", "prep", 100)
	if err3 != nil {
		return err3
	}

	// Lastly, open both grippers in the case that they are fully closed (which is different than holding something)
	g.Go(func() error {
		return vc.c.Gripper.Open(ctx, nil)
	})

	g.Go(func() error {
		return vc.c.BottleGripper.Open(ctx, nil)
	})

	err4 := g.Wait()
	if err4 != nil {
		return err4
	}

	vc.logger.Info("finished resetting")
	return nil
}

func (vc *VinoCart) GrabCup(ctx context.Context) error {
	got, err := vc.c.Gripper.Grab(ctx, nil)
	if err != nil {
		return err
	}

	if !got {
		return fmt.Errorf("didn't get cup")
	}

	return vc.checkPickQuality(ctx)
}

func (vc *VinoCart) checkPickQuality(ctx context.Context) error {

	if vc.c.PickQualityService == nil {
		return nil
	}

	imgs, _, err := vc.c.Cam.Images(ctx, nil, nil)
	if err != nil {
		return err
	}

	if imgs[0].SourceName != "" && imgs[0].SourceName != "color" {
		return fmt.Errorf("bad image name [%v]", imgs[0].SourceName)
	}

	i, err := imgs[0].Image(ctx)
	if err != nil {
		return err
	}

	prepped, err := prepPickImage(i)
	if err != nil {
		return err
	}

	if vc.viamClient != nil {
		vc.logger.Infof("uploading image to dataset for cup pick quality")
		err := saveImageToDataset(ctx, vc.c.Cam.Name(), prepped, vc.viamClient.DataClient(), "683f8952383a821481d9b5c9", nil)
		if err != nil {
			vc.logger.Warnf("can't saveCupImage: %v", err)
		}
	}

	namedPrepped, err := camera.NamedImageFromImage(prepped, "", utils.MimeTypeJPEG, data.Annotations{})
	if err != nil {
		return err
	}
	cs, err := vc.c.PickQualityService.Classifications(ctx, &namedPrepped, 1, nil)
	if err != nil {
		return err
	}

	vc.logger.Infof("quality: %v", cs)

	if len(cs) != 1 {
		return fmt.Errorf("why is quality array wrong: %v", cs)
	}

	if cs[0].Label() == "good" {
		return nil
	}

	// bad pick, move

	err = vc.doAll(ctx, "touch", "bad-pick-a", 50)
	if err != nil {
		return err
	}

	err = vc.c.Gripper.Open(ctx, nil)
	if err != nil {
		return err
	}

	err = vc.doAll(ctx, "touch", "bad-pick-b", 50)
	if err != nil {
		return err
	}

	return fmt.Errorf("bad pick %v", cs[0])
}

func saveImageToDatasetFromCamera(ctx context.Context, cam camera.Camera, dataClient *app.DataClient, dataSetId string) error {
	imgs, _, err := cam.Images(ctx, nil, nil)
	if err != nil {
		return err
	}
	i, err := imgs[0].Image(ctx)
	if err != nil {
		return err
	}
	return saveImageToDataset(ctx, cam.Name(), i, dataClient, dataSetId, nil)
}

func saveImageToDataset(ctx context.Context, component resource.Name, img image.Image, dataClient *app.DataClient, dataSetId string, tags []string) error {
	pid := os.Getenv("VIAM_MACHINE_PART_ID")
	if pid == "" {
		return fmt.Errorf("VIAM_MACHINE_PART_ID not defined")
	}

	data, err := encodePNG(img)
	if err != nil {
		return err
	}

	ct := component.API.String()
	cn := component.ShortName()
	pngString := "png"

	opts := app.FileUploadOptions{
		ComponentType: &ct,
		ComponentName: &cn,
		FileExtension: &pngString,
		Tags:          tags,
	}

	id, err := dataClient.FileUploadFromBytes(ctx, pid, data, &opts)
	if err != nil {
		return err
	}

	err = dataClient.AddBinaryDataToDatasetByIDs(ctx, []string{id}, dataSetId)
	if err != nil {
		return err
	}

	return nil
}

func (vc *VinoCart) Touch(ctx context.Context) error {
	vc.setStatus("looking")

	err := vc.Reset(ctx)
	if err != nil {
		return err
	}

	// Several samples, not one: the pickup point is the median of the samples
	// that agree (see LocateCup).
	target, err := vc.LocateCup(ctx, true)
	if err != nil {
		return err
	}

	return vc.pickUpCup(ctx, target)
}

// pickUpCup approaches and grabs the cup at target. The arms must already be
// parked out of the way (Reset).
func (vc *VinoCart) pickUpCup(ctx context.Context, target *cupTarget) error {
	vc.setStatus("picking")
	vc.logger.Infof("picking cup at (%0.1f, %0.1f): %v", target.Center.X, target.Center.Y, target.Consensus)

	// -- setup world frame

	obstacles := []*referenceframe.GeometriesInFrame{}
	// The cup geometry is labeled "cup" to avoid "unnamedWorldStateGeometry" collisions.
	cupGeom, err := vc.cupObstacle(target.Center)
	if err != nil {
		return err
	}
	obstacles = append(obstacles, referenceframe.NewGeometriesInFrame("world", []spatialmath.Geometry{cupGeom}))
	vc.logger.Infof("add cup as obstacle %v", cupGeom)

	worldState, err := referenceframe.NewWorldState(obstacles, nil)
	if err != nil {
		return err
	}

	// -- approach

	var o *spatialmath.OrientationVectorDegrees

	choices := []*spatialmath.OrientationVectorDegrees{
		{OX: 1, Theta: 180},
		{OY: 1, Theta: 180},
		{OX: .5, OY: 1, Theta: 180},
		{OX: 1, OY: 1, Theta: 180},
		{OX: 1, OY: -1, Theta: 180},
		{OY: -1, Theta: 180},
		{OX: -.5, OY: -1, Theta: 180},
	}

	approaches := []*referenceframe.PoseInFrame{}

	for _, tryO := range choices {
		goToPose := vc.getApproachPoint(target.Center, 100, tryO)
		approaches = append(approaches, goToPose)
		vc.logger.Infof("trying to move to %v", goToPose.Pose())

		_, err2 := vc.c.Motion.Move(
			ctx,
			motion.MoveReq{
				ComponentName: vc.c.Gripper.Name().ShortName(),
				Destination:   goToPose,
				WorldState:    worldState,
				Extra:         planTagExtra("touch-approach"),
			},
		)

		if err2 != nil {
			vc.logger.Debugf("error: %v", err2)
		}

		if err2 == nil {
			err = nil
			o = tryO
			break
		} else if err == nil {
			err = err2
		}
	}

	if vc.conf.Handoff && err != nil {

		err2 := vc.handoffCupBottleToCupArm(ctx, approaches, choices, target, worldState)
		if err2 == nil {
			return nil
		}

		return multierr.Combine(err, err2)
	}

	if err != nil {
		return err
	}

	// ---- go to pick up
	err = SetXarmSpeed(ctx, vc.c.Arm, 25, 25)
	if err != nil {
		return err
	}

	goToPose := vc.getApproachPoint(target.Center, gripperToCupCenterHack, o)
	vc.logger.Infof("going to move to %v", goToPose)

	err = moveWithLinearConstraint(ctx, vc.c.Motion, vc.c.Gripper.Name(), goToPose, "touch-pickup")
	if err != nil {
		return err
	}

	return vc.GrabCup(ctx)
}

func (vc *VinoCart) handoffCupBottleToCupArm(
	ctx context.Context,
	approaches []*referenceframe.PoseInFrame,
	choices []*spatialmath.OrientationVectorDegrees,
	target *cupTarget,
	worldState *referenceframe.WorldState,
) error {
	for idx, goToPose := range approaches {
		vc.logger.Infof("trying to move (2) to %v", goToPose.Pose())

		_, err := vc.c.Motion.Move(
			ctx,
			motion.MoveReq{
				ComponentName: vc.c.BottleGripper.Name().ShortName(),
				Destination:   goToPose,
				WorldState:    worldState,
				Extra:         planTagExtra("handoff-approach"),
			},
		)
		if err != nil {
			vc.logger.Infof("error (2): %v", err)
			continue
		}

		// we found a path!

		goToPose = vc.getApproachPoint(target.Center, gripperToCupCenterHack, choices[idx])
		vc.logger.Infof("going to move (2) to %v", goToPose)

		err = moveWithLinearConstraint(ctx, vc.c.Motion, vc.c.BottleGripper.Name(), goToPose, "handoff-pickup")
		if err != nil {
			return err
		}

		got, err := vc.c.BottleGripper.Grab(ctx, nil)
		if err != nil {
			return err
		}
		if !got {
			return fmt.Errorf("didn't grab cup from bottlegripper")
		}

		// move to known spot
		goToPose = vc.getApproachPoint(target.Center, 150, choices[idx])
		err = moveWithLinearConstraint(ctx, vc.c.Motion, vc.c.BottleGripper.Name(), goToPose, "handoff-lift")
		if err != nil {
			return err
		}

		// release
		err = vc.c.BottleGripper.Open(ctx, nil)
		if err != nil {
			return err
		}

		// backup
		goToPose = vc.getApproachPoint(target.Center, 250, choices[idx])
		err = moveWithLinearConstraint(ctx, vc.c.Motion, vc.c.BottleGripper.Name(), goToPose, "handoff-backup")
		if err != nil {
			return err
		}

		return vc.Touch(ctx)
	}
	return fmt.Errorf("no path for handoff")
}

// getApproachPoint is deltaLinear mm back from the cup center c along o, at
// cup grip height.
func (vc *VinoCart) getApproachPoint(c r3.Vector, deltaLinear float64, o *spatialmath.OrientationVectorDegrees) *referenceframe.PoseInFrame {
	p := touch.GetApproachPoint(c, deltaLinear, o)
	p.Z = vc.conf.CupHeight - vc.conf.cupGripHeightOffset()

	return referenceframe.NewPoseInFrame(
		"world",
		spatialmath.NewPose(p, o),
	)
}

func (vc *VinoCart) getPositions(stage, step string) ([][]toggleswitch.Switch, error) {
	steps, ok := vc.c.Positions[stage]
	if !ok {
		return nil, fmt.Errorf("no stage %s", stage)
	}
	positions, ok := steps[step]
	if !ok {
		return nil, fmt.Errorf("no step [%s] in stage [%s]", step, stage)
	}
	return positions, nil
}

func (vc *VinoCart) DoAll(ctx context.Context, stage, step string) error {
	return vc.doAll(ctx, stage, step, 50)
}

func (vc *VinoCart) doAll(ctx context.Context, stage, step string, speedAndAccelBothArm float64) error {
	err := SetXarmSpeed(ctx, vc.c.Arm, speedAndAccelBothArm, speedAndAccelBothArm)
	if err != nil {
		return err
	}

	err = SetXarmSpeed(ctx, vc.c.BottleArm, speedAndAccelBothArm, speedAndAccelBothArm)
	if err != nil {
		return err
	}

	positions, err := vc.getPositions(stage, step)
	if err != nil {
		return err
	}

	for _, xxx := range positions {
		err := vc.goTo(ctx, xxx...)
		if err != nil {
			return err
		}
	}
	return nil
}

func (vc *VinoCart) PourPrepGrab(ctx context.Context) error {
	positions, err := vc.c.BottleArm.JointPositions(ctx, nil)
	if err != nil {
		return err
	}

	orig := positions[0]

	vc.logger.Infof("pourPrepGrab orig: %v", orig)
	positions[0] -= utils.DegToRad(2)
	vc.logger.Infof("pourPrepGrab hack: %v", positions[0])

	err = vc.c.BottleArm.MoveToJointPositions(ctx, positions, nil)
	if err != nil {
		return err
	}

	time.Sleep(50 * time.Millisecond)

	gotTheBottle, err := vc.c.BottleGripper.Grab(ctx, nil)
	if err != nil {
		return err
	}

	time.Sleep(50 * time.Millisecond)

	positions[0] = orig
	positions[5] -= .3 // tilt bottle to increase friction

	err = vc.c.BottleArm.MoveToJointPositions(ctx, positions, nil)
	if err != nil {
		return err
	}

	if !gotTheBottle {
		return fmt.Errorf("didn't grab the bottle")
	}

	return nil
}

func (vc *VinoCart) PourPrep(ctx context.Context) error {
	vc.setStatus("prepping")
	holdingStatus, err := vc.c.Gripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return err
	}
	if !holdingStatus.IsHoldingSomething {
		return fmt.Errorf("gripper %v is not holding cup", vc.c.Gripper.Name())
	}

	err = vc.doAll(ctx, "pour_prep", "prep-grab", 80)
	if err != nil {
		return err
	}

	err = vc.doAll(ctx, "pour_prep", "right-grab", 80)
	if err != nil {
		return err
	}

	err = vc.PourPrepGrab(ctx)
	if err != nil {
		return err
	}

	err = vc.doAll(ctx, "pour_prep", "post-grab", 50)
	if err != nil {
		return err
	}

	return nil
}

func (vc *VinoCart) goTo(ctx context.Context, poss ...toggleswitch.Switch) error {
	if len(poss) == 0 {
		return nil
	}

	if len(poss) == 1 {
		return poss[0].SetPosition(ctx, 2, nil)
	}

	var errorLock sync.Mutex
	errors := []error{}

	wg := sync.WaitGroup{}

	for _, p := range poss {
		wg.Add(1)
		go func(pp toggleswitch.Switch) {
			defer wg.Done()
			err := pp.SetPosition(ctx, 2, nil)
			if err != nil {
				errorLock.Lock()
				errors = append(errors, err)
				errorLock.Unlock()
			}
		}(p)

	}

	wg.Wait()

	return multierr.Combine(errors...)
}

func (vc *VinoCart) moveToCurrentXYAtCupHeight(ctx context.Context) error {
	cur, err := vc.c.Motion.GetPose(ctx, vc.conf.GripperName, "world", vc.pourExtraFrames, nil)
	if err != nil {
		return err
	}

	cur = referenceframe.NewPoseInFrame(
		cur.Parent(),
		spatialmath.NewPose(r3.Vector{
			X: cur.Pose().Point().X,
			Y: cur.Pose().Point().Y,
			Z: vc.conf.CupHeight - vc.conf.cupGripHeightOffset(),
		}, cur.Pose().Orientation()))

	_, err = vc.c.Motion.Move(
		ctx,
		motion.MoveReq{
			ComponentName: vc.conf.GripperName,
			Destination:   cur,
			Extra:         planTagExtra("descend-cup-height"),
		},
	)
	return err
}

func (vc *VinoCart) PourGlassFindCroppedRect(ctx context.Context) (*image.Rectangle, error) {
	detections, err := vc.c.PourGlassFindService.DetectionsFromCamera(ctx, "", nil)
	if err != nil {
		return nil, err
	}

	if len(detections) == 0 {
		return nil, fmt.Errorf("did not find glass to monitor pour")
	}

	return detections[0].BoundingBox(), nil
}

func (vc *VinoCart) PourGlassFindCroppedImage(ctx context.Context, r *image.Rectangle) (image.Image, error) {

	imgs, _, err := vc.c.GlassPourCam.Images(ctx, nil, nil)
	if err != nil {
		return nil, err
	}

	img, err := imgs[0].Image(ctx)
	if err != nil {
		return nil, err
	}

	lazy, ok := img.(*rimage.LazyEncodedImage)
	if ok {
		img, err = lazy.DecodedImage()
		if err != nil {
			return nil, err
		}
	}

	return img.(subImager).SubImage(*r), nil
}

type subImager interface {
	SubImage(r image.Rectangle) image.Image
}

func (vc *VinoCart) GetGlassPourCamImage(ctx context.Context, box *image.Rectangle, loopNumber int) (image.Image, string, error) {
	img, err := vc.PourGlassFindCroppedImage(ctx, box)
	if err != nil {
		return nil, "", err
	}

	fn := ""
	if loopNumber >= 0 {
		fn, err = saveImage(img, dirnameForPour(vc.latestPour), loopNumber)
		if err != nil {
			return nil, "", err
		}
	}

	return img, fn, nil
}

func (vc *VinoCart) Pour(ctx context.Context) error {
	return vc.pour(ctx, false)
}

// PourMax runs the pour with vision detection bypassed. When forward tilt
// finishes, the bottle is pulled back immediately (no 15s post-tilt hold).
func (vc *VinoCart) PourMax(ctx context.Context) error {
	return vc.pour(ctx, true)
}

func (vc *VinoCart) pour(ctx context.Context, simulateNoVision bool) error {
	vc.setPourProgress(0, false)
	vc.setStatus("pouring")

	isHoldingCup, err := vc.c.Gripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return err
	}
	if !isHoldingCup.IsHoldingSomething {
		return fmt.Errorf("gripper %v is not holding a cup", vc.c.Gripper.Name())
	}

	isHoldingBottle, err := vc.c.BottleGripper.IsHoldingSomething(ctx, nil)
	if err != nil {
		return err
	}
	if !isHoldingBottle.IsHoldingSomething {
		return fmt.Errorf("bottle gripper %v is not holding bottle", vc.c.BottleGripper.Name())
	}

	err = SetXarmSpeed(ctx, vc.c.Arm, 50, 50)
	if err != nil {
		return err
	}
	err = SetXarmSpeed(ctx, vc.c.BottleArm, 50, 50)
	if err != nil {
		return err
	}
	positions, err := vc.getPositions("pour", "prep")
	if err != nil {
		return err
	}
	err = vc.goTo(ctx, positions[0]...)
	if err != nil {
		return err
	}

	// Dynamic alignment: move bottle-top to cup-top + gap (replaces arm-pour-right-pos0)
	// Uses armplanning.PlanMotion (right arm only) to avoid gripper-vs-gripper collision checks
	cupTransforms := []*referenceframe.LinkInFrame{vc.cupTop}
	cupTarget, err := vc.c.Motion.GetPose(ctx, cupTopName, "world", cupTransforms, nil)
	if err != nil {
		return fmt.Errorf("failed to get cup-top pose: %w", err)
	}
	bottleTopNow, err := vc.c.Motion.GetPose(ctx, bottleName, "world", vc.pourExtraFrames, nil)
	if err != nil {
		return fmt.Errorf("failed to get bottle-top pose: %w", err)
	}
	gapOffset := r3.Vector{Z: 50}
	alignTarget := referenceframe.NewPoseInFrame("world",
		spatialmath.NewPose(cupTarget.Pose().Point().Add(gapOffset), bottleTopNow.Pose().Orientation()),
	)
	vc.logger.Infof("aligning bottle-top to: %v", alignTarget.Pose())

	alignFs, err := touch.FrameSystemWithSomeParts(ctx, vc.c.Rfs, []string{vc.conf.BottleArm, vc.conf.BottleGripper}, vc.pourExtraFrames)
	if err != nil {
		return fmt.Errorf("failed to build align frame system: %w", err)
	}
	alignJoints, err := vc.c.BottleArm.JointPositions(ctx, nil)
	if err != nil {
		return err
	}
	alignReq := &armplanning.PlanRequest{
		FrameSystem: alignFs,
		Goals: []*armplanning.PlanState{
			armplanning.NewPlanState(referenceframe.FrameSystemPoses{bottleName: alignTarget}, nil),
		},
		StartState: armplanning.NewPlanState(nil, referenceframe.FrameSystemInputs{
			vc.conf.BottleArm: alignJoints,
		}),
	}
	alignPlan, _, err := armplanning.PlanMotion(ctx, vc.logger, alignReq)
	if err != nil {
		return fmt.Errorf("failed to plan bottle alignment: %w", err)
	}
	for i, step := range alignPlan.Trajectory() {
		vc.logger.Infof("[bottle-to-cup-align] plan step %d: %v", i, step[vc.conf.BottleArm])
	}
	if len(alignPlan.Trajectory()) != 2 {
		return fmt.Errorf("[bottle-to-cup-align] unexpected trajectory length (%d)", len(alignPlan.Trajectory()))
	}
	const maxAlignTries = 5
	var lastErr error
	for try := 1; try <= maxAlignTries; try++ {
		alignGoalJoints := alignPlan.Trajectory()[1][vc.conf.BottleArm]
		alignL2 := referenceframe.InputsL2Distance(alignJoints, alignGoalJoints)
		vc.logger.Infof("[bottle-to-cup-align][try %d] InputsL2Distance: %v", try, alignL2)
		if alignL2 > 1.3 {
			if mkErr := os.MkdirAll(planDir, 0o755); mkErr != nil {
				vc.logger.Errorf("[bottle-to-cup-align][try %d] failed to create %s: %v", try, planDir, mkErr)
			}
			fn := fmt.Sprintf("%s/align-plan-bad-try-%d-%d.json", planDir, try, time.Now().Unix())
			debugErr := alignReq.WriteToFile(fn)
			if debugErr != nil {
				vc.logger.Errorf("[bottle-to-cup-align][try %d] failed to write debug: %v", try, debugErr)
			} else {
				vc.logger.Warnf("[bottle-to-cup-align][try %d] debug written to %s", try, fn)
			}
			lastErr = fmt.Errorf("[bottle-to-cup-align][try %d] pos too far: %v", try, alignL2)
			// On all but the final try, replan
			if try < maxAlignTries {
				vc.logger.Warnf("[bottle-to-cup-align][try %d] L2 too high, replanning...", try)
				alignPlan, _, err = armplanning.PlanMotion(ctx, vc.logger, alignReq)
				if err != nil {
					return fmt.Errorf("failed to replan bottle alignment on try %d: %w", try, err)
				}
				continue
			} else {
				return lastErr
			}
		}
		vc.logger.Infof("[bottle-to-cup-align][try %d] moving bottle arm to align with cup target", try)
		err = vc.c.BottleArm.MoveToJointPositions(ctx, alignGoalJoints, nil)
		if err != nil {
			lastErr = fmt.Errorf("failed to align bottle to cup on try %d: %w", try, err)
			continue
		}
		// Success!
		lastErr = nil
		break
	}
	if lastErr != nil {
		return lastErr
	}

	pp, err := vc.SetupPourPositions(ctx)
	if err != nil {
		return err
	}

	time.Sleep(500 * time.Millisecond)

	loopNumber := 0
	start := time.Now()
	vc.latestPour = start
	if err := os.Mkdir(dirnameForPour(vc.latestPour), 0o755); err != nil {
		return err
	}

	if simulateNoVision {
		vc.logger.Warn("*** pour-max: vision detection BYPASSED ***")
	} else if vc.conf.UseGlassFullnessMLModel {
		vc.logger.Info("*** using glass fullness ml model ***")
	} else {
		vc.logger.Info("*** using image delta logic ***")
		vc.setPourProgress(0, true)
	}
	var pd *pourDetector

	// Single stop signal for the pour monitor. Vision (with grace), tilt
	// completion, and the absolute timeout all call requestStop; the first
	// wins. Leaving the monitor always hits the defer that cancelPour + returns the bottle.
	const pourTimeout = 15 * time.Second
	const pourGraceAfterDetect = time.Second

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	var visionFired atomic.Bool
	requestStop := func(reason string) {
		stopOnce.Do(func() {
			vc.logger.Infof("pour stop: %s", reason)
			close(stopCh)
		})
	}
	timeoutTimer := time.AfterFunc(pourTimeout, func() {
		requestStop("timeout")
	})
	defer timeoutTimer.Stop()

	// Forward tilt finished: if vision never fired, stop immediately (no post-tilt hold).
	onForwardTiltDone := func() {
		if !visionFired.Load() {
			requestStop("tilt complete without motion")
		}
	}

	pourContext, cancelPour := context.WithCancel(ctx)
	vc.cancelPour = cancelPour
	wg := sync.WaitGroup{}
	wg.Add(1)

	if vc.viamClient != nil && vc.c.GlassPourCam != nil {
		vc.logger.Infof("uploading image to dataset for cup finding")
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := saveImageToDatasetFromCamera(context.Background(), vc.c.GlassPourCam, vc.viamClient.DataClient(), "683d1210c83b3f3823ec70ff")
			if err != nil {
				vc.logger.Errorf("error saving cup cam to data set: %v", err)
			}
		}()
	}

	go func() {
		defer wg.Done()
		err := vc.doPourMotion(ctx, pourContext, pp, onForwardTiltDone)
		if err != nil {
			vc.logger.Infof("error pouring: %v", err)
		}
	}()

	defer func() {
		cancelPour()
		wg.Wait() // this goes back down

		SetXarmSpeedLog(ctx, vc.c.BottleArm, 50, 50, vc.logger)

		err := vc.doAll(ctx, "pour", "finish", 50)
		if err != nil {
			vc.logger.Infof("error in pour cleanup: %v", err)
		}
	}()

	// pour-max: same stop path, no vision source — only tilt-complete or timeout.
	if simulateNoVision {
		<-stopCh
		return nil
	}

	box, err := vc.PourGlassFindCroppedRect(ctx)
	if err != nil {
		return err
	}

	vc.logger.Infof("got box for crop %v", box)

	for {
		select {
		case <-stopCh:
			return nil
		default:
		}

		loopStart := time.Now()

		img, fn, err := vc.GetGlassPourCamImage(ctx, box, loopNumber)
		if err != nil {
			return err
		}

		if vc.conf.UseGlassFullnessMLModel {
			isGoodPour, err := vc.pourInspector.checkGoodPour(ctx, img)
			if err != nil {
				return err
			}
			if isGoodPour && visionFired.CompareAndSwap(false, true) {
				vc.logger.Infof(" **** good pour detected *** ")
				vc.setPourProgress(100, true)
				// Keep pouring briefly so the cup finishes filling.
				time.AfterFunc(pourGraceAfterDetect, func() {
					requestStop("vision grace")
				})
			}
		} else {
			if pd == nil {
				pd = newPourDetector(img)
			} else {
				delta, _ := pd.differentDebug(img)
				deltaMax := vc.conf.glassPourMotionThreshold()
				vc.logger.Infof("fn: %v delta: %0.2f (%f)", fn, delta, deltaMax)
				if !visionFired.Load() && deltaMax > 0 {
					vc.setPourProgress(100*delta/deltaMax, true)
				}
				if delta >= deltaMax && visionFired.CompareAndSwap(false, true) {
					vc.logger.Infof(" **** motion detected *** ")
					vc.setPourProgress(100, true)
					// Keep pouring briefly so the cup finishes filling.
					time.AfterFunc(pourGraceAfterDetect, func() {
						requestStop("vision grace")
					})
				}
			}
		}

		sleepTime := (100 * time.Millisecond) - time.Since(loopStart)
		if sleepTime < 0 {
			sleepTime = 0
		}
		select {
		case <-stopCh:
			return nil
		case <-time.After(sleepTime):
		}
		loopNumber++
	}
}

func (vc *VinoCart) CancelPour() error {
	if vc.cancelPour == nil {
		return fmt.Errorf("no pour in progress")
	}

	vc.logger.Info("CancelPour called - canceling pour")
	vc.cancelPour()
	return nil
}

func saveImage(img image.Image, dirName string, loopNumber int) (string, error) {
	fn := fmt.Sprintf("img-%02d.png", loopNumber)
	p := filepath.Join(dirName, fn)

	file, err := os.Create(p)
	if err != nil {
		return fn, fmt.Errorf("couldn't create filename %w", err)
	}
	defer func() { _ = file.Close() }()
	return p, png.Encode(file, img)
}

func (vc *VinoCart) PutBack(ctx context.Context) error {
	vc.setStatus("placing")
	err := vc.doAll(ctx, "put-back", "before-open", 50)
	if err != nil {
		return err
	}

	err = vc.moveToCurrentXYAtCupHeight(ctx)
	if err != nil {
		return err
	}

	err = vc.c.BottleGripper.Open(ctx, nil)
	if err != nil {
		return err
	}

	err = vc.c.Gripper.Open(ctx, nil)
	if err != nil {
		return err
	}

	time.Sleep(time.Millisecond * 500)

	return vc.doAll(ctx, "put-back", "post-open", 100)
}

func (vc *VinoCart) PourMotionDemo(ctx context.Context, pp *PourPositions) error {
	err := SetXarmSpeed(ctx, vc.c.BottleArm, 75, 75)
	if err != nil {
		return err
	}

	err = vc.doAll(ctx, "pour", "prep", 75)
	if err != nil {
		return err
	}

	pourContext, cancel := context.WithCancel(ctx)
	wg := sync.WaitGroup{}
	wg.Add(1)

	go func() {
		defer wg.Done()
		err := vc.doPourMotion(ctx, pourContext, pp, nil)
		if err != nil {
			vc.logger.Infof("eliot: %v", err)
		}
	}()

	time.Sleep(2 * time.Second)

	vc.logger.Infof("cancel called")
	cancel()

	wg.Wait()
	vc.logger.Infof("wait done")

	return nil
}

// onForwardTiltDone is called after the forward tilt trajectory finishes
// successfully (nil if the caller does not care). The pour monitor uses it to
// request a stop when vision never fires.
func (vc *VinoCart) doPourMotion(ctx, pourContext context.Context, pp *PourPositions, onForwardTiltDone func()) error {
	err := SetXarmSpeed(ctx, vc.c.BottleArm, 20, 50)
	if err != nil {
		return err
	}
	defer SetXarmSpeedLog(ctx, vc.c.BottleArm, 50, 50, vc.logger)

	err = vc.c.BottleArm.MoveThroughJointPositions(pourContext, pp.joints, nil, nil)

	if err != nil && err != context.Canceled && pourContext.Err() != context.Canceled {
		return err
	}

	if onForwardTiltDone != nil && err == nil {
		onForwardTiltDone()
	}

	// After moving through all joint positions, we wait for the caller to signal that the pour has been completed
	<-pourContext.Done()

	vc.logger.Infof("going back down")

	cur, err := vc.c.Motion.GetPose(ctx, bottleName, "world", vc.pourExtraFrames, nil)
	if err != nil {
		return err
	}

	err = SetXarmSpeed(ctx, vc.c.BottleArm, 100, 100)
	if err != nil {
		return err
	}

	posesToDo := [][]referenceframe.Input{}

	for i := len(pp.poses) - 1; i >= 0; i-- {
		if cur.Pose().Orientation().OrientationVectorDegrees().OZ > pp.poses[i].Pose().Orientation().OrientationVectorDegrees().OZ {
			continue
		}

		posesToDo = append(posesToDo, pp.joints[i])
	}

	return vc.c.BottleArm.MoveThroughJointPositions(ctx, posesToDo, nil, nil)
}

type PourPositions struct {
	joints [][]referenceframe.Input
	poses  []*referenceframe.PoseInFrame
}

func (vc *VinoCart) SetupPourPositions(ctx context.Context) (*PourPositions, error) {
	myFs, err := touch.FrameSystemWithSomeParts(ctx, vc.c.Rfs, []string{vc.conf.BottleArm, vc.conf.BottleGripper}, vc.pourExtraFrames)
	if err != nil {
		return nil, err
	}

	startJoints, err := vc.c.BottleArm.JointPositions(ctx, nil)
	if err != nil {
		return nil, err
	}
	vc.logger.Infof("setupPourPositions startJoints (current): %v", startJoints)

	bottleTopNow, err := vc.c.Motion.GetPose(ctx, bottleName, "world", vc.pourExtraFrames, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get bottle-top pose: %w", err)
	}
	bottleStart := bottleTopNow.Pose()
	vc.logger.Infof("bottleStart (current bottle-top in world): %v", bottleStart)

	o := bottleStart.Orientation().OrientationVectorDegrees()

	joints := [][]referenceframe.Input{}
	poses := []*referenceframe.PoseInFrame{}

	pDelta := r3.Vector{}
	for o.OZ > -.5 {
		goalPose := referenceframe.NewPoseInFrame("world",
			spatialmath.NewPose(
				bottleStart.Point().Add(pDelta),
				o,
			),
		)

		vc.logger.Infof(" next: %v", goalPose.Pose())

		vc.logger.Infof("myFs %v", myFs)

		req := &armplanning.PlanRequest{
			FrameSystem: myFs,
			Goals: []*armplanning.PlanState{
				armplanning.NewPlanState(referenceframe.FrameSystemPoses{bottleName: goalPose}, nil),
			},
			StartState: armplanning.NewPlanState(nil, referenceframe.FrameSystemInputs{
				vc.conf.BottleArm: startJoints,
			}),
		}
		plan, _, err := armplanning.PlanMotion(ctx, vc.logger, req)
		if err != nil {
			return nil, fmt.Errorf("can't plan pour prep: %w", err)
		}

		for i, step := range plan.Trajectory() {
			vc.logger.Infof("[pour-tilt] plan step %d: %v", i, step[vc.conf.BottleArm])
		}
		if len(plan.Trajectory()) != 2 {
			return nil, fmt.Errorf("why is plan wrong (%d)\n %v", len(plan.Trajectory()), plan)
		}

		myJoints := plan.Trajectory()[1][vc.conf.BottleArm]
		vc.logger.Infof("joints %v", myJoints)

		if len(joints) > 0 {
			d := referenceframe.InputsL2Distance(startJoints, myJoints)
			vc.logger.Infof("\t InputsL2Distance: %v", d)
			if d > 0.2 {
				if mkErr := os.MkdirAll(planDir, 0o755); mkErr != nil {
					vc.logger.Errorf("failed to create %s: %v", planDir, mkErr)
				}
				fn := fmt.Sprintf("%s/pour-plan-bad-%d.json", planDir, time.Now().Unix())
				if writeErr := req.WriteToFile(fn); writeErr != nil {
					vc.logger.Errorf("failed to write pour debug: %v", writeErr)
				}
				return nil, fmt.Errorf("pourPlan pos too far %v, written to: %s", d, fn)
			}
		}

		poses = append(poses, goalPose)
		joints = append(joints, myJoints)
		startJoints = myJoints

		o.OZ -= .05
		pDelta.Z -= 1.0
		pDelta.Y -= .5
		pDelta.X += .5

	}

	if len(joints) != len(poses) {
		panic("Wtf")
	}

	return &PourPositions{joints: joints, poses: poses}, nil
}

func moveWithLinearConstraint(ctx context.Context, m motion.Service, n resource.Name, p *referenceframe.PoseInFrame, planTag string) error {
	_, err := m.Move(
		ctx,
		motion.MoveReq{
			ComponentName: n.ShortName(),
			Destination:   p,
			Constraints:   &LinearConstraint,
			Extra:         planTagExtra(planTag),
		},
	)
	return err
}

// FindCups reads one sample of the SAM3 merged cup cloud. Pickup uses
// LocateCup, which takes several samples.
// Dim validation is logged (and labeled on the cup-detection service for the UI)
// but does not gate pickup: a tuned/partial cloud should still be graspable.
func (vc *VinoCart) FindCups(ctx context.Context) ([]*viz.Object, error) {
	cloud, err := vc.c.CroppedCupCamera.NextPointCloud(ctx, nil)
	if err != nil {
		if isNoCupError(err) {
			return nil, nil
		}
		return nil, err
	}
	if cloud == nil || cloud.Size() == 0 {
		return nil, nil
	}
	obj, err := viz.NewObjectWithLabel(cloud, "cup", nil)
	if err != nil {
		return nil, err
	}
	// Log dimensions against cart cup height/width (same AnalyzeObject as UI).
	analysis := AnalyzeObject(obj, vc.conf.CupHeight, vc.conf.cupWidth(), 25)
	if vc.logger != nil {
		md := obj.MetaData()
		c := md.Center()
		vc.logger.Infof("FindCups center: (%0.1f, %0.1f, %0.1f) height: %0.2f delta: %0.2f (%v) width: %0.2f delta: %0.2f (%v) valid=%v",
			c.X, c.Y, c.Z,
			analysis.Height, analysis.HeightDelta, analysis.HeightPass,
			analysis.Width, analysis.WidthDelta, analysis.WidthPass, analysis.Valid)
	}
	return []*viz.Object{obj}, nil
}
