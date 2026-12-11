#!/usr/bin/env bash
# Cross-compiles the Linux agent + watchdog binaries and copies the raw
# files (agent, watchdog, install.sh, uninstall.sh) next to the Windows
# downloads. monitor-cloudd zips them on demand per-download, the same way
# it already does for Installer.exe/uninstaller.exe (routes/web.php) - no
# pre-built archive needed here.
# Does not touch build.bat / the Windows build in any way.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

echo "=================================================="
echo "   Building Linux Agent Binaries                   "
echo "=================================================="

echo "Building agent (linux/amd64)..."
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/linux/agent ./cmd/agent

echo "Building watchdog (linux/amd64)..."
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/linux/watchdog ./cmd/watchdog

cp packaging/linux/install.sh dist/linux/install.sh
cp packaging/linux/uninstall.sh dist/linux/uninstall.sh
chmod +x dist/linux/install.sh dist/linux/uninstall.sh dist/linux/agent dist/linux/watchdog

# The pieces monitor-cloudd packs into each employee's .deb, plus the agent
# version for the package's Version field.
mkdir -p dist/linux/deb dist/linux/rpm
cp packaging/linux/deb/* dist/linux/deb/
cp packaging/linux/rpm/* dist/linux/rpm/
sed -n 's/^const CurrentVersion = "\(.*\)"/\1/p' internal/services/updater/updater.go > dist/linux/deb/VERSION

# What the server offers installed Linux agents for auto-update (their
# winsentinel-update.timer): the version this agent reports and its SHA-256.
# The server offers nothing while the two do not match the agent next to it.
printf '{"version":"%s","sha256":"%s"}\n' "$(tr -d '\r\n' < dist/linux/deb/VERSION)" \
    "$(sha256sum dist/linux/agent | cut -d' ' -f1)" > dist/linux/agent-manifest.json

for downloads_dir in "../nova-user-monitor/public/downloads" "../../web/monitor-cloudd/public/downloads" "/c/Projects/web/monitor-cloudd/public/downloads"; do
    if [ -d "$downloads_dir" ]; then
        mkdir -p "$downloads_dir/linux/deb" "$downloads_dir/linux/rpm"
        cp dist/linux/agent dist/linux/agent-manifest.json dist/linux/watchdog dist/linux/install.sh dist/linux/uninstall.sh "$downloads_dir/linux/"
        cp dist/linux/deb/* "$downloads_dir/linux/deb/"
        cp dist/linux/rpm/* "$downloads_dir/linux/rpm/"
    fi
done

echo "Done. Output: dist/linux/{agent,watchdog,install.sh,uninstall.sh,deb/,rpm/}"
