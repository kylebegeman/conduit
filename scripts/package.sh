#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# != 1 || ( $1 != stable && $1 != nightly ) ]]; then
  echo "Usage: scripts/package.sh stable|nightly" >&2
  exit 2
fi
version=$(node scripts/version.mjs "$1")
: "${version:?Cannot package an empty version}"
host="$(go env GOHOSTOS)/$(go env GOHOSTARCH)"
# The guides link to the files that stay behind. A nightly has no tag to link to.
if [[ $1 == stable ]]; then ref="v$version"; else ref=$GITHUB_SHA; fi

# Start empty. Never overwrite a previous build or include its files in the manifest.
mkdir dist
archives=()
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64; do
  os=${target%/*}
  arch=${target#*/}
  name="conduit_${version}_${os}_${arch}"
  stage="dist/$name"
  binary="$stage/conduit"
  if [[ $os == windows ]]; then binary+=.exe; fi
  mkdir -p "$stage/docs/media"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags="-s -w -X github.com/kylebegeman/conduit/internal/proxy.Version=$version" \
    -o "$binary" ./cmd/conduit
  if [[ $target == "$host" ]]; then
    [[ $("$binary" version) == "conduit $version" ]] || { echo "Incorrect version stamp" >&2; exit 1; }
  fi
  cp LICENSE LICENSE-CLIProxyAPI README.md CONTRIBUTING.md SECURITY.md "$stage/"
  cp docs/{alerts,migration,upgrades,operations,releases}.md "$stage/docs/"
  cp docs/media/{wordmark.svg,allowance.gif,forecast-light.png,failover-dark.png,failover-light.png} "$stage/docs/media/"
  node scripts/links.mjs "$stage" "$ref"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" sh scripts/notices.sh > "$stage/THIRD-PARTY-NOTICES.txt"
  if [[ $os == windows ]]; then
    archive="$name.zip"
    (cd dist && zip -q -r "$archive" "$name")
  else
    archive="$name.tar.gz"
    COPYFILE_DISABLE=1 tar -C dist -czf "dist/$archive" "$name"
  fi
  archives+=("$archive")
  rm -r "$stage"
done
(cd dist && shasum -a 256 "${archives[@]}" > checksums.txt)
