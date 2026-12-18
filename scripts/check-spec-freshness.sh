#!/usr/bin/env bash
# Check drift between the vendored cloud API specs (specs/cloud-api/) and
# their upstreams. Definite drift exits non-zero.
#
# AWS + Azure pins are upstream commit SHAs: drift means the upstream file
# changed in a commit after the pin. GCP pins are Discovery "revision"
# fields: drift means the live document's revision moved. A vendored Google
# documentation page is pinned at the "Last updated" date its footer
# declares: drift means the page says it was updated since.
#
# Usage: scripts/check-spec-freshness.sh [--baseline <ref>] [aws|gcp|azure]
#        (default: all clouds, no baseline)
#
# Without --baseline every drift fails. That is the form the scheduled run on
# main uses, and it is what keeps the vendored specifications from rotting.
#
# --baseline <ref> attributes each drift before failing on it. Upstream moves
# continuously and independently of any branch, and Google serves several
# Discovery revisions concurrently, so a branch can go red on drift that has
# nothing to do with the change under review.
#
# With a baseline, a row whose pin is byte-identical to the baseline's carries
# drift the baseline already carried — upstream moved under the branch rather
# than the branch letting the pin rot — and is reported as INHERITED without
# failing. A row the branch changed, rolled back, or added is the branch's own
# and is still held to upstream tip, so a branch can never leave freshness
# worse than the base it started from. Inherited drift is relocated, not
# forgiven: the scheduled run carries no baseline and fails on it there.
set -euo pipefail

# The documentation hosts drop a request now and then under load; a page that
# stays unreachable after the retries still reports "cannot fetch", with the
# last line curl wrote to stderr in fetch_error.
fetch_error=""
fetch() {
  local err rc=0
  err="$(mktemp)"
  curl -fsSL --speed-limit 1024 --speed-time 30 --retry 4 --retry-all-errors --retry-max-time 120 "$@" 2>"$err" || rc=$?
  fetch_error="$(grep -v '^Warning: ' "$err" | tail -n 1)"
  rm -f "$err"
  return "$rc"
}

# upstream_commit prints the newest commit of a path. gh prints a refusal's
# JSON body on stdout, so only a commit ID counts as an answer. The GitHub API
# refuses a request now and then under load, as the documentation hosts do, so
# ask a refused query again, later each time; a path that never answers with a
# commit ID prints nothing.
upstream_commit() {
  local query="$1" sha attempt
  for ((attempt = 1; attempt <= 4; attempt++)); do
    sha="$(gh api "$query" --jq '.[0].sha' 2>/dev/null)" || sha=""
    if [[ "$sha" =~ ^[0-9a-f]{40}$ ]]; then
      echo "$sha"
      return
    fi
    if [ "$attempt" -lt 4 ]; then
      sleep "$((attempt * 3))"
    fi
  done
}

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck source-path=SCRIPTDIR
# shellcheck source=lib/learn-commit.sh
source "$ROOT/scripts/lib/learn-commit.sh"
BASELINE=""
if [ "${1:-}" = "--baseline" ]; then
  BASELINE="${2:?--baseline needs a git ref}"
  shift 2
  if ! git -C "$ROOT" rev-parse --verify --quiet "$BASELINE^{commit}" >/dev/null; then
    echo "error: baseline ref '$BASELINE' is not available in $ROOT; fetch it before running this check" >&2
    exit 2
  fi
fi
CLOUDS="${1:-aws gcp azure}"
fail=0

# baseline_pin prints the pin the baseline ref records for <file> in the
# SOURCES document <sources>, and returns non-zero when the baseline records no
# row for that file. The row layout is the same for all three clouds:
#   | `file` | `origin` | `path` | licence | `pin` | timestamp |
baseline_pin() {
  local sources="$1" want="$2" rel snapshot row_file row_pin
  rel="${sources#"$ROOT"/}"
  snapshot="$(git -C "$ROOT" show "$BASELINE:$rel" 2>/dev/null)" || return 1
  while IFS='|' read -r _ row_file _ _ _ row_pin _; do
    row_file="$(echo "$row_file" | tr -d ' \`')"
    row_pin="$(echo "$row_pin" | tr -d ' \`')"
    if [ "$row_file" = "$want" ]; then
      printf '%s\n' "$row_pin"
      return 0
    fi
  done <<< "$snapshot"
  return 1
}

