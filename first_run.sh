#!/usr/bin/env bash
set -euo pipefail

# Test hooks: tests/first_run_test.sh points these at a scratch tree.
SYS_ROOT="${VINO_SYS_ROOT:-/sys}"
FS_ROOT="${VINO_FS_ROOT:-}"

KIOSK_USER="${VINO_KIOSK_USER:-viam}"
KIOSK_URL="${VINO_KIOSK_URL:-http://localhost:9999}"

NVIDIA_VENDOR=0x10de

write_if_changed() {
	local target="$1"
	local tmp
	tmp="$(mktemp)"
	cat >"$tmp"
	if [[ -f "$target" ]] && cmp -s "$tmp" "$target"; then
		echo "already configured: $target"
		rm -f "$tmp"
		WROTE=0
		return 0
	fi
	sudo install -D -m 644 "$tmp" "$target"
	rm -f "$tmp"
	echo "wrote $target"
	WROTE=1
}

apt_update() {
	if ! command -v apt-get >/dev/null 2>&1; then
		return 1
	fi
	if ! sudo apt-get update; then
		echo "WARNING: apt-get update failed" >&2
		return 1
	fi
	return 0
}

is_gdm_installed() {
	dpkg -s gdm3 >/dev/null 2>&1 || dpkg -s gdm >/dev/null 2>&1
}

gdm_service_name() {
	local unit
	for unit in gdm gdm3; do
		if systemctl list-unit-files "${unit}.service" 2>/dev/null | grep -q "^${unit}.service"; then
			echo "$unit"
			return 0
		fi
	done
	return 1
}

enable_graphical_login() {
	local gdm_service
	if ! gdm_service="$(gdm_service_name)"; then
		echo "WARNING: GDM package is installed but no gdm systemd unit was found" >&2
		return 1
	fi

	echo "enabling graphical login via ${gdm_service}.service"
	sudo systemctl enable "$gdm_service"
	sudo systemctl set-default graphical.target
	if systemctl is-active --quiet "$gdm_service"; then
		echo "${gdm_service} is already active; not starting it"
		return 0
	fi
	sudo systemctl start "$gdm_service" || true
}

ensure_gdm() {
	if [[ "$(uname -s)" != "Linux" ]]; then
		echo "skipping GDM setup: not Linux"
		return 0
	fi

	if is_gdm_installed; then
		echo "GDM is installed"
		enable_graphical_login || true
		return 0
	fi

	if ! command -v apt-get >/dev/null 2>&1; then
		echo "WARNING: GDM is not installed and apt-get is unavailable" >&2
		return 0
	fi

	echo "GDM is not installed; installing ubuntu-desktop and gdm3..."
	apt_update || true
	if sudo DEBIAN_FRONTEND=noninteractive apt-get install -y ubuntu-desktop gdm3; then
		enable_graphical_login || true
		echo "NOTE: reboot required after installing GDM/ubuntu-desktop"
	else
		echo "WARNING: failed to install ubuntu-desktop/gdm3" >&2
	fi
}

install_deps() {
	if ! command -v apt-get >/dev/null 2>&1; then
		return 0
	fi

	if dpkg -s libnlopt0 >/dev/null 2>&1; then
		echo "libnlopt0 already installed"
		return 0
	fi

	# A broken third-party apt repo (e.g. missing GPG key) must not block kiosk setup.
	apt_update || true

	if sudo apt-get install -y libnlopt0; then
		echo "installed libnlopt0"
	else
		echo "WARNING: failed to install libnlopt0 — fix apt repos or install manually" >&2
	fi
}

is_linux_gnome() {
	[[ "$(uname -s)" == "Linux" ]] || return 1
	if is_gdm_installed; then
		return 0
	fi
	if command -v gsettings >/dev/null 2>&1; then
		return 0
	fi
	[[ -d /etc/gdm3 ]] || [[ -d /etc/gdm ]]
}

