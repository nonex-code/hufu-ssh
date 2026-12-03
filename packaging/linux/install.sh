#!/bin/sh
# Install the application icon and launcher for the current user. It works
# from the repository (packaging/linux/install.sh) and from the release archive
# (install-icons.sh, next to hufu-ssh.png and hufu-ssh.desktop).
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
if [ -f "$here/hufu-ssh.png" ] && [ -f "$here/hufu-ssh.desktop" ]; then
  icon="$here/hufu-ssh.png"
  desktop="$here/hufu-ssh.desktop"
else
  root=$(CDPATH= cd -- "$here/../.." && pwd)
  icon="$root/internal/gui/assets/logo-512.png"
  desktop="$root/packaging/linux/hufu-ssh.desktop"
fi

data=${XDG_DATA_HOME:-$HOME/.local/share}
mkdir -p "$data/icons/hicolor/512x512/apps" "$data/applications"
cp "$icon" "$data/icons/hicolor/512x512/apps/hufu-ssh.png"
cp "$desktop" "$data/applications/hufu-ssh.desktop"
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$data/applications" || true
echo "installed hufu-ssh.png and hufu-ssh.desktop in $data"