# report_drift records one detected drift, failing the run unless the baseline
# shows the branch inherited that row's pin untouched.
report_drift() {
  local sources="$1" file="$2" pin="$3" message="$4" base
  if [ -n "$BASELINE" ] && base="$(baseline_pin "$sources" "$file")" && [ "$base" = "$pin" ]; then
    echo "INHERITED $message"
    echo "      pin unchanged from $BASELINE; the scheduled specification freshness run holds this one"
    # Not failing the branch is not the same as saying nothing. Inherited drift
    # printed only into a passing job's log is drift nobody reads: the daily
    # scheduled run fails somewhere that belongs to no branch, and the capture
    # it uploads expires. A warning annotation puts the row in front of the one
    # person who can act on it — whoever holds the open pull request, which is
    # where the refresh has to land anyway, because this project keeps exactly
    # one open at a time.
    if [ -n "${GITHUB_ACTIONS:-}" ]; then
      echo "::warning title=Vendored specification is behind upstream::${message} — inherited from ${BASELINE} rather than caused by this branch, so it does not fail here. Bundle the refresh into this pull request; the daily run has nowhere else to put it."
    fi
    return 0
  fi
  echo "DRIFT $message"
  # The refresh reads this list instead of sampling every upstream a second
  # time, which alone outlasts the bump job's budget.
  if [ -n "${SPEC_FRESHNESS_CAPTURE_DIR:-}" ]; then
    mkdir -p "$SPEC_FRESHNESS_CAPTURE_DIR/drifted-rows"
    printf '%s\t%s\n' "$file" "$pin" >>"$SPEC_FRESHNESS_CAPTURE_DIR/drifted-rows/$(basename "$(dirname "$sources")")"
  fi
  fail=1
}

check_repo_pinned() {
  # SOURCES.md rows: | `file` | `repo` | `path` | lic | `sha` | time |
  local sources="$1"
  [ -f "$sources" ] || return 0
  local branch
  while IFS='|' read -r _ file repo srcpath _lic pin _; do
    file="$(echo "$file" | tr -d ' \`')"
    repo="$(echo "$repo" | tr -d ' \`')"
    srcpath="$(echo "$srcpath" | tr -d ' \`')"
    pin="$(echo "$pin" | tr -d ' \`')"
    # Every other pin kind (a Discovery revision, a page's date, a digest, a
    # Learn page's commit) has its own check.
    [[ "$pin" =~ ^[0-9a-f]{40}$ ]] || continue
    # `path` is the API's parameter name, and it carries the whole comparison:
    # the query ignores an unknown key and answers with the branch tip, so every
    # row drifts against a commit that never touched it and no refresh converges.
    # A `repo@branch` origin pins a page of a branch other than the default:
    # an archived AWS user guide's default branch deletes its pages.
    branch=""
    case "$repo" in *@*) branch="&sha=${repo#*@}" repo="${repo%@*}" ;; esac
    latest="$(upstream_commit "repos/$repo/commits?path=$srcpath$branch&per_page=1")"
    if ! [[ "$latest" =~ ^[0-9a-f]{40}$ ]]; then
      echo "?     $file: cannot query upstream ($repo $srcpath)"
      fail=1
    elif [ "$latest" = "$pin" ]; then
      echo "ok    $file"
    else
      report_drift "$sources" "$file" "$pin" \
        "$file: pinned ${pin:0:12}, upstream tip ${latest:0:12} ($repo $srcpath)"
    fi
  done < <(grep '^| `' "$sources")
}

