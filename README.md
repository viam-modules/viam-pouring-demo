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

A topless fridge stands behind the cart. It holds wine and water bottles in fixed slots. One bottle at a time is **staged** at the vending spot the bottle arm already picks from, so the existing `arm-position-saver` poses don't change.

- A guest picks a drink in the kiosk app. If it isn't the staged bottle, the swap starts as soon as the arms are free: the staged bottle goes back to the fridge and the chosen one is staged.
- A staged bottle that hasn't been poured for `staged_timeout_sec` (default 15 min) goes back to the fridge. The timer restarts on every pour and whenever a guest selects the staged drink.
- When a glass appears and nothing is staged, the cart stages the last beverage served (or the first one available) before it pours.
- All fridge moves use the cup arm (`arm_name`, the left arm) unless `fridge.arm`/`fridge.gripper` say otherwise. The arm approaches straight down and grips the bottle's neck `neck_grip_from_top_mm` below the tip, both to pick and to place.
- After every change, the state (what is in each slot, what is staged, any move in progress) is written atomically to `$VIAM_MODULE_DATA/fridge-state.json`.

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
    { "id": "water", "name": "Sparkling Water", "kind": "water", "bottle_height_mm": 300 }
  ],
  "stage": { "x": -100, "y": 500, "z": 0, "beverage": "pinot" },
  "slots": [
    { "name": "A1", "x": -300, "y": -150, "z": 0, "beverage": "pinot" },
    { "name": "A2", "x": -300, "y": -40,  "z": 0, "beverage": "sauv-blanc" },
    { "name": "A3", "x": -300, "y": 70,   "z": 0, "beverage": "water" },
    { "name": "A4", "x": -300, "y": 180,  "z": 0 }
  ],
  "min_carry_base_z": 270,
  "stage_obstacle_frames": ["obstacle-right-bottle"],
  "post_positions": [["arm-left-watch-pose"]]
}
```

| Name | Description |
| --- | --- |
| `beverages` | Drink options in menu order. `bottle_height_mm` defaults to the cart's `bottle_height`. It is used for grasping and for the pour's bottle-top frame. |
| `stage` | Center of the staged bottle's base, in the world frame (mm). Must match where the bottle arm's saved positions grab it. |
| `slots` | Fridge positions: center of each bottle's base in the world frame. `beverage` is only the layout on first start (and after `fridge-reset-state`). Saved state wins after that. |
| `staged_timeout_sec` | Default 900. Negative never returns the bottle. |
| `neck_grip_from_top_mm` | Default 35. |
| `approach_clearance_mm` | Hover height above the grip point before the straight-down move. Default 120. |
| `min_carry_base_z` | World Z the bottle's base must clear before it is carried. Set it just above the fridge walls so bottles come straight up out of the rack. |
| `place_drop_mm` | Release height above resting height. Default 3. |
| `bottle_width_mm` | Collision width of a bottle. Default 80. |
| `grip_theta_deg` | Gripper rotation about vertical. Slots and the stage can override it. |
| `arm`, `gripper` | Defaults: `arm_name`, `gripper_name`. |
| `stage_obstacle_frames` | Configured obstacles standing in for the staged bottle. The gripper may touch them while gripping at the stage. |
| `post_positions` | Position-saver steps run after each fridge session, so the demo's direct joint moves start from a known pose. Record a pose the left arm can safely reach from above the fridge. |
| `state_file` | Overrides the state path. |

### Fridge obstacle

This is the same fridge as the salad robots (`salad1-obstacles` fragment in viam-dev): an `erh:vmodutils:obstacle-open-box`, 1520 wide × 410 long × 250 high, with its frame at the box center. On the cart it sits behind the back wall (x ≈ -200). Example placement (measure and adjust):

```json
{
  "name": "obstacle-fridge",
  "api": "rdk:component:gripper",
  "model": "erh:vmodutils:obstacle-open-box",
  "attributes": { "width": 1520, "length": 410, "height": 250 },
  "frame": { "parent": "world", "translation": { "x": -425, "y": 412, "z": 125 } }
}
```

The xArm6 reaches roughly 700 mm. With the left arm at the world origin, only slots within about 550 mm horizontally of it can be gripped from above. Place the fridge, or at least its stocked slots, toward the left arm.

### Commands

These work in loop mode too, except `fridge-step`.

| Command | Effect |
| --- | --- |
| `{"select-beverage": "pinot"}` | Guest choice. Returns `{"fridge": ...}`. |
| `{"status": true}` | Now also returns `fridge`: beverages with `available`, `in_fridge` and `staged`, plus `staged_seconds_left`, `action` and `fault`. |
| `{"fridge-status": true}` | Only the fridge status. |
| `{"fridge-set": {"location": "A3", "beverage": "water"}}` | Records what is physically at a location (`"stage"` or a slot). An empty `beverage` means empty. Use it after restocking or a manual fix. |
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
