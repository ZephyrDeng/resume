#!/usr/bin/env bash
# 把 Homebrew tap 更新到已发布的版本：./brew.sh v1.2.3。release.sh 会调用，失败后可以单独重跑
set -euo pipefail
tag=${1:-} v=${1#v}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "用法：./brew.sh v1.2.3" >&2; exit 1; }
tap=ZephyrDeng/homebrew-tap
base=https://github.com/ZephyrDeng/resume/releases/download/$tag
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

git clone -q "https://github.com/$tap.git" "$tmp/tap"
if grep -qs "version \"$v\"" "$tmp/tap/Formula/resume.rb"; then echo "Homebrew 已是 $tag"; exit; fi

mkdir "$tmp/dist" "$tmp/bottles"
gh release download "$tag" -R ZephyrDeng/resume -D "$tmp/dist"
(cd "$tmp/dist" && shasum -a 256 -c checksums.txt)

# 没有 bottle 时 brew 按源码构建处理，要求 Command Line Tools 是最新版，所以把同一个程序再打成 bottle
export COPYFILE_DISABLE=1
for target in Darwin_arm64/arm64_monterey Darwin_x86_64/monterey Linux_aarch64/arm64_linux Linux_x86_64/x86_64_linux; do # monterey 是 Go 支持的最低 macOS，新系统会向下匹配
  IFS=/ read -r name bottle <<< "$target"
  keg=$tmp/$bottle/resume/$v
  mkdir -p "$keg/bin"
  tar -xzf "$tmp/dist/resume_$name.tar.gz" -C "$keg"
  mv "$keg/resume" "$keg/bin/resume"
  tar --no-xattrs -czf "$tmp/bottles/resume-$v.$bottle.bottle.tar.gz" -C "$tmp/$bottle" resume
done

archive() { printf 'url "%s/resume_%s.tar.gz"\n      sha256 "%s"' "$base" "$1" "$(awk -v name="resume_$1.tar.gz" '$2 == name {print $1}' "$tmp/dist/checksums.txt")"; }
bottle() { shasum -a 256 "$tmp/bottles/resume-$v.$1.bottle.tar.gz" | cut -d' ' -f1; }
mkdir -p "$tmp/tap/Formula"
cat > "$tmp/tap/Formula/resume.rb" <<RUBY
class Resume < Formula
  desc "Search local coding agent sessions and resume them in their Git worktrees"
  homepage "https://github.com/ZephyrDeng/resume"
  version "$v"
  license "MIT"

  bottle do
    root_url "https://github.com/$tap/releases/download/resume-$v"
    sha256 cellar: :any_skip_relocation, arm64_monterey: "$(bottle arm64_monterey)"
    sha256 cellar: :any_skip_relocation, monterey:       "$(bottle monterey)"
    sha256 cellar: :any_skip_relocation, arm64_linux:    "$(bottle arm64_linux)"
    sha256 cellar: :any_skip_relocation, x86_64_linux:   "$(bottle x86_64_linux)"
  end

  on_macos do
    on_arm do
      $(archive Darwin_arm64)
    end
    on_intel do
      $(archive Darwin_x86_64)
    end
  end

  on_linux do
    on_arm do
      $(archive Linux_aarch64)
    end
    on_intel do
      $(archive Linux_x86_64)
    end
  end

  def install
    bin.install "resume"
    prefix.install "THIRD_PARTY_LICENSES"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/resume --version")
  end
end
RUBY

# bottle 先就位，再推 formula；中途失败时重跑会覆盖 bottle
gh release view "resume-$v" -R "$tap" >/dev/null 2>&1 || gh release create "resume-$v" -R "$tap" --title "resume $v" --notes "Homebrew bottles for $base"
gh release upload "resume-$v" "$tmp"/bottles/*.tar.gz -R "$tap" --clobber
cd "$tmp/tap"
git add Formula/resume.rb
git commit -qm "resume $v"
git push -q origin HEAD:main
echo "Homebrew 已更新到 $tag"