# AWS Service Reference documents are served live rather than out of a git
# repository, and the published index carries a per-service `modified`
# timestamp. One index fetch settles every vendored document, so drift is
# detected without re-downloading them.
check_aws_service_reference() {
  local sources="$ROOT/specs/cloud-api/aws/SERVICE_REFERENCE_SOURCES.md"
  local capture_dir="${SPEC_FRESHNESS_CAPTURE_DIR:-}"
  local index service latest pinned url
  [ -f "$sources" ] || return 0
  [ -n "$capture_dir" ] && mkdir -p "$capture_dir"
  index="$(mktemp)"
  if ! fetch -H 'Cache-Control: no-cache' -o "$index" "https://servicereference.us-east-1.amazonaws.com/"; then
    echo "?     service-reference: cannot fetch the published service index: $fetch_error"
    rm -f "$index"
    fail=1
    return 0
  fi
  while IFS='|' read -r _ file _host srcpath _lic pin _; do
    file="$(echo "$file" | tr -d ' \`')"
    srcpath="$(echo "$srcpath" | tr -d ' \`')"
    pin="$(echo "$pin" | tr -d ' \`')"
    case "$pin" in modified*) ;; *) continue ;; esac
    # path is v1/<service>/<service>.json
    service="${srcpath#v1/}"
    service="${service%%/*}"
    latest="$(jq -er --arg s "$service" '.[] | select(.service == $s) | .modified' "$index" 2>/dev/null || echo "")"
    pinned="${pin#modified}"
    if [ -z "$latest" ]; then
      echo "?     $file: $service is not in the published service index"
      fail=1
    elif [ "$pinned" -lt "$latest" ]; then
      report_drift "$sources" "$file" "$pin" \
        "$file: pinned $pinned, upstream modified $latest"
      # Capture the newer document, as the other clouds do, so the refresh does
      # not depend on the authoring machine's edge serving what the runner saw.
      # Inherited drift is captured too: the artifact is what the follow-up
      # refresh vendors, and it is only reachable from the run that saw it.
      if [ -n "$capture_dir" ]; then
        url="$(jq -er --arg s "$service" '.[] | select(.service == $s) | .url' "$index")"
        if fetch -o "$index.doc" "$url"; then
          gzip -9 -n -c "$index.doc" >"$capture_dir/$(basename "$file")"
          rm -f "$index.doc"
          echo "      captured modified $latest in $capture_dir/$(basename "$file")"
        fi
      fi
    else
      echo "ok    $file"
    fi
  done < <(grep '^| `' "$sources")
  rm -f "$index"
}

# A page of an AWS guide vendored from docs.aws.amazon.com
# (scripts/fetch-aws-docs-page.sh) is pinned at the SHA-256 of its Markdown;
# drift means the live page's Markdown differs.
check_aws_docs_pages() {
  local sources="$1" capture_dir="${SPEC_FRESHNESS_CAPTURE_DIR:-}" page live
  [ -f "$sources" ] || return 0
  while IFS='|' read -r _ file host srcpath _lic pin _; do
    file="$(echo "$file" | tr -d ' \`')"
    host="$(echo "$host" | tr -d ' \`')"
    srcpath="$(echo "$srcpath" | tr -d ' \`')"
    pin="$(echo "$pin" | tr -d ' \`')"
    case "$pin" in sha256*) ;; *) continue ;; esac
    page="$(mktemp)"
    if ! fetch --max-time 30 -H 'Cache-Control: no-cache' -o "$page" "https://$host/$srcpath"; then
      echo "?     $file: cannot fetch https://$host/$srcpath: $fetch_error"
      fail=1
      rm -f "$page"
      continue
    fi
    live="sha256$(sha256sum "$page" | cut -d' ' -f1)"
    if [ "$live" = "$pin" ]; then
      echo "ok    $file"
    else
      report_drift "$sources" "$file" "$pin" "$file: pinned ${pin:0:18}, live page ${live:0:18} (https://$host/$srcpath)"
      if [ -n "$capture_dir" ]; then
        mkdir -p "$capture_dir"
        gzip -9 -n -c "$page" >"$capture_dir/$file"
        echo "      captured the live page in $capture_dir/$file"
      fi
    fi
    rm -f "$page"
  done < <(grep '^| `' "$sources")
}

