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

A topless fridge stands behind the cart. The cover is laser-cut MDF tiles (9 × 12 in, four Ø3.75 in holes each), sitting on the fridge's top lip. Each tile has an AprilTag (tag25h9) engraved at its center. Each hole holds one wine or water bottle, standing on the fridge floor with its neck above the cover. One bottle at a time is **staged** at the vending spot the bottle arm already picks from, so the bottle arm's existing `arm-position-saver` poses for pouring don't change.

- A guest picks a drink in the kiosk app. If it isn't the staged bottle, the swap starts as soon as the arms are free: the staged bottle goes back to the fridge and the chosen one is staged.
- A staged bottle that hasn't been poured for `staged_timeout_sec` (default 15 min) goes back to the fridge. The timer restarts on every pour and whenever a guest selects the staged drink.
- When a glass appears and nothing is staged, the cart stages the last beverage served (or the first one available) before it pours.
- All fridge moves use the cup arm (`arm_name`, the left arm) unless `fridge.arm`/`fridge.gripper` say otherwise. The arm approaches straight down and grips the bottle's neck `neck_grip_from_top_mm` below the tip, both to pick and to place. Every fridge move is motion-planned; the fridge uses no position savers.
- What each hole holds, what is staged, the last look at each tag and any move in progress are written atomically to `$VIAM_MODULE_DATA/fridge-state.json` after every change. That file is the inventory. `layout` in the config is only the starting inventory.

### How a hole is found

Hole positions are never configured. Before a fridge move that involves a tile, while the gripper is still empty:

1. The arm moves (planned) to the tile's `observe_pose`, where the arm camera sees the tag.
2. The tag pose tracker reads the tag `tag_samples` times (default 5). Each reading is transformed into the world frame. A reading counts only if the tag lies roughly flat (normal within `max_tag_tilt_deg` of straight down; only its heading is used), the tag is seen in at least half the readings, and the readings agree within `max_tag_spread_mm`.
3. Each hole is the tag's position plus the hole's fixed offset, using the tag's heading and the configured floor tilt (`fridge.Config.HoleSpot`). The bottle's base is `cover_top_above_floor_mm` below the tag along the bottle's axis, plus the tile's `correction_mm`. The grip point is up that axis from the base, `neck_grip_from_top_mm` below the bottle top.

A tile is looked at once per fridge session, so a swap looks once (or reuses the last look for `tag_cache_sec`). If the tag can't be seen or fails a check, nothing moves and the error is reported.

**Hole numbering.** The tag frame is the AprilTag library's: x to the right and y down as the tag reads, z into the cover. That matches the tile SVG's axes, so the offsets are the SVG's (±57.15, ±66.675) mm from the tag center. Holes are named `T<tag>-<n>`. With the tag reading upright: `T0-1` is top-left, `T0-2` top-right, `T0-3` bottom-left, `T0-4` bottom-right.

### Setup on vino1

1. Add the `viam:apriltag` module and a pose tracker on the left arm camera. `tag_width_mm` is the black square's edge (37.04 mm on the tile SVGs):

```json
{
  "name": "fridge-tags",
  "api": "rdk:component:pose_tracker",
  "model": "viam:apriltag:pose_tracker",
  "attributes": { "camera_name": "left-cam", "tag_family": "tag25h9", "tag_width_mm": 37.04 }
}
```

2. Jog the left arm until `left-cam` sees tag 0 from roughly overhead, 300–500 mm away. Use that gripper pose as the tile's `observe_pose`.
3. Add `fridge` to the `cart` service. Start with tag 0's four holes:

```json
"fridge": {
  "tag_tracker": "fridge-tags",
  "cover_top_above_floor_mm": 165.1,
  "wall_top_above_floor_mm": 250,
  "tiles": [
    { "tag_id": 0, "observe_pose": { "x": -400, "y": 150, "z": 650 } }
  ],
  "beverages": [
    { "id": "pinot", "name": "Pinot Noir", "kind": "red" },
    { "id": "sauv-blanc", "name": "Sauvignon Blanc", "kind": "white" },
    { "id": "water", "name": "Sparkling Water", "kind": "water", "bottle_height_mm": 280 }
  ],
  "layout": { "T0-1": "sauv-blanc", "T0-2": "water", "T0-3": "pinot" },
  "stage": { "x": -100, "y": 500, "z": 0, "beverage": "pinot" },
  "stage_obstacle_frames": ["obstacle-right-bottle"]
}
```

