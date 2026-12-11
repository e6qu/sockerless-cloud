#!/usr/bin/env bash
# terraform-provider-mirror.sh <plugin cache dir> <mirror dir> <CLI config file>
#
# Writes a Terraform CLI configuration that installs a provider from a
# filesystem mirror of the plugin cache when the cache holds every version the
# repository's configurations pin for it, and from its registry otherwise.
# `terraform init` asks a provider's registry for its version list even when
# the plugin cache already holds the version, so a cached run needs the mirror
# to stay off the network; a provider bump the cache lacks still installs from
# the registry, and the plugin cache keeps it for the next run.
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <plugin cache dir> <mirror dir> <CLI config file>" >&2
  exit 2
fi
cache=$1 mirror=$2 config=$3
root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
platform=$(terraform version -json | jq -er .platform)

# Print "<namespace>/<type> <version>" for every provider a required_providers
# entry pins; a version that is not an exact release prints as itself and so
# never matches a cache directory.
# shellcheck disable=SC2016 # $0 is an awk field, not a shell expansion
pins=$(cd "$root" && git ls-files -z -- '*.tf' | xargs -0 awk '
  /^[[:space:]]*source[[:space:]]*=[[:space:]]*"[a-z0-9-]+\/[a-z0-9-]+"[[:space:]]*$/ {
    src = $0; sub(/^[^"]*"/, "", src); sub(/".*$/, "", src); next
  }
  src != "" && /^[[:space:]]*version[[:space:]]*=/ {
    v = $0; sub(/^[^"]*"/, "", v); sub(/".*$/, "", v); print src, v; src = ""; next
  }
  /}/ { src = "" }
' | sort -u)

declare -A missing=()
declare -A pinned=()
while read -r provider version; do
  [[ -z "$provider" ]] && continue
  pinned[$provider]=1
  if ! [[ "$version" =~ ^[0-9]+[.][0-9]+[.][0-9]+$ ]] ||
    ! [[ -d "$cache/registry.terraform.io/$provider/$version/$platform" ]]; then
    missing[$provider]=1
  fi
done <<<"$pins"

mirrored=()
for provider in "${!pinned[@]}"; do
  [[ -n "${missing[$provider]:-}" ]] && continue
  mirrored+=("registry.terraform.io/$provider")
done

rm -rf "$mirror"
mkdir -p "$mirror"
list=""
for address in "${mirrored[@]}"; do
  mkdir -p "$mirror/$(dirname "$address")"
  # Hard links keep the mirror free of a second copy of each provider.
  cp -al "$cache/$address" "$mirror/$address"
  list+="${list:+, }\"$address\""
done

{
  echo 'provider_installation {'
  if [[ -n "$list" ]]; then
    echo '  filesystem_mirror {'
    printf '    path    = "%s"\n' "$mirror"
    printf '    include = [%s]\n' "$list"
    echo '  }'
    echo '  direct {'
    printf '    exclude = [%s]\n' "$list"
    echo '  }'
  else
    echo '  direct {}'
  fi
  echo '}'
} >"$config"

printf 'Mirrored from the plugin cache: %s\n' "${mirrored[*]:-none}"
for provider in "${!missing[@]}"; do
  printf 'Installs from its registry: registry.terraform.io/%s\n' "$provider"
done