# A Microsoft Learn page vendored from learn.microsoft.com
# (scripts/fetch-azure-learn-page.sh) is pinned at the source commit its served
# front matter names; drift means the live page names another.
check_azure_learn_pages() {
  local sources="$1" capture_dir="${SPEC_FRESHNESS_CAPTURE_DIR:-}" page live
  [ -f "$sources" ] || return 0
  while IFS='|' read -r _ file host srcpath _lic pin _; do
    file="$(echo "$file" | tr -d ' \`')"
    host="$(echo "$host" | tr -d ' \`')"
    srcpath="$(echo "$srcpath" | tr -d ' \`')"
    pin="$(echo "$pin" | tr -d ' \`')"
    case "$pin" in commit*) ;; *) continue ;; esac
    page="$(mktemp)"
    if ! fetch --max-time 30 -H 'Cache-Control: no-cache' -H 'Accept: text/markdown' -o "$page" "https://$host/$srcpath"; then
      echo "?     $file: cannot fetch https://$host/$srcpath: $fetch_error"
      fail=1
      rm -f "$page"
      continue
    fi
    live="commit$(learn_commit_id "$page" "https://$host/$srcpath")"
    if [ "$live" = "commit" ]; then
      echo "?     $file: https://$host/$srcpath names no git_commit_id"
      fail=1
    elif [ "$live" = "$pin" ]; then
      echo "ok    $file"
    else
      report_drift "$sources" "$file" "$pin" "$file: pinned ${pin:6:12}, live page ${live:6:12} (https://$host/$srcpath)"
      if [ -n "$capture_dir" ]; then
        mkdir -p "$capture_dir"
        gzip -9 -n -c "$page" >"$capture_dir/$file"
        echo "      captured the live page in $capture_dir/$file"
      fi
    fi
    rm -f "$page"
  done < <(grep '^| `' "$sources")
}

# A vendored documentation page (scripts/fetch-gcp-doc.sh) is pinned at the
# "Last updated" date the page carries; drift means the live page carries a
# later one. The page is captured as served, since the refresh converts it.
check_gcp_doc() {
  local sources="$1" file="$2" url="$3" pin="$4" capture_dir="$5" page live pinned
  page="$(mktemp)"
  if ! fetch --max-time 30 -H 'Cache-Control: no-cache' -o "$page" "$url"; then
    echo "?     $file: cannot fetch $url: $fetch_error"
    fail=1
    rm -f "$page"
    return 0
  fi
  live="$(grep -o 'Last updated [0-9]\{4\}-[0-9]\{2\}-[0-9]\{2\} UTC' "$page" | head -1 | sed 's/Last updated \(.*\) UTC/\1/')"
  pinned="${pin#modified}"
  if [ -z "$live" ]; then
    echo "?     $file: the page at $url carries no 'Last updated' date"
    fail=1
  elif [[ "$pinned" < "$live" ]]; then
    report_drift "$sources" "$file" "$pin" "$file: pinned $pinned, page last updated $live ($url)"
    if [ -n "$capture_dir" ]; then
      gzip -9 -n -c "$page" >"$capture_dir/${file%.md.gz}.html.gz"
      echo "      captured the page of $live in $capture_dir/${file%.md.gz}.html.gz"
    fi
  else
    echo "ok    $file (pinned $pinned, page last updated $live)"
  fi
  rm -f "$page"
}

