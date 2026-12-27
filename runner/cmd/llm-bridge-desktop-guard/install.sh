#!/usr/bin/env bash
# Builds the desktop guard from this tree and runs it on this Windows machine,
# from WSL, as the systemd user service llm-bridge-desktop-guard. Run it again
# to update it. It needs no administrator rights.
#
# Usage: runner/cmd/llm-bridge-desktop-guard/install.sh [maximum percent, default 90]
set -euo pipefail
cd "$(dirname "$0")"
maximum_percent=${1:-90}

local_app_data=$(cd /mnt/c && cmd.exe /c 'echo %LOCALAPPDATA%' 2>/dev/null | tr -d '\r')
folder="$(wslpath -u "$local_app_data")/llm-bridge"
taskkill=$(wslpath -u 'C:\Windows\System32\taskkill.exe')
name=llm-bridge-desktop-guard
mkdir -p "$folder"
version=$(git describe --always --dirty)
GOOS=windows GOARCH=amd64 go build -ldflags "-X main.Version=$version" -o "$folder/$name.new.exe" .

cat > "$HOME/.config/systemd/user/$name.service" <<UNIT
[Unit]
Description=Keeps Windows programs started from WSL from taking the machine away from its owner

[Service]
# Lets a service start Windows programs: the socket of WSL's first process.
Environment=WSL_INTEROP=/run/WSL/1_interop
# Ending the Linux side of a Windows program does not end the program.
ExecStartPre=-$taskkill /F /IM $name.exe
ExecStart=$folder/$name.exe -maximum-percent $maximum_percent
ExecStopPost=-$taskkill /F /IM $name.exe
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
UNIT
systemctl --user daemon-reload
systemctl --user stop "$name.service"
mv "$folder/$name.new.exe" "$folder/$name.exe"
systemctl --user enable --now "$name.service"
echo "installed $name $version; read what it stopped with: journalctl --user -u $name"
