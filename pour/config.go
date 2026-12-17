package pour

import (
	"fmt"
	"time"

	"go.viam.com/rdk/components/arm"
	"go.viam.com/rdk/components/camera"
	"go.viam.com/rdk/components/gripper"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/resource"
	"go.viam.com/rdk/robot/framesystem"
	"go.viam.com/rdk/services/motion"
	"go.viam.com/rdk/services/vision"
)

type ConfigStatePostions map[string][][]string

func (csp ConfigStatePostions) All() []string {
	x := []string{}
	for _, aa := range csp {
		for _, bb := range aa {
			x = append(x, bb...)
		}
	}
	return x
}

func (csp ConfigStatePostions) setup(deps resource.Dependencies) (StagePositions, error) {
	m := map[string][][]toggleswitch.Switch{}
	for k, s := range csp { // stage name
		a := [][]toggleswitch.Switch{}
		for _, aa := range s { // parallel set 1
			b := []toggleswitch.Switch{}
			for _, bb := range aa { // actual pos
				sss, err := toggleswitch.FromProvider(deps, bb)
				if err != nil {
					return nil, err
				}
				b = append(b, sss)
			}
			a = append(a, b)
		}

		m[k] = a
	}
	return m, nil
}

type Config struct {
	ArmName     string `json:"arm_name"`
	CameraName  string `json:"camera_name"`
	GripperName string `json:"gripper_name"`

	GlassPourCam             string  `json:"glass_pour_cam"`
	GlassPourMotionThreshold float64 `json:"glass_pour_motion_threshold"`

	// CroppedCupCamera is the SAM3 merged-cup camera. FindCups logs returned
	// clouds against cup_height/cup_width but does not gate on them.
	CroppedCupCamera string `json:"cropped_cup_camera"`

	Positions map[string]ConfigStatePostions

	BottleGripper string `json:"bottle_gripper"`
	BottleArm     string `json:"bottle_arm"`

	Handoff bool

	// cup and bottle params, required
	BottleHeight float64 `json:"bottle_height"`
	CupHeight    float64 `json:"cup_height"`
	CupWidth     float64 `json:"cup_width"`

	// optional offset for gripper height when grabbing/placing cup
	CupGripHeightOffset float64 `json:"cup_grip_height_offset"`

	PickQualityService   string `json:"pick_quality_service"`
	PourGlassFindService string `json:"pour_glass_find_service"`
	GlassFullnessService string `json:"glass_fullness_service"`

	// Loop starts the cart running on its own: it watches the cup camera and,
	// once the samples agree on a glass, picks it up, pours and puts it back
	// with no button press. It can also be toggled with the "loop" command.
	Loop bool `json:"loop"`

	// PickupSamples is how many cup-camera samples are taken before a pickup
	// (default 5). If they disagree, the same number again is taken.
	PickupSamples int `json:"pickup_samples"`
	// PickupMaxDeviationMM is how far (XY, mm) a sample may sit from the median
	// pickup point and still count as agreeing (default 10).
	PickupMaxDeviationMM float64 `json:"pickup_max_deviation_mm"`
	// PickupMaxWidthMM is the widest cup cloud (mean of X and Y extents, mm)
	// still taken as a glass alone (default 1.65 x cup_width). Wider samples
	// (a hand, or depth still settling after the glass is set down) are not
	// used for the pickup point.
	PickupMaxWidthMM float64 `json:"pickup_max_width_mm"`
	// PickupMinHeightMM is the shortest cup cloud still taken as the whole
	// glass (default 0.75 x cup_height). Shorter samples are part of the glass
	// and their center is off, so they are not used for the pickup point.
	PickupMinHeightMM float64 `json:"pickup_min_height_mm"`
	// PickupMaxShapeDeviationMM is how far (mm) an agreeing sample's height and
	// width may each be from the agreeing samples' medians (default 20).
	PickupMaxShapeDeviationMM float64 `json:"pickup_max_shape_deviation_mm"`
	// PickupNoConfirm skips the confirming batch: by default, once the samples
	// agree, one more batch must find the glass in the same place before the
	// arm moves, so a glass that was just set down has settled.
	PickupNoConfirm bool `json:"pickup_no_confirm"`
	// PickupSampleIntervalMS is the pause between samples (default 100).
	PickupSampleIntervalMS int `json:"pickup_sample_interval_ms"`

	UseGlassFullnessMLModel bool `json:"use_glass_fullness_model"`
}

func (cfg *Config) Validate(path string) ([]string, []string, error) {
	deps := []string{motion.Named("builtin").String()}

	if cfg.PickQualityService != "" {
		deps = append(deps, cfg.PickQualityService)
	}

	if cfg.PourGlassFindService != "" {
		deps = append(deps, cfg.PourGlassFindService)
	}

	if cfg.GlassFullnessService != "" {
		deps = append(deps, cfg.GlassFullnessService)
	}

	if cfg.ArmName == "" {
		return nil, nil, fmt.Errorf("need an arm name")
	}
	deps = append(deps, cfg.ArmName)

	if cfg.GripperName == "" {
		return nil, nil, fmt.Errorf("need a gripper name")
	}
	deps = append(deps, cfg.GripperName)

	if cfg.CameraName == "" {
		return nil, nil, fmt.Errorf("need a camera name")
	}
	deps = append(deps, cfg.CameraName)

	if cfg.BottleHeight == 0 {
		return nil, nil, fmt.Errorf("bottle_height cannot be unset")
	}
	if cfg.CupHeight == 0 {
		return nil, nil, fmt.Errorf("cup_height cannot be unset")
	}

	optionals := []string{}

	if cfg.CroppedCupCamera == "" {
		return nil, nil, fmt.Errorf("cropped_cup_camera cannot be unset")
	}
	deps = append(deps, cfg.CroppedCupCamera)

	if cfg.BottleGripper != "" {
		deps = append(deps, cfg.BottleGripper)
	}
	if cfg.BottleArm != "" {
		deps = append(deps, cfg.BottleArm)
	}

	for _, ps := range cfg.Positions {
		deps = append(deps, ps.All()...)
	}

	if cfg.GlassPourCam != "" {
		deps = append(deps, cfg.GlassPourCam)
	}

	return deps, optionals, nil
}

