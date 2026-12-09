#!/usr/bin/env bash
# WinSentinel Monitoring Agent - Linux installer.
# Runs as the current (non-root) user; registers autostart via systemd --user.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_DIR="${WINSENTINEL_INSTALL_DIR:-$HOME/.local/share/winsentinel}"
SERVER_URL_DEFAULT="http://monitor-cloudd.test/api"

echo "=================================================="
echo "   WinSentinel Monitoring Agent - Linux Installer  "
echo "=================================================="

# Launched by double-click ("Run as a Program"), the terminal window closes as
# soon as the script ends: keep it open so the user can read the result.
pause_before_exit() {
    if [ -t 0 ]; then
        echo
        read -rp "Press Enter to close this window..." _ || true
    fi
}
trap 'status=$?; if [ $status -ne 0 ]; then echo "[ERROR] Installation failed (exit code $status)."; fi; pause_before_exit' EXIT

# Optional tools: active-window tracking needs xdotool, idle time needs xprintidle.
# Each is installed on its own, so one the distro does not package (Fedora has
# no xprintidle) does not stop the other from installing.
install_optional_package() {
    local pkg="$1"
    if command -v "$pkg" >/dev/null 2>&1; then
        return 0
    fi
    echo "[INFO] Installing optional dependency: $pkg"
    if command -v apt-get >/dev/null 2>&1; then
        sudo -n apt-get install -y "$pkg" >/dev/null 2>&1
    elif command -v dnf >/dev/null 2>&1; then
        sudo -n dnf install -y "$pkg" >/dev/null 2>&1
    elif command -v pacman >/dev/null 2>&1; then
        sudo -n pacman -S --noconfirm --needed "$pkg" >/dev/null 2>&1
    else
        false
    fi || echo "[WARN] Could not install $pkg. Tracking that needs it stays off; install it manually if your distro has it."
}

if ! command -v xdotool >/dev/null 2>&1 || ! command -v xprintidle >/dev/null 2>&1; then
    # Ask for the password once, up front, and say why. If it is refused or
    # there is no terminal to type it in, skip the optional tools instead of
    # prompting again for every package (each sudo call below uses -n).
    have_sudo=0
    if sudo -n true 2>/dev/null; then
        have_sudo=1
    elif [ -t 0 ]; then
        echo "[INFO] xdotool / xprintidle are missing. Your password is needed to install them"
        echo "       (nothing is shown while you type it). Press Ctrl+D to skip."
        if sudo -v; then
            have_sudo=1
        fi
    fi

    if [ "$have_sudo" -eq 1 ]; then
        if command -v apt-get >/dev/null 2>&1; then
            sudo -n apt-get update -qq || true
        fi
        install_optional_package xdotool
        install_optional_package xprintidle
    else
        echo "[WARN] Skipping xdotool / xprintidle install (no sudo). The agent still installs;"
        echo "       install them later with your package manager for full tracking."
    fi
fi

if [ "${XDG_SESSION_TYPE:-}" = "wayland" ]; then
    case "${XDG_CURRENT_DESKTOP:-}" in
        *KDE*)
            # KDE Plasma Wayland is supported: KWin reports the active window,
            # the compositor reports idle time, spectacle takes screenshots.
            if ! command -v spectacle >/dev/null 2>&1; then
                echo "[WARN] spectacle is not installed; screenshots need it on KDE Wayland."
                echo "       Install the 'spectacle' (Fedora/Arch) or 'kde-spectacle' (Debian/Ubuntu) package."
            fi
            ;;
        *GNOME*)
            # The agent installs its own GNOME Shell extension for the active
            # window; GNOME loads it at the next login.
            echo "[INFO] GNOME Wayland: full app tracking starts after your next log out / log in."
            ;;
        *)
            # Screenshots go through xdg-desktop-portal there; the active
            # window is still only visible for XWayland apps.
            echo "[WARN] This is a Wayland session on a desktop other than KDE Plasma or GNOME."
            echo "       Screenshots work through xdg-desktop-portal, but active-window"
            echo "       tracking will be incomplete; log in with an X11/Xorg session for"
            echo "       full tracking."
            ;;
    esac
fi

mkdir -p "$INSTALL_DIR/configs" "$INSTALL_DIR/data" "$INSTALL_DIR/logs"

# Reinstalling over a running install: stop it first. The watchdog goes first,
# or it starts the agent again straight away.
if command -v systemctl >/dev/null 2>&1; then
    systemctl --user stop winsentinel-watchdog.service 2>/dev/null || true
    systemctl --user stop winsentinel-agent.service 2>/dev/null || true
