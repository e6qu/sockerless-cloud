#!/usr/bin/env bash
# refresh-drifted-specs.sh — re-vendor every specification whose pin is behind
# upstream, by driving the same per-document fetchers a human would.
#
# scripts/check-spec-freshness.sh reports drift and captures what it sampled;
# this turns that report into vendored files. It is what the scheduled freshness
# run needs in order to put a refresh somewhere: the run fails on main, which
# belongs to no branch, and the captured artifact it uploads expires in a week.
#
# Every row it acts on is one the freshness check reported as DRIFT, and each is
# refreshed through the fetcher that owns that corpus — fetch-aws-spec.sh,
# fetch-aws-service-reference.sh, fetch-aws-doc.sh, fetch-aws-docs-page.sh,
# fetch-azure-spec.sh, fetch-kudu-source.sh, fetch-gcp-discovery.sh and the
# rest, chosen by the row's origin —
# so the pin and the timestamp in SOURCES.md are recorded exactly as they are
# for a hand-run refresh. Nothing here writes a pin itself.
#
# A Google Discovery document is re-vendored from the capture when the freshness
# run made one, because Google serves several revisions concurrently and the
# edge this runs on may not be the edge that saw the newer one. That is the same
# reason GCP_DISCOVERY_FROM exists.
#
# Usage:
#   scripts/refresh-drifted-specs.sh [aws|gcp|azure]...   (default: all three)
#
# Environment:
#   SPEC_FRESHNESS_CAPTURE_DIR   where the freshness check writes, and where
#                                this reads captured Google documents from.
#                                When it holds drifted-rows/, the list the
#                                freshness run wrote, this refreshes those rows
#                                and samples no upstream itself; otherwise it
#                                runs the freshness check first.
#
# Exit status is 0 when every drifted row was refreshed, 1 when any row could
# not be, and 2 on a usage error. A run that finds no drift is a success that
# changes nothing.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CLOUDS=("$@")
if [ ${#CLOUDS[@]} -eq 0 ]; then
  CLOUDS=(aws gcp azure)
fi
CAPTURE_DIR="${SPEC_FRESHNESS_CAPTURE_DIR:-}"

failed=0
refreshed=0

# sources_row prints the SOURCES.md row for a vendored file, or nothing.
sources_row() {
  awk -v want="$2" 'index($0, "| `") == 1 {
    split($0, f, "|"); k = f[2]; gsub(/[ `]/, "", k)
    if (k == want) { print substr($0, 2); found = 1; exit }
  } END { exit !found }' "$1" 2>/dev/null || return 1
}

field() { echo "$1" | cut -d'|' -f"$2" | tr -d ' `'; }

# run calls one fetcher and records its failure, so one upstream that cannot be
# reached leaves the other drifted rows still refreshed.
run() {
  "$@" || {
    echo "refresh failed: $*" >&2
    failed=1
  }
}

# once runs a fetcher that re-vendors a whole family of rows a single time,
# however many of the family's rows drifted.
declare -A ran=()
once() {
  [ -z "${ran[$*]:-}" ] || return 0
  ran[$*]=1
  run "$@"
}

refresh_aws() {
  local file="$1" row origin upstream model page branch
  if row="$(sources_row "$ROOT/specs/cloud-api/aws/SOURCES.md" "$file")"; then
    origin="$(field "$row" 2)"
    upstream="$(field "$row" 3)"
    case "$origin" in
    aws/aws-sdk-go-v2)
      model="$(basename "$upstream" .json)"
      echo "refresh aws model $model ($file)"
      run bash "$ROOT/scripts/fetch-aws-spec.sh" "$model"
      ;;
    docs.aws.amazon.com)
      echo "refresh aws documentation page $upstream ($file)"
      run bash "$ROOT/scripts/fetch-aws-docs-page.sh" "$upstream" "${file%.md.gz}"
      ;;
    awsdocs/*)
      page="${upstream#doc_source/}"
      branch=main
      case "$origin" in *@*) branch="${origin#*@}" ;; esac
      echo "refresh aws user guide page $origin $page ($file)"
      run bash "$ROOT/scripts/fetch-aws-doc.sh" "${origin%@*}" "${page%.md}" "${file%.md.gz}" "$branch"
      ;;
    community.grafana.com | localstack/localstack)
      echo "refresh the Amazon CloudWatch captures ($file)"
      once bash "$ROOT/scripts/fetch-cloudwatch-captures.sh"
      ;;
    hashicorp/terraform-provider-aws)
      echo "refresh the Elastic Load Balancing hosted zones ($file)"
      once bash "$ROOT/scripts/fetch-aws-elb-hosted-zones.sh"
      ;;
    ocsf/*)
      echo "refresh the CloudWatch Logs transformer sources ($file)"
      once bash "$ROOT/scripts/fetch-cloudwatch-logs-transformer-sources.sh"
      ;;
    awslabs/aws-c-auth* | aws-samples/aws-gateway-load-balancer-tunnel-handler* | amazonwebservices/aws-elasticache-cluster-client-memcached-for-java*)
      echo "refresh github source $origin $upstream ($file)"
      run bash "$ROOT/scripts/fetch-github-source.sh" aws "$origin" "$upstream" "$file" "$(field "$row" 4)"
      ;;
    *)
      echo "no fetcher refreshes AWS rows from $origin ($file)" >&2
      failed=1
      ;;
    esac
    return
  fi
  if row="$(sources_row "$ROOT/specs/cloud-api/aws/SERVICE_REFERENCE_SOURCES.md" "$file")"; then
    upstream="$(field "$row" 3)" # v1/<service>/<service>.json
    model="${upstream#v1/}"
    model="${model%%/*}"
    echo "refresh aws service reference $model ($file)"
    run bash "$ROOT/scripts/fetch-aws-service-reference.sh" "$model"
    return
  fi
  echo "no AWS source row for $file" >&2
  failed=1
}

refresh_azure() {
  local file="$1" row upstream name
  if ! row="$(sources_row "$ROOT/specs/cloud-api/azure/SOURCES.md" "$file")"; then
    echo "no Azure source row for $file" >&2
    failed=1
    return
  fi
  upstream="$(field "$row" 3)"
  case "$file" in
  *.md.gz)
    local origin
    origin="$(field "$row" 2)"
    if [ "$origin" = "learn.microsoft.com" ]; then
      echo "refresh microsoft learn page $upstream ($file)"
      run bash "$ROOT/scripts/fetch-azure-learn-page.sh" "$upstream" "${file%.md.gz}"
    else
      echo "refresh azure documentation page $origin $upstream ($file)"
      run bash "$ROOT/scripts/fetch-azure-doc.sh" "${origin%@*}" "$upstream" "${file%.md.gz}" "${origin#*@}" "$(field "$row" 4)"
    fi
    return ;;
  *.cs.gz)
    local origin
    origin="$(field "$row" 2)"
    echo "refresh kudu source $upstream ($file)"
    run bash "$ROOT/scripts/fetch-kudu-source.sh" "$upstream" "${file%.cs.gz}" "${origin#*@}"
    return ;;
  *.swagger.json.gz) ;;
  *)
    echo "no fetcher refreshes Azure rows like $file" >&2
    failed=1
    return ;;
  esac
  name="${file%.swagger.json.gz}"
  echo "refresh azure spec $name ($upstream)"
  run bash "$ROOT/scripts/fetch-azure-spec.sh" "$upstream" "$name"
}

refresh_gcp() {
  local file="$1" row host srcpath version name central captured
  if ! row="$(sources_row "$ROOT/specs/cloud-api/gcp/SOURCES.md" "$file")"; then
    echo "no Google source row for $file" >&2
    failed=1
    return
  fi
  host="$(field "$row" 2)"
  srcpath="$(field "$row" 3)"
  case "$host" in
  GoogleCloudPlatform/esp-v2* | google/jwt_verify_lib*)
    echo "refresh github source $host $srcpath ($file)"
    run bash "$ROOT/scripts/fetch-github-source.sh" gcp "$host" "$srcpath" "$file" "$(field "$row" 4)"
    return ;;
  esac
  # A documentation page, vendored as Markdown, refreshes from the live page:
  # the capture is the page as served, which the fetcher converts itself.
  case "$file" in
  *.md.gz)
    echo "refresh google documentation page $srcpath ($file)"
    run bash "$ROOT/scripts/fetch-gcp-doc.sh" "$srcpath" "${file%.md.gz}"
    return ;;
  method-permissions.json.gz)
    echo "refresh the methods' reference-page permissions ($file)"
    run bash -c 'cd "$1" && go run scripts/fetch-gcp-method-permissions.go' _ "$ROOT"
    return ;;
  esac
  # `$discovery/rest?version=v2` for a per-host document, and
  # `discovery/v1/apis/<name>/<version>/rest` for one only the central index
  # serves. fetch-gcp-discovery.sh selects between them explicitly.
  central=""
  case "$srcpath" in
  *discovery/v1/apis/*)
    central="central"
    version="${srcpath%/rest}"
    version="${version##*/}"
    ;;
  *)
    version="${srcpath##*version=}"
    ;;
  esac
  # `run-v2.discovery.json.gz` → local name `run`, version `v2`. Both come
  # from the file rather than the source path: a central-index path
  # (`discovery/v1/apis/compute/v1/rest`) names the service too, and reading
  # the version from it leaves the name empty for Compute Engine.
  name="${file%.discovery.json.gz}"
  version="${name##*-}"
  name="${name%-"$version"}"
  if [ -z "$name" ] || [ -z "$version" ]; then
    echo "cannot read a service name and version out of $file" >&2
    failed=1
    return
  fi
  captured=""
  if [ -n "$CAPTURE_DIR" ] && [ -f "$CAPTURE_DIR/$file" ]; then
    captured="$CAPTURE_DIR/$file"
  fi
  echo "refresh google discovery $host $version (${captured:-live fetch})"
  if [ -n "$captured" ]; then
    run env GCP_DISCOVERY_FROM="$captured" bash "$ROOT/scripts/fetch-gcp-discovery.sh" "$host" "$version" "$name" ${central:+"$central"}
  else
    run bash "$ROOT/scripts/fetch-gcp-discovery.sh" "$host" "$version" "$name" ${central:+"$central"}
  fi
}

for cloud in "${CLOUDS[@]}"; do
  case "$cloud" in
  aws | gcp | azure) ;;
  *)
    echo "unknown cloud: $cloud" >&2
    exit 2
    ;;
  esac
  rows="$(mktemp)"
  report=""
  listed="${CAPTURE_DIR:+$CAPTURE_DIR/drifted-rows}"
  if [ -n "$listed" ] && [ -d "$listed" ]; then
    # The freshness run listed every row it found behind upstream, with the pin
    # it measured. A row whose pin this tree no longer carries was refreshed on
    # the branch already, and that branch's own CI holds it to upstream tip.
    if [ -f "$listed/$cloud" ]; then
      while IFS=$'\t' read -r file measured; do
        current=""
        if row="$(sources_row "$ROOT/specs/cloud-api/$cloud/SOURCES.md" "$file")" ||
          row="$(sources_row "$ROOT/specs/cloud-api/$cloud/SERVICE_REFERENCE_SOURCES.md" "$file")"; then
          current="$(field "$row" 5)"
        fi
        if [ "$current" = "$measured" ]; then
          echo "$file" >>"$rows"
        else
          echo "skip $file: this tree pins ${current:-no row}, the freshness run measured $measured"
        fi
      done <"$listed/$cloud"
    fi
  else
    report="$(mktemp)"
    # The check exits non-zero exactly when it found drift, which is the case
    # this exists to act on.
    bash "$ROOT/scripts/check-spec-freshness.sh" "$cloud" >"$report" 2>&1 || true
    grep '^DRIFT ' "$report" 2>/dev/null | sed 's/^DRIFT //; s/:.*//' >"$rows" || true
    # Every captured document is a row the freshness run reported as drift, and
    # that run is the one that saw upstream move. This re-check is a second
    # sample, from another runner minutes later, and Google serves several
    # Discovery revisions at once, so on its own it both misses rows the run
    # captured and finds rows the run called current. The captured rows are
    # therefore added to whatever this sample found, and a row is refreshed once.
    if [ -n "$CAPTURE_DIR" ] && [ -d "$CAPTURE_DIR" ]; then
      for captured in "$CAPTURE_DIR"/*; do
        [ -f "$captured" ] || continue
        captured_file="$(basename "$captured")"
        # A capture belongs to the cloud whose SOURCES.md carries a row for it,
        # which is what keeps one shared capture directory from refreshing a
        # document through another corpus's fetcher.
        if sources_row "$ROOT/specs/cloud-api/$cloud/SOURCES.md" "$captured_file" >/dev/null 2>&1 ||
          sources_row "$ROOT/specs/cloud-api/$cloud/SERVICE_REFERENCE_SOURCES.md" "$captured_file" >/dev/null 2>&1; then
          echo "$captured_file" >>"$rows"
        fi
      done
    fi
  fi
  while read -r file; do
    [ -n "$file" ] || continue
    refreshed=$((refreshed + 1))
    case "$cloud" in
    aws) refresh_aws "$file" ;;
    azure) refresh_azure "$file" ;;
    gcp) refresh_gcp "$file" ;;
    esac
  done < <(sort -u "$rows")
  rm -f "$rows"
  # A row the check could not evaluate at all is not drift, but it is not a
  # clean run either: the refresh cannot know whether that document moved.
  if [ -n "$report" ]; then
    if grep -q '^?     ' "$report"; then
      echo "the freshness check could not reach every $cloud upstream:" >&2
      grep '^?     ' "$report" >&2
      failed=1
    fi
    rm -f "$report"
  fi
done

if [ "$refreshed" -gt 0 ]; then
  bash "$ROOT/scripts/gen-spec-derived.sh"
fi

echo "refresh-drifted-specs: refreshed $refreshed vendored specification(s)"
exit "$failed"