4. In manual mode, run `{"fridge-observe": {"tag_id": 0}}`. The arm goes to the observe pose and looks at the tag, and the command returns the tag pose plus each hole's bottle base, grip and hover points. Before letting it pick anything, check those against the real holes, for example by jogging the gripper to a returned hover point.

The `observe_pose` above is a placeholder. `cover_top_above_floor_mm` is the top surface of the cover: 6.5 in to the lip, plus the MDF thickness if the tiles sit on top of the lip. Add more tiles by appending to `tiles`, and enable their holes in `layout` or with `fridge-restock`.

### Power failure

The current move phase (`picking` → `carrying` → `releasing`) is saved before each step. On restart, nothing else moves until the interrupted move is resolved:

| Saved phase | Gripper holding? | Result |
| --- | --- | --- |
| picking | no | Bottle is still at its source; move discarded |
| picking / carrying / releasing | yes | Re-plans from where the arm is and finishes placing at the destination, using the saved look at the tile (or looking again with the bottle in the gripper if there is none) |
| releasing | no | Bottle is at the destination |
| carrying | no | **Fault**: the bottle is lost. The demo and the fridge stop until an operator clears it |

While a move is unresolved, `reset` refuses to run, because it would set the bottle down where the cup goes.

### Attributes

| Name | Description |
| --- | --- |
| `tag_tracker` | **Required.** A `viam:apriltag:pose_tracker` (tag25h9) on a camera on the fridge arm. |
| `cover_top_above_floor_mm` | **Required.** Height of the cover's top surface above the fridge floor the bottles stand on. |
| `tiles` | **Required.** `tag_id` (0–34), `observe_pose` (gripper pose in world: `x`, `y`, `z` in mm, optional `o_x`, `o_y`, `o_z`, `theta`; straight down by default), optional `disabled_holes` (hole numbers 1–4), optional `correction_mm` (`x`, `y`, `z`, world frame) added to every hole of the tile. It cancels the camera-calibration error seen from that tile's observe pose. Measure it by jogging the open gripper over a bottle's cap. |
| `beverages` | Drink options in menu order. `bottle_height_mm` defaults to the cart's `bottle_height`. It is used for grasping and for the pour's bottle-top frame. |
| `layout` | Starting inventory by hole (`"T0-1": "pinot"`), used on first start and after `fridge-reset-state`. The state file wins after that. |
| `stage` | Center of the staged bottle's base, in the world frame (mm). Must match where the bottle arm's saved positions grab it. |
| `hole_offsets_mm` | Hole centers from the tag in the tag frame. Defaults to the tile SVG's four holes. |
| `floor_tilt_deg`, `floor_tilt_azimuth_deg` | The fridge floor's measured tilt, and the direction bottles lean (downhill) in degrees from world +X toward +Y. Bottles stand perpendicular to the floor, so they are gripped and placed along their own axis with the gripper tilted to match; the gripper turns upright for the stage. The tag's own tilt reading is too noisy (±1.5°) to use, so this is configured. vino1: 7.125°, azimuth 0 (low toward +X). |
| `wall_top_above_floor_mm` | Fridge wall height. Before it is carried, a bottle is lifted along its axis until its base clears the highest of: the cover, the walls, and the top of the tallest configured bottle standing in the tile's highest hole. The margin is `carry_clearance_mm` (default 20). |
| `min_carry_base_z` | Overrides that lift height as an absolute world Z. |
| `tag_samples`, `max_tag_tilt_deg`, `max_tag_spread_mm` | Tag reading checks. Defaults 5, 20°, 3 mm. Only the tag's position and heading place the holes (the cover is level), so tilt is only a sanity check. |
| `tag_cache_sec` | Reuse a tile's last look for this long. Default 0, meaning once per fridge session. |
| `staged_timeout_sec` | Default 900. Negative never returns the bottle. |
| `neck_grip_from_top_mm` | Default 35. |
| `approach_clearance_mm` | Hover height above the grip point before the straight-down move. Default 120. |
| `place_drop_mm` | Release height above resting height. Default 3. |
| `hole_place_drop_mm` | Release height for fridge holes, overriding `place_drop_mm`. May be negative (down to -30) when the floor is lower than modeled: the pads slip a little on the glass instead of dropping the bottle. |
| `slow_place_mm` | The last part of every place descent runs at low speed (xArm speed 8) so bottles are set down gently. Default 40; negative turns it off. |
| `travel_speed` | xArm speed/acceleration for planned moves with an empty gripper that don't go near a bottle (to the tag observe pose, to just above a bottle, to park). Moves holding a bottle run at 50, straight moves at a bottle at 25. Default 100, max 200. |
| `tiles[].heading_deg` | Which way the tile should face: world yaw of the tag's x axis (0 = +X, 90 = +Y). A tag reading further off than `max_heading_error_deg` (default 30) faults instead of using it, so a tile put back turned round can't send the arm to the wrong holes. `fridge-observe` and `fridge-status` report the measured `heading_deg`. Unset: not checked. |
| `tiles[].grid_index` | Where the tile shows on the admin tray's 2 x 10 grid, 0 (left) to 4 (right) as seen from the cart. Default: its place in the `tiles` list. |
| `stage.place_offset_mm` | `{x, y}`: a bottle released on the stage shifts as it settles (the table flexes under the arm), so every release there (placing from the fridge, the centring set-down) happens this far the other way and the bottle comes to rest on the stage point, where picks and the stopper moves aim. Measure: with the open gripper at the stage grip point, the bottle sits off-centre between the fingers by half the gap difference; set the offset to move the release the opposite way. Default none. |
| `stage_label_turn_deg` | How far a bottle is turned about its own axis between the fridge (labels facing the front) and the stage (label facing the guest), in gripper-angle degrees; positive is clockwise seen from above. The turn is undone when the bottle goes back, so it faces the front of the fridge again. Default 0. |
| `pour_after_select` | In manual mode, run the full demo once a guest's selection is on the stage (or at once if it already is). The demo resets the arms to prep and looks for a glass; with no glass it stops there. In loop mode the loop already pours when a glass shows up. Default false. `stop` ends the demo too (without faulting the fridge). |
| `stopper` | Take each bottle's stopper (Vacu Vin) off before a pour and put it back before the bottle leaves the stage. `{"holder": {"x","y","z"}}` is required: where the gripper closes on a stopper sitting in the holder (world mm). Optional: `grip_above_bottle_mm` (where the gripper closes on a stopper in the bottle, above the bottle's configured height; default 12), `pull_mm` (slow straight pull to free it; 50), `press_mm` (how much lower than the grip height to push when putting it back; 5), `hover_mm` (approach above each grip point; 80), `holder_size_mm` `{x, y}` (holder footprint for the other arm's collision checks; 70 x 70). Before the stopper comes off or goes back on, the bottle is centred on the stage: the arm grips the neck at 90 degrees to the grip that last set it down (two grips, 0 and 90 degrees, when that is unknown: set down by hand or by the pour arm), lifts it `align_lift_mm` (10) and sets it back down. `no_align: true` turns that off. A beverage with `"no_stopper": true` is skipped. |
| `carry_pull_in_mm` | `{x, y}` horizontal shift of the full-height carry point above a fridge hole, normally toward the arm, for holes too far out to reach at full height. A bottle is lifted straight up only until its base clears the cover top + `carry_clearance_mm` (the "lift" point), then a planned move takes it up and over to the carry point, around the other bottles; placing is the reverse. Default no shift. `fridge-observe` reports each hole's `lift` and `carry` points. |
| `pick_retry_offset_mm` | When a pick (from a fridge hole or the stage) misses (checked with `IsHoldingSomething` after closing and again after lifting), reopen and slide this far toward world +X at grip height and close again, then toward −X; the arm only goes up after a good grab or the last miss. If all three miss, the bottle is left where it was and the fridge faults. Default 10; negative disables. |
| `bottle_width_mm` | Collision width of a bottle. Default 80. |
| `grip_theta_deg` | Gripper rotation about vertical, in the world frame. The stage can override it. |
| `arm`, `gripper` | Defaults: `arm_name`, `gripper_name`. |
| `stage_obstacle_frames` | Configured obstacles standing in for the staged bottle. The gripper may touch them while gripping at the stage. |
| `park_pose` | Optional gripper pose (world frame) the arm moves to, planned, after each fridge session. Without it the arm stays above the last spot it used. |
| `state_file` | Overrides the state path. |

### Bottles as obstacles, and the 3D scene

The cart builds one scene from the fridge state: the staged bottle (when one is staged), each bottle in a hole of a tile that has been looked at, plus visual-only tag outlines and empty-hole markers. The bottles are passed as motion-planning obstacles (a per-move `WorldState`) to:

- **cup pickup:** the cup arm avoids the staged bottle and the fridge bottles;
- **fridge moves:** the bottle being gripped is left out.

The staged bottle is then only an obstacle while it is really there, sized to that beverage's height. Disable the static `obstacle-right-bottle` component and drop `stage_obstacle_frames`. The bottle arm's grab and pour moves go straight to saved joint positions without planning, so obstacles never applied to them.

To see the same scene in the **3D SCENE** tab, add the world state store:

```json
{
  "name": "fridge-scene",
  "api": "rdk:service:world_state_store",
  "model": "viam:pouring-demo:fridge-scene",
  "attributes": { "cart": "cart" }
}
```

It reads the cart's scene once a second. Bottles are amber, tags blue and empty holes grey. It is display only: Viam's motion planner never reads a world state store. Planning gets the same objects through the cart's `WorldState`, so what is drawn is what the planner avoids.

### Fridge obstacle

The fridge is the same one the salad robots use (`salad1-obstacles` fragment in viam-dev): an `erh:vmodutils:obstacle-open-box`, 1520 wide × 410 long × 250 high, with its frame at the box center. Add it with its real position behind vino1's back wall (x ≈ -200). Don't model the cover as a solid box, because it would block every bottle.

```json
{
  "name": "obstacle-fridge",
  "api": "rdk:component:gripper",
  "model": "erh:vmodutils:obstacle-open-box",
  "attributes": { "width": 1520, "length": 410, "height": 250 },
  "frame": { "parent": "world", "translation": { "x": -425, "y": 412, "z": 125 } }
}
```

The xArm6 reaches roughly 700 mm. With vino1's left arm at the world origin, top-down grips only work within about 550 mm horizontally of it, so put tag 0's tile close to the left arm.

### Commands

These work in loop mode too, except `fridge-step` and `fridge-observe`.

| Command | Effect |
| --- | --- |
| `{"select-beverage": "pinot"}` | Guest choice. Returns `{"fridge": ...}`. |
| `{"status": true}` | Also returns `fridge`: beverages with `available`, `in_fridge` and `staged`, plus `staged_seconds_left`, `action`, `fault` and the age of each tile's last look. |
| `{"fridge-status": true}` | Only the fridge status. |
| `{"fridge-observe": {"tag_id": 0}}` | Manual mode: moves to the tile's observe pose, looks at the tag and returns the tag and hole poses. |
| `{"fridge-hole-pose": {"tag_id": 0, "beverage": "pinot"}}` | Hole poses from the last look. Nothing moves. |
| `{"fridge-set": {"location": "T0-3", "beverage": "water"}}` | Records what is physically at one location (`"stage"` or a hole). An empty `beverage` means empty. |
| `{"fridge-restock": {"T0-1": "pinot", "T0-2": ""}}` | Records the inventory after refilling by hand. Holes not listed are left as they are. |
| `{"fridge-return": true}` | Returns the staged bottle to the fridge as soon as the arms are free (manual or loop mode). |
| `{"stop": true}` | Stops the arms, and also ends any running fridge sequence (it does not go on to its next move) and faults the fridge so nothing resumes by itself. Check the bottles, then `fridge-retry` to finish the interrupted move (if the gripper holds a bottle that may still be in a hole, it is first lifted straight up out of it, then carried), or fix the state with `fridge-set` and `fridge-clear-fault`. |
| `{"fridge-uncork": true}` | Takes the staged bottle's stopper off and sets it in the holder (normally done by the demo once a glass is found). |
| `{"fridge-recork": true}` | Puts the stopper back on the staged bottle (normally done before the bottle leaves the stage). |
| `{"fridge-stopper-set": {"off": true}}` | Records by hand whether the staged bottle's stopper is in the holder (`true`) or on the bottle (`false`). |
| `{"fridge-admin-status": true}` | Everything the kiosk's admin tray shows: each position of the 2 x 10 grid (row/column as seen from the cart), the stage, and every wine with its size. |
| `{"fridge-stage-from": {"location": "T0-3"}}` | Brings that particular bottle to the stage (the staged bottle, if any, goes back first). |
| `{"fridge-store": {"location": "T0-1"}}` | Puts the staged bottle into that empty position. |
| `{"fridge-beverage-set": {"id", "name", "kind", "bottle_height_mm", "no_stopper"}}` | Adds a wine or edits one. Saved with the fridge state (it overrides a configured beverage with the same id), so it survives restarts. |
| `{"fridge-scene": true}` | The fridge scene (bottles, tags, empty holes) as data. Read by the `fridge-scene` world state store. |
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
