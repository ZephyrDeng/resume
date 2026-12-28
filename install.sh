#!/bin/sh
# 安装最新稳定版到 ~/.local/bin：curl -fsSL https://raw.githubusercontent.com/ZephyrDeng/resume/main/install.sh | bash
set -eu

main() { # 整段读完才执行，下载中断时不会只跑一半
  base=https://github.com/ZephyrDeng/resume/releases/latest/download
  file="resume_$(uname -s)_$(uname -m).tar.gz"
  bin="$HOME/.local/bin"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cd "$tmp"

  curl -qfsSL --proto '=https' "$base/checksums.txt" -o checksums.txt
  awk -v name="$file" '$2 == name {print $1 "  " name}' checksums.txt > expected
  [ -s expected ] || { echo "No prebuilt binary for $(uname -s) $(uname -m)" >&2; exit 1; }
  curl -qfsSL --proto '=https' "$base/$file" -o "$file"
  if command -v sha256sum >/dev/null; then sha256sum -c expected; else shasum -a 256 -c expected; fi

  tar -xzf "$file" resume
  mkdir -p "$bin"
  install -m 755 resume "$bin/resume"
  echo "Installed $("$bin/resume" --version) to $bin/resume"
}

main