configure_kiosk() {
	if ! is_linux_gnome; then
		echo "skipping kiosk setup: not Linux with GNOME/GDM"
		return 0
	fi

	echo "configuring wine cart kiosk (keep screen on, no sleep)..."

	for target in sleep.target suspend.target hibernate.target hybrid-sleep.target; do
		sudo systemctl mask "$target" 2>/dev/null || true
	done

	sudo mkdir -p /etc/systemd/logind.conf.d
	write_if_changed /etc/systemd/logind.conf.d/99-vino-kiosk.conf <<'EOF'
[Login]
IdleAction=ignore
IdleActionSec=0
HandleLidSwitch=ignore
HandleLidSwitchExternalPower=ignore
HandleLidSwitchDocked=ignore
EOF
	# Restarting systemd-logind kills the graphical session. Hot reload runs
	# this script on every unpack, so leave logind alone and apply on reboot.
	if [[ "${WROTE:-0}" == 1 ]]; then
		echo "NOTE: logind idle settings written. Reboot for IdleAction to apply. Not restarting systemd-logind."
	fi

	sudo mkdir -p /etc/dconf/db/local.d
	write_if_changed /etc/dconf/db/local.d/01-vino-kiosk <<'EOF'
[org/gnome/desktop/session]
idle-delay=uint32 0

[org/gnome/desktop/screensaver]
lock-enabled=false
lock-delay=uint32 0

[org/gnome/settings-daemon/plugins/power]
sleep-inactive-ac-type='nothing'
sleep-inactive-battery-type='nothing'
sleep-inactive-ac-timeout=0
sleep-inactive-battery-timeout=0
idle-dim=false
EOF

	sudo mkdir -p /etc/dconf/profile
	write_if_changed /etc/dconf/profile/user <<'EOF'
user-db:user
system-db:local
EOF

	write_if_changed /etc/dconf/profile/gdm <<'EOF'
user-db:gdm
system-db:local
EOF

	sudo dconf update

	if id gdm &>/dev/null; then
		sudo -u gdm dbus-run-session -- gsettings set org.gnome.desktop.session idle-delay 0 || true
		sudo -u gdm dbus-run-session -- gsettings set org.gnome.settings-daemon.plugins.power sleep-inactive-ac-type 'nothing' || true
		sudo -u gdm dbus-run-session -- gsettings set org.gnome.settings-daemon.plugins.power sleep-inactive-battery-type 'nothing' || true
	fi

	if [[ -f /etc/default/grub ]]; then
		if grep -q 'consoleblank=0' /etc/default/grub; then
			echo "GRUB already has consoleblank=0"
		else
			sudo sed -i '/^GRUB_CMDLINE_LINUX_DEFAULT=/ s/"\(.*\)"/"\1 consoleblank=0"/' /etc/default/grub
			if command -v update-grub >/dev/null 2>&1; then
				sudo update-grub
			elif command -v grub-mkconfig >/dev/null 2>&1; then
				sudo grub-mkconfig -o /boot/grub/grub.cfg
			fi
			echo "NOTE: reboot may be required for GRUB consoleblank=0 to take effect"
		fi
	fi

	echo "kiosk setup complete"
}