# check_gcp_method_table re-reads a sample of the reference pages
# method-permissions.json.gz was compiled from, a different slice each day, and
# reports drift when a page was updated after the table read it. Checking every
# page would fetch some 350 pages of 2 MB each per run.
check_gcp_method_table() {
  local sources="$1" file="$2" pin="$3" size="${SPEC_FRESHNESS_GCP_SAMPLE:-8}"
  local table="$ROOT/specs/cloud-api/gcp/$file" rows count day start i page updated live body stale=""
  if ! [[ "$size" =~ ^[1-9][0-9]*$ ]]; then
    echo "SPEC_FRESHNESS_GCP_SAMPLE must be a positive integer, got $size" >&2
    fail=1
    return 0
  fi
  mapfile -t rows < <(gzip -dc "$table" | jq -r '.methods | to_entries | sort_by(.key)[] | "\(.value.page) \(.value.updated)"')
  count="${#rows[@]}"
  if [ "$count" -eq 0 ]; then
    echo "?     $file: holds no methods"
    fail=1
    return 0
  fi
  day=$(( $(date -u +%s) / 86400 ))
  start=$(( (day * size) % count ))
  body="$(mktemp)"
  for ((i = 0; i < size && i < count; i++)); do
    read -r page updated <<<"${rows[$(( (start + i) % count ))]}"
    if ! fetch --max-time 30 -H 'Cache-Control: no-cache' -o "$body" "https://docs.cloud.google.com$page"; then
      echo "?     $file: cannot fetch $page: $fetch_error"
      fail=1
      continue
    fi
    live="$(grep -o 'Last updated [0-9]\{4\}-[0-9]\{2\}-[0-9]\{2\} UTC' "$body" | head -1 | sed 's/Last updated \(.*\) UTC/\1/')"
    if [ -n "$live" ] && [[ "$updated" < "$live" ]]; then
      stale="$stale $page ($updated, now $live)"
    fi
  done
  rm -f "$body"
  if [ -n "$stale" ]; then
    report_drift "$sources" "$file" "$pin" "$file: reference pages updated since the table read them:$stale"
  else
    echo "ok    $file ($size of $count reference pages sampled, none updated since $pin)"
  fi
}

# check_gcp_capture re-takes a live capture of Google's front end with the
# script that made it, scripts/fetch-gcp-<name>.sh for <name>.http.gz, and
# reports drift when the answer differs from the vendored one.
check_gcp_capture() {
  local sources="$1" file="$2" pin="$3" capture_dir="$4" fresh
  fresh="$(mktemp)"
  if ! OUT="$fresh" bash "$ROOT/scripts/fetch-gcp-${file%.http.gz}.sh" >/dev/null 2>&1; then
    echo "?     $file: scripts/fetch-gcp-${file%.http.gz}.sh could not re-take the capture"
    fail=1
  elif ! cmp -s <(gzip -dc "$ROOT/specs/cloud-api/gcp/$file") <(gzip -dc "$fresh"); then
    report_drift "$sources" "$file" "$pin" "$file: $pin, and Google's front end now answers differently"
    if [ -n "$capture_dir" ]; then
      cp "$fresh" "$capture_dir/$file"
      echo "      captured the current answer in $capture_dir/$file"
    fi
  else
    echo "ok    $file ($pin, Google's front end answers the same)"
  fi
  rm -f "$fresh"
}

