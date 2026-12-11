#!/usr/bin/env bash
# install-passt.sh — install a pinned passt package, which provides pasta(1).
#
# The browser suites run Chromium in a network namespace of its own through
# pasta (ui/packages/core/e2e/isolated-chromium.sh). The package is Ubuntu
# 24.04's release build, which the release pocket of the Ubuntu archive (amd64)
# and of Ubuntu Ports (arm64) never replaces. Verify the SHA-256 from the
# signed package index before installation.
#
# Usage: install-passt.sh [package-dir]
# With package-dir, keep the downloaded package there and install a verified
# copy found there without fetching it, so a cached directory spares the job
# the archive.

set -euo pipefail

version=0.0~git20240220.1e6f92b-1
case "$(uname -m)" in
	x86_64)
		arch=amd64
		pool=https://archive.ubuntu.com/ubuntu/pool/universe/p/passt
		sha256=de07c44dcae84b58107cdf47e58f7d6ca2fdd466b193a10aea8a7115cf97bead
		;;
	aarch64)
		arch=arm64
		pool=https://ports.ubuntu.com/ubuntu-ports/pool/universe/p/passt
		sha256=5aadbb0812a14865eaf5c76e4babc058d9650f0258706b1d8f20560c43b9943c
		;;
	*)
		echo "install-passt: no passt package for $(uname -m)" >&2
		exit 1
		;;
esac

sudo=()
if [ "$(id -u)" -ne 0 ]; then
	sudo=(sudo)
fi

if [ $# -gt 0 ]; then
	dir=$1
	mkdir -p "$dir"
else
	dir=$(mktemp -d)
	trap 'rm -rf "$dir"' EXIT
fi

deb="passt_${version}_${arch}.deb"
if ! { [ -f "$dir/$deb" ] && echo "$sha256  $dir/$deb" | sha256sum --check --strict --quiet - 2>/dev/null; }; then
	curl --fail --location --show-error --silent \
		--retry 5 --retry-all-errors --retry-delay 5 \
		--connect-timeout 20 --max-time 300 --speed-limit 1024 --speed-time 30 \
		--output "$dir/$deb.part" "$pool/$deb"
	echo "$sha256  $dir/$deb.part" | sha256sum --check --strict -
	mv "$dir/$deb.part" "$dir/$deb"
fi
"${sudo[@]}" dpkg -i "$dir/$deb"

pasta --version | head -n 1
