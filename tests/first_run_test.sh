#!/usr/bin/env bash
# Tests for the parts of first_run.sh that decide what to write. Everything runs against a
# scratch tree; nothing touches the real /sys or /etc.

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRATCH="$(mktemp -d)"
trap 'rm -rf "$SCRATCH"' EXIT

export VINO_SYS_ROOT="$SCRATCH/sys"
export VINO_FS_ROOT="$SCRATCH/fs"
SHIMS="$SCRATCH/shims"
mkdir -p "$SHIMS"
printf '#!/bin/sh\n' >"$SHIMS/firefox"
printf '#!/bin/sh\ncat "%s"\n' "$SCRATCH/initramfs-listing" >"$SHIMS/lsinitramfs"
printf '#!/bin/sh\necho "$*" >>"%s"\n' "$SCRATCH/update-initramfs.calls" >"$SHIMS/update-initramfs"
chmod +x "$SHIMS"/*
PATH="$SHIMS:$PATH"

# shellcheck source=first_run.sh
source "$REPO_ROOT/first_run.sh"
set +e

sudo() { "$@"; }
is_linux_gnome() { return 0; }
id() { [[ "$1" == viam ]]; }
uname() {
	case "$1" in
	-s) echo Linux ;;
	-r) echo test-kernel ;;
	esac
}

FAILURES=0
CURRENT=""

fail() {
	echo "FAIL [$CURRENT]: $1" >&2
	FAILURES=$((FAILURES + 1))
}

assert_file_has() {
	grep -qF -- "$2" "$1" 2>/dev/null || fail "$1 is missing: $2"
}

assert_file_lacks() {
	if grep -qF -- "$2" "$1" 2>/dev/null; then
		fail "$1 should not contain: $2"
	fi
}

assert_absent() {
	[[ ! -e "$1" ]] || fail "$1 should not exist"
}

assert_eq() {
	[[ "$1" == "$2" ]] || fail "expected '$2', got '$1'"
}

MODPROBE_CONF="$VINO_FS_ROOT/etc/modprobe.d/vino-nvidia-compute-only.conf"
GDM_CONF="$VINO_FS_ROOT/etc/gdm3/custom.conf"
KIOSK_UNIT="$VINO_FS_ROOT/etc/systemd/user/vino-kiosk.service"
KIOSK_LINK="$VINO_FS_ROOT/etc/systemd/user/graphical-session.target.wants/vino-kiosk.service"
POLICIES="$VINO_FS_ROOT/etc/firefox/policies/policies.json"

start() {
	CURRENT="$1"
	rm -rf "$VINO_SYS_ROOT" "$VINO_FS_ROOT" "$SCRATCH/update-initramfs.calls"
	mkdir -p "$VINO_SYS_ROOT/bus/pci/devices" "$VINO_SYS_ROOT/class/drm" "$VINO_FS_ROOT/boot"
	: >"$SCRATCH/initramfs-listing"
	: >"$VINO_FS_ROOT/boot/initrd.img-test-kernel"
	unset VINO_SKIP_GPU_ISOLATION VINO_SKIP_KIOSK_BROWSER
	KIOSK_USER=viam
	KIOSK_URL=http://localhost:9999
}

add_gpu() {
	local address="$1" vendor="$2"
	mkdir -p "$VINO_SYS_ROOT/bus/pci/devices/$address"
	echo 0x030000 >"$VINO_SYS_ROOT/bus/pci/devices/$address/class"
	echo "$vendor" >"$VINO_SYS_ROOT/bus/pci/devices/$address/vendor"
}

add_connector() {
	local name="$1" vendor="$2" status="$3"
	mkdir -p "$VINO_SYS_ROOT/class/drm/$name/device/device"
	echo "$status" >"$VINO_SYS_ROOT/class/drm/$name/status"
	echo "$vendor" >"$VINO_SYS_ROOT/class/drm/$name/device/device/vendor"
}

# The layout both wine carts have: monitor on the AMD iGPU, nothing plugged into the NVIDIA card.
cart_gpus() {
	add_gpu 0000:05:00.0 0x10de
	add_gpu 0000:c6:00.0 0x1002
	add_connector card1-DP-1 0x10de disconnected
	add_connector card1-HDMI-A-1 0x10de disconnected
	add_connector card2-HDMI-A-2 0x1002 connected
	add_connector card2-Writeback-1 0x1002 unknown
}

start "isolation: monitor on the other GPU blocks the NVIDIA display modules"
cart_gpus
isolate_display_from_nvidia >/dev/null
assert_file_has "$MODPROBE_CONF" "install nvidia_drm /bin/false"
assert_file_has "$MODPROBE_CONF" "install nvidia_modeset /bin/false"
assert_file_lacks "$MODPROBE_CONF" "nvidia_uvm"
assert_absent "$SCRATCH/update-initramfs.calls"

start "isolation: rebuilds the initramfs once when it carries nvidia-drm"
cart_gpus
echo "usr/lib/modules/test-kernel/updates/dkms/nvidia-drm.ko.zst" >"$SCRATCH/initramfs-listing"
isolate_display_from_nvidia >/dev/null
isolate_display_from_nvidia >/dev/null
assert_eq "$(wc -l <"$SCRATCH/update-initramfs.calls" | tr -d ' ')" 1

start "isolation: skipped when a monitor is plugged into the NVIDIA card"
cart_gpus
add_connector card1-DP-2 0x10de connected
isolate_display_from_nvidia >/dev/null
assert_absent "$MODPROBE_CONF"

start "isolation: skipped when only the NVIDIA card has a monitor"
add_gpu 0000:01:00.0 0x10de
add_connector card0-HDMI-A-1 0x10de connected
isolate_display_from_nvidia >/dev/null
assert_absent "$MODPROBE_CONF"

start "isolation: skipped when no monitor is detected"
add_gpu 0000:05:00.0 0x10de
add_gpu 0000:c6:00.0 0x1002
add_connector card2-HDMI-A-2 0x1002 disconnected
isolate_display_from_nvidia >/dev/null
assert_absent "$MODPROBE_CONF"

start "isolation: skipped without an NVIDIA GPU"
add_gpu 0000:c6:00.0 0x1002
add_connector card2-HDMI-A-2 0x1002 connected
isolate_display_from_nvidia >/dev/null
assert_absent "$MODPROBE_CONF"

start "isolation: skipped by VINO_SKIP_GPU_ISOLATION"
cart_gpus
VINO_SKIP_GPU_ISOLATION=1 isolate_display_from_nvidia >/dev/null
assert_absent "$MODPROBE_CONF"

write_stock_gdm_conf() {
	mkdir -p "$(dirname "$GDM_CONF")"
	cat >"$GDM_CONF" <<'EOF'
# GDM configuration storage

[daemon]
# Uncomment the line below to force the login screen to use Xorg
#WaylandEnable=false

# Enabling automatic login
#  AutomaticLoginEnable = true
#  AutomaticLogin = user1

[security]

[debug]
#Enable=true
EOF
}

start "auto-login: added to the stock GDM config"
write_stock_gdm_conf
configure_autologin >/dev/null
assert_file_has "$GDM_CONF" "AutomaticLoginEnable=true"
assert_file_has "$GDM_CONF" "AutomaticLogin=viam"
assert_file_has "$GDM_CONF" "#WaylandEnable=false"
assert_file_has "$GDM_CONF" "[security]"
assert_eq "$(sed -n '/^\[daemon\]/{n;p;}' "$GDM_CONF")" "AutomaticLoginEnable=true"

start "auto-login: a second run changes nothing"
write_stock_gdm_conf
configure_autologin >/dev/null
cp "$GDM_CONF" "$SCRATCH/gdm.before"
configure_autologin >/dev/null
cmp -s "$GDM_CONF" "$SCRATCH/gdm.before" || fail "second run rewrote custom.conf"

start "auto-login: replaces another user's auto-login"
mkdir -p "$(dirname "$GDM_CONF")"
printf '[daemon]\nAutomaticLoginEnable = false\nAutomaticLogin = someone\n\n[security]\n' >"$GDM_CONF"
configure_autologin >/dev/null
assert_file_has "$GDM_CONF" "AutomaticLogin=viam"
assert_file_lacks "$GDM_CONF" "someone"
assert_file_lacks "$GDM_CONF" "AutomaticLoginEnable = false"
assert_eq "$(grep -c '^AutomaticLogin' "$GDM_CONF")" 2

start "auto-login: adds a [daemon] section when there is none"
mkdir -p "$(dirname "$GDM_CONF")"
printf '[security]\n' >"$GDM_CONF"
configure_autologin >/dev/null
assert_eq "$(tail -n 3 "$GDM_CONF" | tr '\n' ' ')" "[daemon] AutomaticLoginEnable=true AutomaticLogin=viam "

start "auto-login: skipped when the kiosk user does not exist"
write_stock_gdm_conf
KIOSK_USER=nobody-here
configure_autologin >/dev/null
assert_file_lacks "$GDM_CONF" "AutomaticLogin=nobody-here"

start "auto-login: skipped by VINO_SKIP_KIOSK_BROWSER"
write_stock_gdm_conf
VINO_SKIP_KIOSK_BROWSER=1 configure_autologin >/dev/null
assert_file_lacks "$GDM_CONF" "AutomaticLogin=viam"

start "kiosk URL: host and port"
assert_eq "$(kiosk_host_port)" "localhost 9999"
KIOSK_URL=http://cart.local/app
assert_eq "$(kiosk_host_port)" "cart.local 80"
KIOSK_URL=https://cart.local
assert_eq "$(kiosk_host_port)" "cart.local 443"
KIOSK_URL=http://127.0.0.1:8080/index.html
assert_eq "$(kiosk_host_port)" "127.0.0.1 8080"

start "kiosk browser: installs and enables the user service"
install_kiosk_browser >/dev/null
assert_file_has "$KIOSK_UNIT" "ExecStart=$SHIMS/firefox --kiosk http://localhost:9999"
assert_file_has "$KIOSK_UNIT" "/dev/tcp/localhost/9999"
assert_file_has "$KIOSK_UNIT" "ConditionUser=viam"
assert_file_has "$KIOSK_UNIT" "Restart=always"
assert_file_has "$KIOSK_UNIT" "WantedBy=graphical-session.target"
[[ -L "$KIOSK_LINK" && -f "$KIOSK_LINK" ]] || fail "service is not enabled for graphical-session.target"
assert_file_has "$POLICIES" "browser.sessionstore.resume_from_crash"

start "kiosk browser: honours VINO_KIOSK_URL and escapes % for systemd"
KIOSK_URL="http://localhost:8080/a%20b"
install_kiosk_browser >/dev/null
assert_file_has "$KIOSK_UNIT" "--kiosk http://localhost:8080/a%%20b"
assert_file_has "$KIOSK_UNIT" "/dev/tcp/localhost/8080"

start "kiosk browser: leaves someone else's Firefox policies alone"
mkdir -p "$(dirname "$POLICIES")"
echo '{"policies": {"DisableTelemetry": true}}' >"$POLICIES"
install_kiosk_browser >/dev/null 2>&1
assert_file_has "$POLICIES" "DisableTelemetry"
assert_file_lacks "$POLICIES" "resume_from_crash"
assert_file_has "$KIOSK_UNIT" "Restart=always"

start "kiosk browser: skipped when the kiosk user does not exist"
KIOSK_USER=nobody-here
install_kiosk_browser >/dev/null
assert_absent "$KIOSK_UNIT"

start "kiosk browser: skipped by VINO_SKIP_KIOSK_BROWSER"
VINO_SKIP_KIOSK_BROWSER=1 install_kiosk_browser >/dev/null
assert_absent "$KIOSK_UNIT"

if [[ "$FAILURES" -gt 0 ]]; then
	echo "$FAILURES assertion(s) failed" >&2
	exit 1
fi
echo "first_run tests passed"
