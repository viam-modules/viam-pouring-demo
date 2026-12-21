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

## Cup pickup sampling and loop mode

Before every pickup the cart samples the SAM3 merged-cup camera several times instead of trusting a single frame:

1. It takes `pickup_samples` samples (default 5), `pickup_sample_interval_ms` apart (default 100).
2. If every sample sees the glass and every sample's center is within `pickup_max_deviation_mm` (default 10) of the median in X/Y, it picks up at the median.
3. Otherwise it takes the same number of samples again, drops the samples that are more than `pickup_max_deviation_mm` from the median, and picks up at the median of the rest, as long as at least 70% of all samples agree.
4. If half or more of the samples see no glass, there is no glass. If the samples still don't agree, it does not pick up (`cup position unstable`).

Each sample's cloud is first split by its footprint on the table. Stray specks are dropped, and if exactly one glass-sized object is left, the sample is that object alone. If most samples hold two or more glass-sized objects, the cart does not pick (one may already be poured).

When an attempt fails after sampling has started (two glasses, a hand in view, only part of the glass visible, readings that disagree, or the glass moving between checks), the status stays `sampling` with `sample` back at 0 and a `sample_error` message for the guest. The kiosk keeps the progress view up and shows that message under the ring until the next attempt starts or the glass is taken away.

A sample is not used for the position when it is wider than `pickup_max_width_mm` (default 1.65 × `cup_width`: a glass plus something else, such as a hand placing it, or the depth cloud still settling right after the glass is set down) or shorter than `pickup_min_height_mm` (default 0.75 × `cup_height`: only part of the glass, whose center is off). Either still counts as "something is there", so it never makes the spot look empty. The samples that agree on position must also agree on height and width within `pickup_max_shape_deviation_mm` (default 20).

On the pickup path, once the samples agree, one more batch must find the glass within `pickup_max_deviation_mm` of the same place before the arm moves, and that batch's position is used. This catches a glass that was just set down. It costs one batch (about 3 seconds); set `pickup_no_confirm: true` to skip it.

Only X/Y is used for the pickup point; the grip height comes from `cup_height` and `cup_grip_height_offset`. The obstacle the arm plans around is a `cup_width` × `cup_width` × `cup_height` box at that point, sized from the config rather than the camera cloud.

**Loop mode** picks up the glass as soon as the samples agree on one, with no button press: it pours, puts the glass back, waits for it to be taken away, and starts watching again. The glass counts as taken away only after two looks in a row find nothing, so a filled glass that drops out of the segmentation for a moment is not poured into again. If picking up, pouring or putting back fails, loop mode turns itself off (status goes to `manual mode` and `loop_error` says why); check the cart and turn it back on. Turn it on with `"loop": true` in the config, or at runtime with DoCommand:

| Command | Effect |
| --- | --- |
| `{"loop": true}` | Start loop mode. |
| `{"loop": false}` | Stop loop mode once it is idle; a glass already picked up is still poured and put back. |
| `{"stop": true}` | Stop both arms and turn loop mode off. |
| `{"status": true}` | Returns `status`, `loop`, and `loop_error` if loop mode last stopped on a failure. |
| `{"locate-cup": true}` | Sample the cup without moving and return the pickup point, sample counts and spread. Useful for tuning `pickup_max_deviation_mm`. |

While loop mode is running, every other command is refused.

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
