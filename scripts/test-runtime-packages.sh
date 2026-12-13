#!/usr/bin/env bash
set -euo pipefail
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
image=mirror.gcr.io/library/alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
name="runtime-packages-$$"
work=$(mktemp -d)
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf -- "$work"
}
trap cleanup EXIT

# Warm the exact digest with the shared bounded registry retries. The local
# tag follows the same digest naming convention as the CI image archive.
timeout --kill-after=5 240 bash "$root/scripts/warm-base-images.sh" --load-only "$work/base.tar" "$image"
local_image="${image%%:*}:sha256-${image##*@sha256:}"
timeout --kill-after=5 240 docker run --pull never --rm --name "$name" --memory 512m --cpus 1 \
  -v "$root/scripts:/qualification:ro" -i "$local_image" sh -eu <<'SH'
    installer=/qualification/install-runtime-packages.sh
    sh "$installer" /qualification/runtime-apks
    apk info -e wget libcrypto3 libssl3 zlib
    mkdir /tmp/rejected
    case "$(apk --print-arch)" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) exit 1 ;; esac
    original=/qualification/runtime-apks/$arch.txt
    target=/tmp/rejected/$arch.txt
    reject() {
      if sh "$installer" /tmp/rejected > /tmp/rejection.log 2>&1; then
        echo "Invalid package manifest was accepted: $1" >&2
        exit 1
      fi
      grep -F "$2" /tmp/rejection.log >/dev/null || {
        echo "The $1 control refused the manifest without saying '$2':" >&2
        cat /tmp/rejection.log >&2
        exit 1
      }
    }
    head -n 1 "$original" | awk "{\$2-=60; print}" > "$target"
    sh "$installer" /tmp/rejected > /tmp/drift.log 2>&1 || {
      echo "A publication time one minute from the CDN's, as Alpine's edges disagree, was refused:" >&2
      cat /tmp/drift.log >&2
      exit 1
    }
    head -n 1 "$original" | awk -v now="$(date +%s)" "{\$2=now; print}" > "$target"
    reject quarantine "inside the 24-hour quarantine"
    head -n 1 "$original" | awk "{\$2=1; print}" > "$target"
    reject timestamp "publication date changed"
    head -n 1 "$original" | sed "s/^[^ ]*/0000000000000000000000000000000000000000000000000000000000000000/" > "$target"
    reject checksum FAILED
    : > "$target"
    reject empty "Empty runtime package manifest"
    echo "Signed runtime packages installed; edge drift accepted; quarantine, timestamp, checksum and empty-manifest controls passed"
SH
