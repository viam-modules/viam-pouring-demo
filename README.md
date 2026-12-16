# viam-pouring-demo

This is a module for the pouring demo.
The demo required three pieces: an arm, a weight sensor, and a camera.
The camera is used to take pictures of table, identifying how many cups there are as well as their positions.
The weight sensor is used to inform the demo about how heavy the bottle is. Depending on how heavy the bottle is, we know how full it is and therefore what angle to hold the bottle at when dispensing liquid and for how long.

## How to run the demo

A user is required to start a server for the arm. The arm may be found in viam-dev/motion-team/waiter. Once the server is started the user should go to app.viam/control and find "pouring-service". To start the demo simply click execute on the DoCommand passing in an empty argument.

## How the demo works

First we take a picture of the table to determine how many cups there are.
Then, we take 20 images of the table, leveraging big data, to determine their positions.
We take the average of positions found across the 20 images to get the average of the positions of cups.
Then, we pre-plan all motions the arm will have to execute.
Once planning is done the demo executes - liquid is dispensed into the cups.

## Attributes

The following attributes must be specified:

| Name                       | Type    | Inclusion    | Description                                                                                            |
| -------------------------- | ------- | ------------ | ------------------------------------------------------------------------------------------------------ |
| `arm_name`                 | string  | **Required** | The name of the arm which will do the pouring.                                                         |
| `camera_name`              | string  | **Required** | The name of the camera which will take images of the table.                                            |
| `circle_detection_service` | string  | **Required** | The name of the vision service which detects the number of cups and their positions.                   |
| `weight_sensor_name`       | string  | **Required** | The name of weight sensor which is used to determine how heavy the bottle is.                          |                                                                           |
| `delta_x_pos`              | float64 | **Required** | A skew parameter used to adjust the postions of cups when translating from pixel space into the world. |
| `delta_y_pos`              | float64 | **Required** | A skew parameter used to adjust the postions of cups when translating from pixel space into the world. |
| `delta_x_neg`              | float64 | **Required** | A skew parameter used to adjust the postions of cups when translating from pixel space into the world. |
| `delta_y_neg`              | float64 | **Required** | A skew parameter used to adjust the postions of cups when translating from pixel space into the world. |
| `cpu_threads`              | int     | Optional     | Number of threads to use for motion planning. Half the availible threads will be used if unsupplied.

## Refrigerated bottles (`fridge`)

A topless fridge stands behind the cart. A CNC'd cover with a grid of circular holes keeps the cold air in; each hole holds one wine or water bottle, standing on the fridge floor with its neck above the cover. One bottle at a time is **staged** at the vending spot the bottle arm already picks from, so the existing `arm-position-saver` poses don't change.

- A guest picks a drink in the kiosk app. If it isn't the staged bottle, the swap starts as soon as the arms are free: the staged bottle goes back to the fridge and the chosen one is staged.
- A staged bottle that hasn't been poured for `staged_timeout_sec` (default 15 min) goes back to the fridge. The timer restarts on every pour and whenever a guest selects the staged drink.
- When a glass appears and nothing is staged, the cart stages the last beverage served (or the first one available) before it pours.
- All fridge moves use the cup arm (`arm_name`, the left arm) unless `fridge.arm`/`fridge.gripper` say otherwise. The arm approaches straight down and grips the bottle's neck `neck_grip_from_top_mm` below the tip, both to pick and to place.
- Fridge positions come only from the hole grid. `GridConfig.HoleCenter(row, col)` turns a 1-based row and column into the hole's world X/Y. `HoleGripPose` turns that into the top-down grip and hover poses. Nothing else holds slot coordinates.
- What each hole holds, what is staged and any move in progress are written atomically to `$VIAM_MODULE_DATA/fridge-state.json` after every change. That file is the inventory. `layout` in the config is only the starting inventory.

### Power failure

The current move phase (`picking` → `carrying` → `releasing`) is saved before each step. On restart, nothing else moves until the interrupted move is resolved:

| Saved phase | Gripper holding? | Result |
| --- | --- | --- |
| picking | no | Bottle is still at its source; move discarded |
| picking / carrying / releasing | yes | Re-plans from where the arm is and finishes placing at the destination |
| releasing | no | Bottle is at the destination |
| carrying | no | **Fault**: the bottle is lost. The demo and the fridge stop until an operator clears it |

While a move is unresolved, `reset` refuses to run, because it would set the bottle down where the cup goes.

