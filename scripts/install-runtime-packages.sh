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
    if [ -n "$extra" ] || [ "${#checksum}" -ne 64 ]; then
        echo "Malformed manifest line: $checksum $published $url $extra" >&2
        exit 1
    fi
    case "$checksum" in *[!0-9a-f]*) echo "Malformed checksum: $checksum" >&2; exit 1 ;; esac
    case "$published" in ''|*[!0-9]*) echo "Malformed publication time: $published" >&2; exit 1 ;; esac
    case "$url" in https://dl-cdn.alpinelinux.org/alpine/v3.25/main/*/*.apk) ;; *) echo "Package URL outside Alpine v3.25 main: $url" >&2; exit 1 ;; esac
    [ "$((now - published))" -ge 86400 ] || { echo 'Package is inside the 24-hour quarantine' >&2; exit 1; }
    file=$package_dir/${url##*/}
    attempt=1
    until wget -T 30 -S -O "$file" "$url" 2>"$package_dir/headers"; do
        if [ "$attempt" -ge 4 ]; then
            echo "Could not download $url after $attempt attempts:" >&2
            cat "$package_dir/headers" >&2
            exit 1
        fi
        echo "Download of $url failed (attempt $attempt of 4); retrying in $((attempt * 5))s" >&2
        sleep "$((attempt * 5))"
        attempt=$((attempt + 1))
    done
    modified=$(awk 'tolower($1) == "last-modified:" {$1=""; sub(/^ /, ""); sub(/\r$/, ""); value=$0} END {print value}' "$package_dir/headers")
    [ -n "$modified" ] || { echo 'Package publication date is missing' >&2; exit 1; }
    actual=$(date -u -D '%a, %d %b %Y %H:%M:%S GMT' -d "$modified" +%s)
    # Alpine's CDN edges report one file's Last-Modified up to minutes apart,
    # so the live date must lie within a quarantine period of the recorded one
    # and clear the quarantine itself; the checksum fixes the bytes.
    drift=$((actual - published))
    [ "${drift#-}" -lt 86400 ] || { echo 'Package publication date changed' >&2; exit 1; }
    [ "$((now - actual))" -ge 86400 ] || { echo 'Package is inside the 24-hour quarantine' >&2; exit 1; }
    printf '%s  %s\n' "$checksum" "$file" | sha256sum -c -
done < "$manifest"
apk add --no-network "$package_dir"/*.apk
