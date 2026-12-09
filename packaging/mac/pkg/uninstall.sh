#!/bin/bash
# Removes the WinSentinel agent installed by the .pkg, for every user:
#   sudo "/Library/Application Support/WinSentinel/uninstall.sh"
set -u

if [ "$(id -u)" != "0" ]; then
    exec sudo "$0" "$@"
fi

APP_DIR="/Library/Application Support/WinSentinel"

echo "Uninstalling WinSentinel Monitoring Agent..."

for home in /Users/*; do
    user="$(basename "$home")"
    uid="$(id -u "$user" 2>/dev/null)" || continue
    for label in com.winsentinel.watchdog com.winsentinel.agent; do
        launchctl bootout "gui/$uid/$label" 2>/dev/null || true
        rm -f "$home/Library/LaunchAgents/$label.plist"
    done
    rm -rf "$home/Library/Application Support/WinSentinel"
done

pkill -f "Application Support/WinSentinel/watchdog" 2>/dev/null || true
pkill -f "Application Support/WinSentinel/agent" 2>/dev/null || true

rm -rf "$APP_DIR"

echo "WinSentinel Monitoring Agent has been completely uninstalled."