# Sysfs directories of the display controllers (PCI class 0x03).
display_controllers() {
	local dev
	for dev in "$SYS_ROOT"/bus/pci/devices/*; do
		[[ -r "$dev/class" ]] || continue
		if [[ "$(<"$dev/class")" == 0x03* ]]; then
			echo "$dev"
		fi
	done
}

has_nvidia_gpu() {
	local dev
	while read -r dev; do
		if [[ "$(<"$dev/vendor")" == "$NVIDIA_VENDOR" ]]; then
			return 0
		fi
	done < <(display_controllers)
	return 1
}

# Prints "nvidia" or "other" for each connector that has a monitor attached.
connected_monitor_gpus() {
	local connector vendor
	for connector in "$SYS_ROOT"/class/drm/card*-*; do
		[[ -r "$connector/status" ]] || continue
		[[ "$(<"$connector/status")" == connected ]] || continue
		vendor="$(cat "$connector/device/device/vendor" 2>/dev/null || true)"
		if [[ "$vendor" == "$NVIDIA_VENDOR" ]]; then
			echo nvidia
		else
			echo other
		fi
	done
}

initramfs_loads_nvidia_drm() {
	command -v lsinitramfs >/dev/null 2>&1 || return 1
	local image
	image="$FS_ROOT/boot/initrd.img-$(uname -r)"
	[[ -f "$image" ]] || return 1
	lsinitramfs "$image" 2>/dev/null | grep -q 'nvidia-drm\.ko'
}

# Keep the desktop off an NVIDIA card that no monitor is plugged into. If that card drops off
# the bus while Xorg or GNOME holds it, their threads hang in the kernel and only a power cycle
# recovers the machine. CUDA needs only the nvidia and nvidia_uvm modules.
isolate_display_from_nvidia() {
	if [[ "$(uname -s)" != "Linux" ]]; then
		echo "skipping NVIDIA display isolation: not Linux"
		return 0
	fi
	if [[ "${VINO_SKIP_GPU_ISOLATION:-0}" == 1 ]]; then
		echo "skipping NVIDIA display isolation: VINO_SKIP_GPU_ISOLATION=1"
		return 0
	fi
	if ! has_nvidia_gpu; then
		echo "skipping NVIDIA display isolation: no NVIDIA GPU"
		return 0
	fi

	local monitors
	monitors="$(connected_monitor_gpus | sort -u | tr '\n' ' ')"
	case "$monitors" in
	"other ") ;;
	"")
		echo "skipping NVIDIA display isolation: no monitor detected, cannot tell which GPU drives it"
		return 0
		;;
	*)
		echo "skipping NVIDIA display isolation: a monitor is plugged into the NVIDIA card"
		return 0
		;;
	esac

	echo "monitor is on another GPU; keeping the desktop off the NVIDIA card..."
	write_if_changed "$FS_ROOT/etc/modprobe.d/vino-nvidia-compute-only.conf" <<'EOF'
# Written by the viam-pouring-demo first_run.sh. The monitor is on another GPU, so the NVIDIA
# card is used for CUDA only. Delete this file (and run update-initramfs -u) to undo.
install nvidia_drm /bin/false
install nvidia_modeset /bin/false
EOF
	if [[ "${WROTE:-0}" != 1 ]]; then
		return 0
	fi

	if initramfs_loads_nvidia_drm; then
		if command -v update-initramfs >/dev/null 2>&1; then
			echo "nvidia_drm is in the initramfs; rebuilding it..."
			sudo update-initramfs -u || echo "WARNING: update-initramfs failed; nvidia_drm will still load at boot" >&2
		else
			echo "WARNING: nvidia_drm is in the initramfs and update-initramfs is missing; rebuild the initramfs manually" >&2
		fi
	fi
	echo "NOTE: reboot for the NVIDIA display isolation to take effect. Not unloading nvidia_drm now."
}

gdm_custom_conf() {
	local conf
	for conf in "$FS_ROOT/etc/gdm3/custom.conf" "$FS_ROOT/etc/gdm/custom.conf"; do
		if [[ -f "$conf" ]]; then
			echo "$conf"
			return 0
		fi
	done
	return 1
}

kiosk_user_exists() {
	id "$KIOSK_USER" >/dev/null 2>&1
}

configure_autologin() {
	if [[ "${VINO_SKIP_KIOSK_BROWSER:-0}" == 1 ]]; then
		echo "skipping auto-login: VINO_SKIP_KIOSK_BROWSER=1"
		return 0
	fi
	local conf
	if ! conf="$(gdm_custom_conf)"; then
		echo "skipping auto-login: no GDM custom.conf"
		return 0
	fi
	if ! kiosk_user_exists; then
		echo "skipping auto-login: user $KIOSK_USER does not exist"
		return 0
	fi

	echo "configuring GDM auto-login for $KIOSK_USER..."
	# Process substitution, not a pipe: a pipe would run write_if_changed in a subshell and lose WROTE.
	write_if_changed "$conf" < <(awk -v user="$KIOSK_USER" '
		function emit() {
			print "AutomaticLoginEnable=true"
			print "AutomaticLogin=" user
			done = 1
		}
		/^\[/ {
			in_daemon = ($0 ~ /^\[daemon\][[:space:]]*$/)
			print
			if (in_daemon && !done) emit()
			next
		}
		in_daemon && /^[[:space:]]*AutomaticLogin(Enable)?[[:space:]]*=/ { next }
		{ print }
		END {
			if (!done) {
				print "[daemon]"
				emit()
			}
		}
	' "$conf")
	if [[ "${WROTE:-0}" == 1 ]]; then
		echo "NOTE: auto-login applies the next time GDM starts (reboot). Not restarting GDM."
	fi
}

# Prints "host port" for the kiosk URL so the service can wait for the web server.
kiosk_host_port() {
	local rest="${KIOSK_URL#*://}"
	local authority="${rest%%/*}"
	local host="${authority%%:*}"
	local port=80
	if [[ "$authority" == *:* ]]; then
		port="${authority##*:}"
	elif [[ "$KIOSK_URL" == https://* ]]; then
		port=443
	fi
	echo "$host $port"
}

install_kiosk_browser() {
	if [[ "${VINO_SKIP_KIOSK_BROWSER:-0}" == 1 ]]; then
		echo "skipping kiosk browser: VINO_SKIP_KIOSK_BROWSER=1"
		return 0
	fi
	if ! is_linux_gnome; then
		echo "skipping kiosk browser: not Linux with GNOME/GDM"
		return 0
	fi
	if ! kiosk_user_exists; then
		echo "skipping kiosk browser: user $KIOSK_USER does not exist"
		return 0
	fi
	local firefox
	if ! firefox="$(command -v firefox)"; then
		echo "WARNING: firefox is not installed; not installing the kiosk browser service" >&2
		return 0
	fi

	local host port
	read -r host port < <(kiosk_host_port)
	# systemd expands % specifiers in unit files.
	local unit_url="${KIOSK_URL//%/%%}"

	echo "installing kiosk browser service for $KIOSK_USER ($KIOSK_URL)..."
	local policies="$FS_ROOT/etc/firefox/policies/policies.json"
	if [[ -f "$policies" ]] && ! grep -q 'browser.sessionstore.resume_from_crash' "$policies"; then
		echo "WARNING: $policies exists and is not ours; leaving it. Firefox may show first-run or restore pages." >&2
	else
		write_if_changed "$policies" <<'EOF'
{
  "policies": {
    "DontCheckDefaultBrowser": true,
    "OverrideFirstRunPage": "",
    "OverridePostUpdatePage": "",
    "UserMessaging": {
      "SkipOnboarding": true
    },
    "Preferences": {
      "browser.sessionstore.resume_from_crash": {
        "Value": false,
        "Status": "locked"
      }
    }
  }
}
EOF
	fi

	# ConditionUser keeps the browser out of the GDM greeter's own graphical session.
	# The start waits for the web server because Firefox does not retry a refused connection.
	write_if_changed "$FS_ROOT/etc/systemd/user/vino-kiosk.service" <<EOF
[Unit]
Description=Vino cart frontend in a kiosk browser
PartOf=graphical-session.target
After=graphical-session.target
ConditionUser=$KIOSK_USER
StartLimitIntervalSec=0

[Service]
ExecStartPre=/bin/bash -c 'until (exec 3<>/dev/tcp/$host/$port) 2>/dev/null; do sleep 2; done'
ExecStart=$firefox --kiosk $unit_url
Restart=always
RestartSec=3
TimeoutStartSec=infinity

[Install]
WantedBy=graphical-session.target
EOF
	local unit_changed="${WROTE:-0}"

	local wants="$FS_ROOT/etc/systemd/user/graphical-session.target.wants"
	if [[ ! -L "$wants/vino-kiosk.service" ]]; then
		sudo mkdir -p "$wants"
		sudo ln -sfn ../vino-kiosk.service "$wants/vino-kiosk.service"
		echo "enabled vino-kiosk.service for graphical sessions"
		unit_changed=1
	fi
	if [[ "$unit_changed" == 1 ]]; then
		echo "NOTE: the kiosk browser starts at the next login of $KIOSK_USER (reboot). Not starting it now."
	fi
}

main() {
	ensure_gdm
	configure_kiosk
	# A failing first run blocks every later config change on the machine, so the optional
	# steps below warn instead of failing.
	configure_autologin || echo "WARNING: auto-login setup failed" >&2
	install_kiosk_browser || echo "WARNING: kiosk browser setup failed" >&2
	isolate_display_from_nvidia || echo "WARNING: NVIDIA display isolation failed" >&2
	install_deps
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
	main
fi
