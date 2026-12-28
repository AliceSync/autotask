#!/usr/bin/env bash
# Package the committed tree only. All Go operations use the local toolchain and cache.
set -euo pipefail
cd "$(dirname "$0")/.."
export LC_ALL=C TZ=UTC GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
export GOVCS='*:off' GONOPROXY=none GOPRIVATE='' GONOSUMDB='' GOFLAGS='' GOTELEMETRY=off
umask 022

version=${1:-}
number='(0|[1-9][0-9]*)'
if [[ $# != 1 || ! $version =~ ^$number\.$number\.$number(-rc\.[1-9][0-9]*)?$ ]]; then
  echo '用法  ./scripts/package-release.sh X.Y.Z[-rc.N]' >&2
  exit 2
fi
name="AutoTask-$version"
mkdir -p dist
if [[ -e dist/$name || -L dist/$name ]]; then
  echo "dist/$name 已存在，请先移走旧产物。" >&2
  exit 1
fi
work=$(mktemp -d "$PWD/dist/.release.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
out="$work/assets"
mkdir "$out"
commit=$(git rev-parse --verify HEAD)
epoch=$(git show -s --format=%ct "$commit")
host=$(go env GOHOSTARCH)

# The downloadable source ZIP contains exactly the version the binaries embed.
git archive --format=tar --prefix="$name/" "$commit" | tar -x -C "$work"
cd "$work"
printf '%s\n' "$version" > "$name/internal/buildinfo/VERSION"
touch -d "@$epoch" "$name/internal/buildinfo/VERSION"
find "$name" -type f -print | sort | zip -qX "$out/$name-source.zip" -@
cd "$name"
unformatted=$(gofmt -l .)
if [[ -n $unformatted ]]; then
  printf '请先运行 gofmt\n%s\n' "$unformatted" >&2
  exit 1
fi
./check.sh all

for arch in amd64 arm64; do
  GOOS=linux GOARCH="$arch" ./build.sh all
  for binary in bin/autotask bin/autotask-utls; do
    info=$(go version -m "$binary")
    grep -Fqx $'\tbuild\tGOOS=linux' <<< "$info"
    grep -Fqx $'\tbuild\tGOARCH='"$arch" <<< "$info"
    grep -Fqx $'\tbuild\tCGO_ENABLED=0' <<< "$info"
    if [[ $binary == bin/autotask ]]; then
      if grep -q $'^\tdep\t' <<< "$info"; then
        echo "标准版含第三方模块" >&2
        exit 1
      fi
      variant=标准版
    else
      grep -Fq $'\tdep\tgithub.com/refraction-networking/utls\t' <<< "$info"
      variant='uTLS 版'
    fi
    if [[ $arch == "$host" ]]; then
      [[ $("$binary" -version) == "AutoTask $version · $variant" ]]
    fi
  done

  target="$name-linux-$arch"
  dir="$work/$target"
  mkdir "$dir"
  cp --parents bin/autotask bin/autotask-utls LICENSE README.md CHANGELOG.md \
    CONTRIBUTING.md SECURITY.md THIRD_PARTY_NOTICES.md utls.mod utls.sum docs/*.md \
    examples/README.md examples/order.txt examples/request.http examples/*.json "$dir/"
  (cd "$dir" && sha256sum bin/autotask bin/autotask-utls > SHA256SUMS.txt)
  tar --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner \
    -C "$work" -cf - "$target" | gzip -n > "$out/$target.tar.gz"
done

cd "$out"
sha256sum "$name"-linux-{amd64,arm64}.tar.gz "$name-source.zip" > "$name-SHA256SUMS.txt"
sha256sum --check --strict "$name-SHA256SUMS.txt"
cd "$work/.."
mv -T --no-clobber "$out" "$name"
[[ ! -d $out ]]
printf '发行文件已生成到 dist/%s/\n' "$name"
