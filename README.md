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

## Wine cart kiosk setup

When this module is first installed or updated on a machine, Viam runs `first_run.sh` once per unpacked module directory. A hot reload unpacks a new directory, so the script runs again. It does not restart `systemd-logind` or an already-running GDM; restarting logind kills the graphical session. On Linux the script:

- Ensures GDM is installed and enabled for graphical login (`ubuntu-desktop` + `gdm3` if missing; otherwise `systemctl enable gdm` and `graphical.target`)
- Configures the display to stay on: disables screen blanking, idle suspend, and sleep targets
- Logs the `viam` user in automatically at boot (GDM auto-login)
- Installs a kiosk browser service that opens the frontend at `http://localhost:9999` in Firefox kiosk mode and restarts Firefox whenever it exits
- Keeps the desktop off the NVIDIA card when the monitor is plugged into another GPU
- Installs `libnlopt0` (required dependency)

This is intended for the dedicated wine cart with a touch screen. On macOS the script skips Linux-only steps.

Auto-login, the kiosk browser, and the NVIDIA change all take effect at the next reboot. The script never restarts GDM, starts a browser, or unloads a driver in the running session. If one of these three steps fails, the script logs a warning and continues, so they cannot block the module from loading.

### Auto-login and the kiosk browser

The script sets `AutomaticLoginEnable=true` and `AutomaticLogin=viam` in the `[daemon]` section of `/etc/gdm3/custom.conf`, and installs `/etc/systemd/user/vino-kiosk.service`, enabled for `graphical-session.target`. The service:

- runs only for the kiosk user (`ConditionUser=`), so it stays out of the GDM login screen's own session
- waits until the frontend port accepts connections, then runs `firefox --kiosk http://localhost:9999`
- has `Restart=always`, so a crashed or closed browser comes back within a few seconds

To reload the screen by hand or from another service:

```bash
systemctl --user restart vino-kiosk.service
```

It also writes `/etc/firefox/policies/policies.json` to turn off Firefox's first-run, default-browser, and restore-session pages, which would otherwise cover the frontend. If that file already exists with other content, the script leaves it alone and logs a warning.

Auto-login means anyone who powers on the cart gets a desktop session as `viam` without a password. That is the point of a kiosk, but do not enable it on a machine that holds anything you would not show on the cart's screen.

| Environment variable | Default | Effect |
| --- | --- | --- |
| `VINO_KIOSK_USER` | `viam` | User to log in and run the browser as |
| `VINO_KIOSK_URL` | `http://localhost:9999` | Page the kiosk browser opens |
| `VINO_SKIP_KIOSK_BROWSER` | unset | Set to `1` to skip auto-login and the kiosk browser |
| `VINO_SKIP_GPU_ISOLATION` | unset | Set to `1` to skip the NVIDIA change below |

Set these in the module's `env` in the machine config.

### Keeping the desktop off the NVIDIA card

The carts have two GPUs: the monitor is plugged into the integrated GPU, and the NVIDIA card is there for CUDA. By default the desktop opens the NVIDIA card anyway. When that card fails with `Xid 79` ("GPU has fallen off the bus"), the desktop processes holding it hang inside the kernel: the screen freezes, the driver cannot be unloaded, and a normal reboot hangs at shutdown, so the cart needs a power cycle.

When an NVIDIA GPU is present and every connected monitor is on a different GPU, the script writes `/etc/modprobe.d/vino-nvidia-compute-only.conf`:

```
install nvidia_drm /bin/false
install nvidia_modeset /bin/false
```

This stops the NVIDIA display modules from loading. CUDA needs only `nvidia` and `nvidia_uvm`, which are untouched. If the initramfs carries `nvidia-drm`, the script rebuilds it with `update-initramfs -u`.

The script skips this step when a monitor is plugged into the NVIDIA card, when it cannot see any connected monitor, or when there is no NVIDIA GPU.

To undo it:

```bash
sudo rm /etc/modprobe.d/vino-nvidia-compute-only.conf
sudo update-initramfs -u
sudo reboot
```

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

After the reboot that follows first run:

```bash
loginctl list-sessions
# expected: a seat0 session for viam, with no one having typed a password

systemctl --user status vino-kiosk.service
# expected: active (running), Firefox showing the frontend

lsmod | grep nvidia
# expected: nvidia and nvidia_uvm only; no nvidia_drm or nvidia_modeset

sudo lsof /dev/nvidia* 2>/dev/null | awk 'NR > 1 {print $1}' | sort -u
# expected: no Xorg, gnome-shell, Xwayland or firefox in the list

nvidia-smi
# expected: the GPU is listed and the sam3 module is the only process on it
```

### If the screen still goes black

Distinguish timeout from a GDM crash:

```bash
journalctl -u gdm -b --no-pager | tail -50
```

If logs show segfaults, OOM, or GPU errors, that is a driver/hardware issue — idle-delay settings will not fix it.

### Testing the script

`tests/first_run_test.sh` runs the GPU, auto-login, and kiosk browser steps against a scratch directory instead of the real `/sys` and `/etc`:

```bash
bash tests/first_run_test.sh
shellcheck -x first_run.sh tests/first_run_test.sh
```

### Re-run first run

Delete the success marker for the current module version (path varies by install), then bump or reinstall the module version. The marker file ends in `.first_run_succeeded` next to the unpacked module directory.

## What to do if something goes wrong

Use a pen or pencil to draw a circle around where your cup(s) were placed.
Message #team-motion on slack or reach out to Miko.
