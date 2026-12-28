#!/usr/bin/env bash
# 在本机测试、构建并发布：./release.sh v0.6.1 说明.md
set -euo pipefail
cd "$(dirname "$0")"
tag=${1:-} notes=${2:-}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && -s $notes ]] || { echo "用法：./release.sh v1.2.3 发布说明.md" >&2; exit 1; }
gh auth status >/dev/null
git fetch -q --tags origin
[[ -z $(git status --porcelain) ]] || { echo "工作区有未提交的改动" >&2; exit 1; }
[[ $(git rev-parse HEAD) == $(git rev-parse origin/main) ]] || { echo "HEAD 和 origin/main 不一致" >&2; exit 1; }
ci=$(gh run list --workflow ci.yml --commit "$(git rev-parse HEAD)" --event push -L 1 --json status,conclusion -q '.[] | .status + " " + .conclusion')
[[ $ci == "completed success" ]] || { echo "这个提交的 Linux CI 还没通过（${ci:-没有记录}），本机测不到 Linux" >&2; exit 1; }

go vet ./... && go mod tidy -diff && go test ./...

git tag "$tag" # resume --version 取自 tag，要先打再构建
trap 'git tag -d "$tag" >/dev/null; echo "没有发布，已删掉本地 tag $tag" >&2' ERR
rm -rf dist && mkdir -p dist/licenses
cp LICENSE dist/licenses/LICENSE
{
  echo "== Go"; cat "$(go env GOROOT)/LICENSE"
  go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . | sort -u | while read -r path dir; do
    echo; echo "== $path"; cat "$dir"/LICENSE*
  done
} > dist/licenses/THIRD_PARTY_LICENSES
export COPYFILE_DISABLE=1 # macOS 的 tar 会塞进 ._ 文件，更新器不认
for target in darwin/arm64/Darwin_arm64 darwin/amd64/Darwin_x86_64 linux/arm64/Linux_aarch64 linux/amd64/Linux_x86_64; do # 名字和 uname -s、uname -m 一致
  IFS=/ read -r os arch name <<< "$target"
  mkdir -p "dist/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/$name/resume" .
  tar --no-xattrs -czf "dist/resume_$name.tar.gz" -C "dist/$name" resume -C ../licenses LICENSE THIRD_PARTY_LICENSES
done
(cd dist && shasum -a 256 resume_*.tar.gz > checksums.txt)
[[ $("dist/$(uname -s)_$(uname -m)/resume" --version) == "$tag" ]]

git push origin "$tag"
trap 'echo "tag 已推送，Release 没建成；修好后重跑上面那行 gh release create" >&2' ERR
set -x
gh release create "$tag" dist/*.tar.gz dist/checksums.txt --verify-tag --title "$tag" --notes-file "$notes"
trap 'echo "Release 已发布，Homebrew 没更新；修好后重跑 ./brew.sh $tag" >&2' ERR
./brew.sh "$tag"
