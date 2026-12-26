#!/usr/bin/env bash
# install-docker-engine.sh — replace the host's Docker Engine with a pinned
# release and restart it.
#
# A dual-stack cloud network needs Docker Engine 29 or later (sim/cloudnet.go,
# requireDualStackEngine): an older engine keeps the IPv6 address of an
# interface whose IPv6 the endpoint sysctl turns off, then fails the
# container's start advertising it. GitHub's ubuntu-24.04 runners carry
# Docker 28. The static release archive comes from download.docker.com and is
# checked against the checksum file published beside it; its binaries replace
# the ones the host's docker.service and containerd.service run.

set -euo pipefail

version="${DOCKER_ENGINE_VERSION:-29.10.2}"
case "$(uname -m)" in
	x86_64) arch=x86_64 ;;
	aarch64) arch=aarch64 ;;
	*)
		echo "install-docker-engine: no Docker Engine release archive for $(uname -m)" >&2
		exit 1
		;;
esac

sudo=()
if [ "$(id -u)" -ne 0 ]; then
	sudo=(sudo)
fi

tmpdir=$(mktemp -d)
trap 'rm -rf "$tmpdir"' EXIT

archive_dir="${DOCKER_ENGINE_ARCHIVE_DIR:-$tmpdir}"
mkdir -p "$archive_dir"
archive="docker-${version}.tgz"
base="https://download.docker.com/linux/static/stable/${arch}"
for file in "$archive" "$archive.sha256"; do
	if [ -s "$archive_dir/$file" ]; then
		continue
	fi
	curl --fail --location --show-error --silent \
		--retry 8 --retry-all-errors \
		--connect-timeout 20 --max-time 300 --speed-limit 1024 --speed-time 30 \
		--output "$tmpdir/$file.part" "$base/$file"
	mv "$tmpdir/$file.part" "$archive_dir/$file"
done
(cd "$archive_dir" && sha256sum --check --strict "$archive.sha256")

tar -xzf "$archive_dir/$archive" -C "$tmpdir"
units=()
for unit in docker.socket docker.service containerd.service; do
	if systemctl cat "$unit" >/dev/null 2>&1; then
		units+=("$unit")
	fi
done
"${sudo[@]}" systemctl stop "${units[@]}"
for binary in "$tmpdir"/docker/*; do
	name=$(basename "$binary")
	target=$(command -v "$name" || echo "/usr/bin/$name")
	"${sudo[@]}" install -m 0755 "$binary" "$target"
done
"${sudo[@]}" systemctl start "${units[@]}"

server=$(docker version --format '{{.Server.Version}}')
if [ "$server" != "$version" ]; then
	echo "install-docker-engine: the engine reports ${server}, not ${version}" >&2
	exit 1
fi
echo "install-docker-engine: Docker Engine ${server}"
