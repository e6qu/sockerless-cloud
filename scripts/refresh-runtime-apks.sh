#!/usr/bin/env bash
# Rewrite scripts/runtime-apks/<arch>.txt to the packages Alpine v3.24 main
# serves now. Alpine removes a superseded package from its CDN, so a manifest
# naming one fails every image build until it moves on.
#
# Each line keeps its package and takes the version APKINDEX lists, with the
# SHA-256 of the file downloaded and its Last-Modified time, which
# install-runtime-packages.sh checks. A version inside the 24-hour quarantine
# stops the refresh: wait until it ages or keep the manifest.
#
# Usage: scripts/refresh-runtime-apks.sh
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
base=https://dl-cdn.alpinelinux.org/alpine/v3.24/main
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
now=$(date +%s)

for pair in amd64:x86_64 arm64:aarch64; do
  manifest=$root/scripts/runtime-apks/${pair%%:*}.txt
  arch=${pair##*:}
  mkdir -p "$work/$arch"
  curl -fsSL --retry 4 -o "$work/$arch/APKINDEX.tar.gz" "$base/$arch/APKINDEX.tar.gz"
  tar -xzf "$work/$arch/APKINDEX.tar.gz" -C "$work/$arch" APKINDEX
  : > "$work/$arch.txt"
  while read -r _ _ url; do
    file=${url##*/}
    package=$(sed -E 's/-[0-9][^-]*-r[0-9]+\.apk$//' <<<"$file")
    version=$(awk -v RS= -v p="$package" '
      { if (match($0, "(^|\n)P:" p "\n")) { if (match($0, /\nV:[^\n]*/)) print substr($0, RSTART + 3, RLENGTH - 3) } }
    ' "$work/$arch/APKINDEX")
    if [ -z "$version" ]; then
      echo "APKINDEX for $arch lists no $package" >&2
      exit 1
    fi
    current=$base/$arch/$package-$version.apk
    headers=$(curl -fsS --retry 4 -D - -o "$work/$arch/$package.apk" "$current" | tr -d '\r')
    modified=$(awk 'tolower($1) == "last-modified:" {$1=""; sub(/^ /, ""); print}' <<<"$headers")
    if [ -z "$modified" ]; then
      echo "$current answered no Last-Modified" >&2
      exit 1
    fi
    published=$(date -u -d "$modified" +%s)
    if [ "$((now - published))" -lt 86400 ]; then
      echo "$current is inside the 24-hour quarantine" >&2
      exit 1
    fi
    checksum=$(sha256sum "$work/$arch/$package.apk" | cut -d' ' -f1)
    echo "$checksum $published $current" >> "$work/$arch.txt"
  done < "$manifest"
  mv "$work/$arch.txt" "$manifest"
  echo "Refreshed $manifest"
done