### Attributes

Add `fridge` to the `vinocart` service attributes:

```json
"fridge": {
  "beverages": [
    { "id": "pinot", "name": "Pinot Noir", "kind": "red" },
    { "id": "sauv-blanc", "name": "Sauvignon Blanc", "kind": "white" },
    { "id": "water", "name": "Sparkling Water", "kind": "water", "bottle_height_mm": 280 }
  ],
  "stage": { "x": -100, "y": 500, "z": 0, "beverage": "pinot" },
  "grid": {
    "plate": { "x": -620, "y": -150, "theta_deg": 0 },
    "first_hole": { "x": 60, "y": 60 },
    "rows": 3,
    "cols": 5,
    "col_pitch_mm": 110,
    "row_pitch_mm": 110,
    "hole_diameter_mm": 90,
    "bottle_base_z": 0,
    "cover_top_z": 255,
    "disabled_holes": ["R3C5"]
  },
  "layout": { "R1C1": "pinot", "R1C2": "pinot", "R1C3": "sauv-blanc", "R1C4": "water" },
  "stage_obstacle_frames": ["obstacle-right-bottle"],
  "post_positions": [["arm-left-watch-pose"]]
}
```

The numbers are placeholders until the cover's STEP file exists. Then `plate`, `first_hole`, the pitches and `cover_top_z` come straight from the CAD model.

#### Hole grid

Holes are named `R<row>C<col>`, starting at 1. All positions are in the cover plate's own coordinates, so they can be copied from its drawing:

- `first_hole` is the center of R1C1.
- Columns step `col_pitch_mm` along the plate's +X axis.
- Rows step `row_pitch_mm` along the plate's +Y axis.
- `even_row_offset_mm` shifts rows 2, 4, … along +X for a staggered (hex) pattern.
- `plate` puts the plate's origin at a world X/Y and rotates it `theta_deg` about world Z.

`{"fridge-hole-pose": {"row": 1, "col": 3, "beverage": "pinot"}}` returns the world grip and hover poses for a hole without moving anything. Use it to check the grid against the CAD model or a jogged arm.

| Name | Description |
| --- | --- |
| `beverages` | Drink options in menu order. `bottle_height_mm` defaults to the cart's `bottle_height`. It is used for grasping and for the pour's bottle-top frame. |
| `stage` | Center of the staged bottle's base, in the world frame (mm). Must match where the bottle arm's saved positions grab it. |
| `grid` | The cover's holes. See above. `bottle_base_z` is the fridge floor and `cover_top_z` the top of the cover, both in world Z. `hole_diameter_mm` (optional) must be at least `bottle_width_mm`. `disabled_holes` are never used. |
| `layout` | Starting inventory by hole, used on first start and after `fridge-reset-state`. The state file wins after that. |
| `staged_timeout_sec` | Default 900. Negative never returns the bottle. |
| `neck_grip_from_top_mm` | Default 35. |
| `approach_clearance_mm` | Hover height above the grip point before the straight-down move. Default 120. |
| `carry_clearance_mm` | How far above `cover_top_z` a bottle's base is lifted, straight up, before it is carried. Default 20. |
| `min_carry_base_z` | Overrides that lift height as an absolute world Z. |
| `place_drop_mm` | Release height above resting height. Default 3. |
| `bottle_width_mm` | Collision width of a bottle. Default 80. |
| `grip_theta_deg` | Gripper rotation about vertical, in the world frame. The stage can override it. |
| `arm`, `gripper` | Defaults: `arm_name`, `gripper_name`. |
| `stage_obstacle_frames` | Configured obstacles standing in for the staged bottle. The gripper may touch them while gripping at the stage. |
| `post_positions` | Position-saver steps run after each fridge session, so the demo's direct joint moves start from a known pose. Record a pose the left arm can safely reach from above the fridge. |
| `state_file` | Overrides the state path. |

### Fridge and cover obstacles

The fridge is the same one the salad robots use (`salad1-obstacles` fragment in viam-dev): an `erh:vmodutils:obstacle-open-box`, 1520 wide × 410 long × 250 high, with its frame at the box center. On vino1 it sits behind the back wall (x ≈ -200). Until the cover's STEP file is converted to a mesh (`viam:obstacle-pack:obstacle-from-mesh`), leave the cover out of the obstacles. The arm stays above it, and a solid box there would block every bottle.