func (c *Config) cupWidth() float64 {
	if c.CupWidth > 0 {
		return c.CupWidth
	}
	return c.CupHeight * .6
}

func (c *Config) pickupSamples() int {
	if c.PickupSamples > 0 {
		return c.PickupSamples
	}
	return defaultPickupSamples
}

func (c *Config) pickupMaxDeviationMM() float64 {
	if c.PickupMaxDeviationMM > 0 {
		return c.PickupMaxDeviationMM
	}
	return defaultPickupMaxDeviationMM
}

func (c *Config) pickupMaxWidthMM() float64 {
	if c.PickupMaxWidthMM > 0 {
		return c.PickupMaxWidthMM
	}
	return defaultPickupMaxWidthFactor * c.cupWidth()
}

func (c *Config) pickupMinHeightMM() float64 {
	if c.PickupMinHeightMM > 0 {
		return c.PickupMinHeightMM
	}
	return defaultPickupMinHeightFactor * c.CupHeight
}

func (c *Config) pickupMaxShapeDeviationMM() float64 {
	if c.PickupMaxShapeDeviationMM > 0 {
		return c.PickupMaxShapeDeviationMM
	}
	return defaultPickupMaxShapeDeviationMM
}

func (c *Config) pickupLimits() cupLimits {
	return cupLimits{
		MaxDeviation:      c.pickupMaxDeviationMM(),
		MaxWidth:          c.pickupMaxWidthMM(),
		MinHeight:         c.pickupMinHeightMM(),
		MaxShapeDeviation: c.pickupMaxShapeDeviationMM(),
	}
}

func (c *Config) pickupSampleInterval() time.Duration {
	if c.PickupSampleIntervalMS > 0 {
		return time.Duration(c.PickupSampleIntervalMS) * time.Millisecond
	}
	return defaultPickupSampleIntervalMS * time.Millisecond
}

func (c *Config) glassPourMotionThreshold() float64 {
	if c.GlassPourMotionThreshold > 0 {
		return c.GlassPourMotionThreshold
	}
	return 4
}

func (c *Config) cupGripHeightOffset() float64 {
	if c.CupGripHeightOffset > 0 {
		return c.CupGripHeightOffset
	}
	return 25
}

type StagePositions map[string][][]toggleswitch.Switch

type Pour1Components struct {
	Arm          arm.Arm
	Gripper      gripper.Gripper
	Cam          camera.Camera
	GlassPourCam camera.Camera
	CamVision    vision.Service

	Motion motion.Service
	Rfs    framesystem.Service

	CroppedCupCamera camera.Camera

	Positions map[string]StagePositions

	BottleGripper gripper.Gripper
	BottleArm     arm.Arm

	PickQualityService   vision.Service
	PourGlassFindService vision.Service
	GlassFullnessService vision.Service
}

func Pour1ComponentsFromDependencies(config *Config, deps resource.Dependencies) (*Pour1Components, error) {
	var err error
	c := &Pour1Components{}

	c.Arm, err = arm.FromProvider(deps, config.ArmName)
	if err != nil {
		return nil, err
	}

	c.Gripper, err = gripper.FromProvider(deps, config.GripperName)
	if err != nil {
		return nil, err
	}

	c.Cam, err = camera.FromProvider(deps, config.CameraName)
	if err != nil {
		return nil, err
	}

	if config.GlassPourCam != "" {
		c.GlassPourCam, err = camera.FromProvider(deps, config.GlassPourCam)
		if err != nil {
			return nil, err
		}
	}

	c.Motion, err = motion.FromProvider(deps, "builtin")
	if err != nil {
		return nil, err
	}

	c.Rfs, err = framesystem.FromProvider(deps)
	if err != nil {
		return nil, err
	}

	if config.PickQualityService != "" {
		c.PickQualityService, err = vision.FromProvider(deps, config.PickQualityService)
		if err != nil {
			return nil, err
		}
	}

	if config.PourGlassFindService != "" {
		c.PourGlassFindService, err = vision.FromProvider(deps, config.PourGlassFindService)
		if err != nil {
			return nil, err
		}
	}

	c.CroppedCupCamera, err = camera.FromProvider(deps, config.CroppedCupCamera)
	if err != nil {
		return nil, err
	}

	if config.BottleGripper != "" {
		c.BottleGripper, err = gripper.FromProvider(deps, config.BottleGripper)
		if err != nil {
			return nil, err
		}
	}

	if config.BottleArm != "" {
		c.BottleArm, err = arm.FromProvider(deps, config.BottleArm)
		if err != nil {
			return nil, err
		}
	}

	c.Positions = map[string]StagePositions{}
	for k, v := range config.Positions {
		ps, err := v.setup(deps)
		if err != nil {
			return nil, err
		}
		c.Positions[k] = ps
	}

	return c, nil
}
