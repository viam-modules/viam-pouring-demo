package pour

import (
	"fmt"

	"go.viam.com/rdk/components/arm"
	"go.viam.com/rdk/components/camera"
	"go.viam.com/rdk/components/gripper"
	toggleswitch "go.viam.com/rdk/components/switch"
	"go.viam.com/rdk/resource"
	"go.viam.com/rdk/robot/framesystem"
	"go.viam.com/rdk/services/motion"
	"go.viam.com/rdk/services/vision"

	"github.com/viam-modules/viam-pouring-demo/pour/fridge"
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

	// CroppedCupCamera is the SAM2 merged-cup camera. FindCups still validates
	// returned clouds against cup_height/cup_width (and good_delta tolerance).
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

	Loop                    bool `json:"loop"`
	UseGlassFullnessMLModel bool `json:"use_glass_fullness_model"`

	// Fridge, when set, keeps bottles in the refrigerated rack behind the
	// cart and swaps the staged bottle on demand. See README.
	Fridge *fridge.Config `json:"fridge,omitempty"`
}

func (cfg *Config) fridgeArmName() string {
	if cfg.Fridge != nil && cfg.Fridge.Arm != "" {
		return cfg.Fridge.Arm
	}
	return cfg.ArmName
}

func (cfg *Config) fridgeGripperName() string {
	if cfg.Fridge != nil && cfg.Fridge.Gripper != "" {
		return cfg.Fridge.Gripper
	}
	return cfg.GripperName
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

	if cfg.Fridge != nil {
		if err := cfg.Fridge.Validate(cfg.BottleHeight); err != nil {
			return nil, nil, err
		}
		if cfg.Fridge.Arm != "" {
			deps = append(deps, cfg.Fridge.Arm)
		}
		if cfg.Fridge.Gripper != "" {
			deps = append(deps, cfg.Fridge.Gripper)
		}
		for _, step := range cfg.Fridge.PostPositions {
			deps = append(deps, step...)
		}
	}

	return deps, optionals, nil
}

func (c *Config) cupWidth() float64 {
	if c.CupWidth > 0 {
		return c.CupWidth
	}
	return c.CupHeight * .6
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

	// Set when the fridge is configured; default to Arm / Gripper.
	FridgeArm           arm.Arm
	FridgeGripper       gripper.Gripper
	FridgePostPositions [][]toggleswitch.Switch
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

	if config.Fridge != nil {
		c.FridgeArm, err = arm.FromProvider(deps, config.fridgeArmName())
		if err != nil {
			return nil, err
		}
		c.FridgeGripper, err = gripper.FromProvider(deps, config.fridgeGripperName())
		if err != nil {
			return nil, err
		}
		for _, step := range config.Fridge.PostPositions {
			sws := []toggleswitch.Switch{}
			for _, n := range step {
				sw, err := toggleswitch.FromProvider(deps, n)
				if err != nil {
					return nil, err
				}
				sws = append(sws, sw)
			}
			c.FridgePostPositions = append(c.FridgePostPositions, sws)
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
