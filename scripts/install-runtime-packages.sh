#!/bin/sh
set -eu

case "$(apk --print-arch)" in
    x86_64) arch=amd64 ;;
    aarch64) arch=arm64 ;;
    *) echo 'Unsupported runtime architecture' >&2; exit 1 ;;
esac
manifest=${1:?Package manifest directory required}/$arch.txt
[ -s "$manifest" ] || { echo 'Empty runtime package manifest' >&2; exit 1; }
package_dir=$(mktemp -d)
trap 'rm -rf "$package_dir"' EXIT HUP INT TERM
now=$(date +%s)
while read -r checksum published url extra; do
    [ -z "$extra" ] && [ "${#checksum}" -eq 64 ] || exit 1
    case "$checksum" in *[!0-9a-f]*) exit 1 ;; esac
    case "$published" in ''|*[!0-9]*) exit 1 ;; esac
    case "$url" in https://dl-cdn.alpinelinux.org/alpine/v3.24/main/*/*.apk) ;; *) exit 1 ;; esac
    [ "$((now - published))" -ge 86400 ] || { echo 'Package is inside the 24-hour quarantine' >&2; exit 1; }
    file=$package_dir/${url##*/}
    wget -T 30 -S -O "$file" "$url" 2>"$package_dir/headers"
    modified=$(awk 'tolower($1) == "last-modified:" {$1=""; sub(/^ /, ""); sub(/\r$/, ""); value=$0} END {print value}' "$package_dir/headers")
    [ -n "$modified" ] || { echo 'Package publication date is missing' >&2; exit 1; }
    actual=$(date -u -D '%a, %d %b %Y %H:%M:%S GMT' -d "$modified" +%s)
    [ "$actual" = "$published" ] || { echo 'Package publication date changed' >&2; exit 1; }
    printf '%s  %s\n' "$checksum" "$file" | sha256sum -c -
done < "$manifest"
apk add --no-network "$package_dir"/*.apk