fi
pkill -f "$INSTALL_DIR/watchdog" 2>/dev/null || true
pkill -f "$INSTALL_DIR/agent" 2>/dev/null || true

# Copy to a temporary name and rename over the old file. Writing straight into
# a binary that is still running fails with "Text file busy"; a rename does not.
install_file() {
    local src="$1" dest="$2"
    cp "$src" "$dest.new"
    chmod +x "$dest.new"
    mv -f "$dest.new" "$dest"
}

install_file "$SCRIPT_DIR/agent" "$INSTALL_DIR/agent"
install_file "$SCRIPT_DIR/watchdog" "$INSTALL_DIR/watchdog"
install_file "$SCRIPT_DIR/uninstall.sh" "$INSTALL_DIR/uninstall.sh"

SERVER_URL="$SERVER_URL_DEFAULT"
EMPLOYEE_ID=""
EMPLOYEE_NAME="Employee"

if [ -f "$SCRIPT_DIR/installer_config.json" ]; then
    SERVER_URL=$(sed -n 's/.*"server_url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$SCRIPT_DIR/installer_config.json" | head -n1)
    EMPLOYEE_ID=$(sed -n 's/.*"employee_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$SCRIPT_DIR/installer_config.json" | head -n1)
    EMPLOYEE_NAME=$(sed -n 's/.*"employee_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$SCRIPT_DIR/installer_config.json" | head -n1)
    [ -z "$SERVER_URL" ] && SERVER_URL="$SERVER_URL_DEFAULT"
fi

if [ -z "$EMPLOYEE_ID" ]; then
    read -rp "Enter Server API URL (default: $SERVER_URL_DEFAULT): " input_url
    SERVER_URL="${input_url:-$SERVER_URL_DEFAULT}"
    read -rp "Enter Employee Key / Connection ID: " EMPLOYEE_ID
fi

MACHINE_NAME="$(hostname)"
CONFIG_PATH="$INSTALL_DIR/configs/agent.yaml"

cat > "$CONFIG_PATH" <<EOF
server:
  api_url: "$SERVER_URL"
  heartbeat_interval_sec: 15
  employee_id: "$EMPLOYEE_ID"
  machine_name: "$MACHINE_NAME"

web_server:
  enabled: true
  host: "0.0.0.0"
  port: 8080
  auto_open: false

database:
  path: "data/agent.db"
  max_open_conns: 1
  max_idle_conns: 1

logger:
  dir: "logs"
  level: "info"
  max_size_mb: 10
  max_backups: 5
  max_age_days: 30
  compress: true

app_tracker:
  enabled: true
  poll_interval_sec: 1

browser_tracker:
  enabled: true
  poll_interval_sec: 1

screenshot:
  enabled: true
  interval_sec: 30
  quality: 80
  storage_dir: "data/screenshots"

input:
  enabled: true
  poll_interval_sec: 1
  idle_threshold_sec: 60

sync:
  enabled: true
  interval_sec: 5
  batch_size: 50
EOF

echo "[INFO] Config written to $CONFIG_PATH"

# Register the agent for autostart (writes + enables the systemd --user unit
# via the agent's own -install flag, internal/autostart/autostart_linux.go).
"$INSTALL_DIR/agent" -config "$CONFIG_PATH" -install

# Register the watchdog as its own systemd --user unit (mirrors the second
# registry entry the Windows Installer.exe writes for watchdog.exe).
SYSTEMD_USER_DIR="$HOME/.config/systemd/user"
mkdir -p "$SYSTEMD_USER_DIR"
cat > "$SYSTEMD_USER_DIR/winsentinel-watchdog.service" <<EOF
[Unit]
Description=WinSentinel Monitoring Agent Watchdog
After=graphical-session.target

[Service]
Type=simple
ExecStart="$INSTALL_DIR/watchdog" -config "$CONFIG_PATH" -agent "$INSTALL_DIR/agent"
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
EOF

systemctl --user daemon-reload
systemctl --user enable --now winsentinel-agent.service
systemctl --user enable --now winsentinel-watchdog.service

echo "=================================================="
echo " WinSentinel Monitoring Agent installed and running!"
echo "   User:    $EMPLOYEE_NAME"
echo "   Key:     $EMPLOYEE_ID"
echo "   Machine: $MACHINE_NAME"
echo "   To uninstall: $INSTALL_DIR/uninstall.sh"
echo "=================================================="