```json
{
  "name": "obstacle-fridge",
  "api": "rdk:component:gripper",
  "model": "erh:vmodutils:obstacle-open-box",
  "attributes": { "width": 1520, "length": 410, "height": 250 },
  "frame": { "parent": "world", "translation": { "x": -425, "y": 412, "z": 125 } }
}
```

Things to keep in mind for the cover design:

- **Reach.** The xArm6 reaches roughly 700 mm. With vino1's left arm at the world origin, top-down grips only work within about 550 mm horizontally of it. Put the stocked holes toward the left arm, and use `disabled_holes` for any it can't reach.
- **Neck height.** The fingers close `neck_grip_from_top_mm` (35) below the bottle tip. With vino1's 298 mm bottles standing on a floor level with the cover's base, a 255 mm cover top leaves only about 8 mm between the fingers and the cover. Leave room for the fingertips, or raise the bottles.
- **Pitch.** The open gripper needs room on both sides of the neck. Neighboring bottles are added as obstacles while the arm lines up above a hole.

### Commands

These work in loop mode too, except `fridge-step`.

| Command | Effect |
| --- | --- |
| `{"select-beverage": "pinot"}` | Guest choice. Returns `{"fridge": ...}`. |
| `{"status": true}` | Now also returns `fridge`: beverages with `available`, `in_fridge` and `staged`, plus `staged_seconds_left`, `action` and `fault`. |
| `{"fridge-status": true}` | Only the fridge status. |
| `{"fridge-set": {"location": "R1C3", "beverage": "water"}}` | Records what is physically at one location (`"stage"` or a hole). An empty `beverage` means empty. Use it after a manual fix. |
| `{"fridge-restock": {"R1C1": "pinot", "R1C2": ""}}` | Records the inventory after refilling by hand. Holes not listed are left as they are. |
| `{"fridge-hole-pose": {"row": 1, "col": 1, "beverage": "pinot"}}` | Grip and hover poses for a hole. Nothing moves. |
| `{"fridge-retry": true}` | Clears a fault but keeps the interrupted move, so it is retried. |
| `{"fridge-clear-fault": true}` | Clears a fault and forgets the interrupted move. Fix the state with `fridge-set` first. |
| `{"fridge-reset-state": true}` | Back to the configured initial layout. |
| `{"fridge-step": true}` | Manual mode: runs pending fridge work now. |

## Wine cart kiosk setup

When this module is first installed or updated on a machine, Viam runs `first_run.sh` once per unpacked module directory. A hot reload unpacks a new directory, so the script runs again. It does not restart `systemd-logind` or an already-running GDM; restarting logind kills the graphical session. On Linux the script:

- Ensures GDM is installed and enabled for graphical login (`ubuntu-desktop` + `gdm3` if missing; otherwise `systemctl enable gdm` and `graphical.target`)
- Configures the display to stay on: disables screen blanking, idle suspend, and sleep targets
- Installs `libnlopt0` (required dependency)

This is intended for the dedicated wine cart with a touch screen. On macOS the script skips Linux-only steps.

### Prerequisites

The `viam` user must have passwordless sudo on the cart. For dedicated kiosk hardware, add to `/etc/sudoers.d/viam-kiosk`:

```
viam ALL=(ALL) NOPASSWD: ALL
```

Without passwordless sudo, first run fails and the module will not load.

If `apt-get update` fails due to an unrelated broken repository (for example InfluxData missing a GPG key), the script logs a warning and continues with kiosk setup. Fix or disable the broken repo separately if `libnlopt0` fails to install.

### Verify

```bash
gsettings get org.gnome.desktop.session idle-delay
# expected: uint32 0

systemctl is-enabled gdm
# expected: enabled

systemctl get-default
# expected: graphical.target

systemctl is-enabled sleep.target
# expected: masked
```

### If the screen still goes black

Distinguish timeout from a GDM crash:

```bash
journalctl -u gdm -b --no-pager | tail -50
```

If logs show segfaults, OOM, or GPU errors, that is a driver/hardware issue — idle-delay settings will not fix it.

### Re-run first run

Delete the success marker for the current module version (path varies by install), then bump or reinstall the module version. The marker file ends in `.first_run_succeeded` next to the unpacked module directory.

## What to do if something goes wrong

Use a pen or pencil to draw a circle around where your cup(s) were placed.
Message #team-motion on slack or reach out to Miko.
