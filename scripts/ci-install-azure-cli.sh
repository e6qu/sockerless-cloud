#!/usr/bin/env bash
# ci-install-azure-cli.sh — install the newest Azure CLI from Microsoft's
# azure-cli apt repository, following its step-by-step instructions.
#
# Microsoft's one-line installer refreshes every apt source the runner
# carries, so a stalled Ubuntu mirror holds it until a timeout kills it,
# possibly mid-dpkg. Refresh the azure-cli repository's index alone, which a
# kill-`timeout` may bound and retry because `apt-get update` runs no dpkg
# transaction, and resolve the package's dependencies against the runner's
# existing indices.
set -euo pipefail

keyring=/etc/apt/keyrings/microsoft.gpg
sources=/etc/apt/sources.list.d/azure-cli.sources

sudo mkdir -p /etc/apt/keyrings
curl --fail --location --show-error --silent \
	--retry 5 --retry-all-errors --retry-delay 5 \
	--connect-timeout 20 --max-time 120 \
	https://packages.microsoft.com/keys/microsoft.asc |
	gpg --dearmor | sudo tee "$keyring" > /dev/null
sudo chmod go+r "$keyring"

printf 'Types: deb\nURIs: https://packages.microsoft.com/repos/azure-cli/\nSuites: %s\nComponents: main\nArchitectures: %s\nSigned-by: %s\n' \
	"$(lsb_release -cs)" "$(dpkg --print-architecture)" "$keyring" | sudo tee "$sources" > /dev/null

parts="$(mktemp -d)"
trap 'rm -rf "$parts"' EXIT
cp "$sources" "$parts/"
for attempt in 1 2 3; do
	if sudo timeout 150 apt-get \
		-o Acquire::Retries=3 \
		-o Acquire::http::Timeout=30 \
		-o Acquire::https::Timeout=30 \
		-o Dir::Etc::sourcelist=/dev/null \
		-o Dir::Etc::sourceparts="$parts" \
		-o APT::Get::List-Cleanup=0 \
		update; then
		break
	fi
	if [ "$attempt" = 3 ]; then
		echo "::error::the azure-cli repository's index did not refresh after 3 attempts"
		exit 1
	fi
	echo "::warning::refreshing the azure-cli repository's index failed (attempt ${attempt}); retrying"
	sleep 5
done

printf '#!/bin/sh\nexit 101\n' | sudo tee /usr/sbin/policy-rc.d > /dev/null
sudo chmod 0755 /usr/sbin/policy-rc.d
sudo DEBIAN_FRONTEND=noninteractive apt-get \
	-o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 \
	-o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold \
	install -y azure-cli