check_gcp() {
  local sources="$ROOT/specs/cloud-api/gcp/SOURCES.md"
  local probes="${SPEC_FRESHNESS_GCP_PROBES:-3}"
  local capture_dir="${SPEC_FRESHNESS_CAPTURE_DIR:-}"
  local probe_dir
  local probe
  [ -f "$sources" ] || return 0
  if ! [[ "$probes" =~ ^[1-9][0-9]*$ ]]; then
    echo "SPEC_FRESHNESS_GCP_PROBES must be a positive integer, got $probes" >&2
    return 2
  fi
  probe_dir="$(mktemp -d)"
  if [ -n "$capture_dir" ]; then
    mkdir -p "$capture_dir"
  fi
  while IFS='|' read -r _ file host srcpath _lic pin _; do
    file="$(echo "$file" | tr -d ' \`')"
    host="$(echo "$host" | tr -d ' \`')"
    srcpath="$(echo "$srcpath" | tr -d ' \`')"
    pin="$(echo "$pin" | tr -d ' \`')"
    url="https://$host/${srcpath//\\/}"
    case "$pin" in
    modified*)
      check_gcp_doc "$sources" "$file" "$url" "$pin" "$capture_dir"
      continue ;;
    sampled*)
      check_gcp_method_table "$sources" "$file" "$pin"
      continue ;;
    captured*)
      check_gcp_capture "$sources" "$file" "$pin" "$capture_dir"
      continue ;;
    esac
    # A source file vendored from a GitHub repository, which check_repo_pinned
    # compares with the repository's newest commit of it.
    [[ "$pin" =~ ^[0-9a-f]{40}$ ]] && continue
    revisions=()
    newest_file=""
    newest_revision=""
    for ((probe = 1; probe <= probes; probe++)); do
      candidate="$probe_dir/${file%.gz}-$probe.json"
      # The probes sample the edges Google serves concurrently, so they are
      # deliberately separate requests rather than one, spaced so one throttling
      # window cannot take them all: a failed probe waits, and waits longer each
      # time; a probe that succeeds costs nothing extra.
      if ! fetch --max-time 30 -H 'Cache-Control: no-cache' -o "$candidate" "$url"; then
        if [ "$probe" -lt "$probes" ]; then
          sleep "$((probe * 3))"
        fi
        continue
      fi
      live="$(jq -er '.revision | select(type == "string" or type == "number") | tostring' "$candidate" 2>/dev/null || true)"
      if [[ "$live" =~ ^[0-9]+$ ]]; then
        revisions+=("$live")
        if [ -z "$newest_revision" ] || [ "$live" -gt "$newest_revision" ]; then
          newest_revision="$live"
          newest_file="$candidate"
        fi
      fi
    done
    if [ "${#revisions[@]}" -eq 0 ]; then
      echo "?     $file: no valid Discovery revision from $probes probes of $url"
      fail=1
      continue
    fi
    newest="$(printf '%s\n' "${revisions[@]}" | sort -n | tail -1)"
    pinned="${pin#revision}"
    if ! [[ "$pinned" =~ ^[0-9]+$ ]]; then
      echo "?     $file: invalid recorded pin $pin"
      fail=1
    elif [ "$pinned" -lt "$newest" ]; then
      report_drift "$sources" "$file" "$pin" \
        "$file: pinned $pin, newest sampled revision $newest (${#revisions[@]}/$probes probes succeeded)"
      if [ -n "$capture_dir" ] && [ -n "$newest_file" ]; then
        gzip -9 -n -c "$newest_file" >"$capture_dir/$file"
        echo "      captured revision $newest in $capture_dir/$file"
      fi
    else
      echo "ok    $file (pinned $pinned, newest sampled $newest; ${#revisions[@]}/$probes probes succeeded)"
    fi
  done < <(grep '^| `' "$sources")
  rm -rf "$probe_dir"
}


for cloud in $CLOUDS; do
  echo "== $cloud"
  case "$cloud" in
    aws)
      check_repo_pinned "$ROOT/specs/cloud-api/aws/SOURCES.md"
      check_aws_docs_pages "$ROOT/specs/cloud-api/aws/SOURCES.md"
      check_aws_service_reference
      ;;
    azure)
      check_repo_pinned "$ROOT/specs/cloud-api/azure/SOURCES.md"
      check_azure_learn_pages "$ROOT/specs/cloud-api/azure/SOURCES.md"
      ;;
    gcp)
      check_gcp
      check_repo_pinned "$ROOT/specs/cloud-api/gcp/SOURCES.md"
      ;;
    *)
      echo "unknown cloud: $cloud" >&2
      exit 2
      ;;
  esac
done

exit "$fail"
