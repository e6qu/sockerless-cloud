#!/usr/bin/env bash
# check-latest-deps.sh — fail loud if any dependency is behind the newest
# published version that has cleared the adoption quarantine. Runs as a
# pre-commit hook + CI job.
#
# Scope:
#   1. Go modules across every go.mod — for each direct require, list the
#      published versions and compare the pin against the newest one that has
#      cleared the quarantine. ANY drift fails (no warn tier — operator runs
#      `make upgrade-deps` to bring everything current).
#   2. Terraform providers across every required_providers block — check the
#      version constraint against the newest registry version that has cleared
#      the quarantine. Any drift fails.
#   3. GitHub Actions in .github/workflows and .github/actions — every owner/repo action must be
#      pinned to the newest published semantic version tag that has cleared the
#      quarantine.
#   4. Go tools a workflow installs — every `go install <pkg>@<version>` must
#      name a version, never `@latest`, and that version is held to the same
#      quarantine as everything else.
#   5. Container images pinned as mirror.gcr.io/<repository> at
#      <tag>@sha256:<digest> — the digest must be the one Docker Hub serves for
#      the tag, no newer release of the same variant and major version may have
#      cleared the quarantine, and mirror.gcr.io must serve the pinned digest.
#
# Exit code: 0 only when every direct dependency is on the newest adoptable
# version. 1 on any drift, and on any dependency whose publication time cannot
# be established — an unknown age is never a licence to adopt.

set -euo pipefail

# Adoption quarantine. "Latest" means the newest version public for at least
# this long, not the newest that exists: a compromised, hijacked or broken
# release is most dangerous in its first hours, before registry yanks,
# advisories and "we shipped a broken tag" reports land. A newer version
# inside the window is reported as HELD and adopted by a later run once it has
# aged out, never as drift. Do not shorten the window, and do not delete it to
# turn a red gate green: the delay is the mitigation.
#
# The quarantine covers code this repository installs and executes, not the
# vendored cloud specifications scripts/check-spec-freshness.sh checks: those
# are inert reference data, and delaying their pins would only hide rot from
# the scheduled freshness run.
readonly ADOPTION_QUARANTINE_FLOOR_SECONDS=86400 # 24 hours

# The effective window may be LENGTHENED (a stricter local policy, or a test
# that needs a known-old release to land inside the window) but never
# shortened: the floor above is clamped in, so no environment can weaken the
# gate by setting this small.
quarantine_seconds=${DEPS_ADOPTION_QUARANTINE_SECONDS:-$ADOPTION_QUARANTINE_FLOOR_SECONDS}
if ! [[ $quarantine_seconds =~ ^[0-9]+$ ]]; then
  echo "ERROR: DEPS_ADOPTION_QUARANTINE_SECONDS must be a whole number of seconds, got '$quarantine_seconds'" >&2
  exit 2
fi
if ((quarantine_seconds < ADOPTION_QUARANTINE_FLOOR_SECONDS)); then
  quarantine_seconds=$ADOPTION_QUARANTINE_FLOOR_SECONDS
fi
readonly quarantine_seconds

# How long one module-proxy query may go unanswered before it is retried (see
# go_proxy). Changing it cannot let a drift through — a query that never
# answers fails the run however long it was given — so a test may shorten it
# to prove that in seconds rather than minutes.
go_proxy_deadline=${DEPS_GO_PROXY_DEADLINE_SECONDS:-60}
if ! [[ $go_proxy_deadline =~ ^[1-9][0-9]*$ ]]; then
  echo "ERROR: DEPS_GO_PROXY_DEADLINE_SECONDS must be a positive whole number of seconds, got '$go_proxy_deadline'" >&2
  exit 2
fi
readonly go_proxy_deadline

# Where the Terraform registry and the GitHub API answer. Each defaults to the
# public service; the dependency-freshness self-test points them at fixture
# documents it serves itself, so it tests the quarantine against publication
# times that do not move. Module proxies need no such setting: GOPROXY already
# names them.
terraform_registry=${DEPS_TERRAFORM_REGISTRY_URL:-https://registry.terraform.io}
github_api=${DEPS_GITHUB_API_URL:-https://api.github.com}
# Container image pins are compared with Docker Hub and with the copy they are
# pulled from; the self-test points these at fixtures the same way.
docker_hub=${DEPS_DOCKER_HUB_URL:-https://hub.docker.com}
gcr_mirror=${DEPS_GCR_MIRROR_URL:-https://mirror.gcr.io}
readonly terraform_registry github_api docker_hub gcr_mirror

# Usage: scripts/check-latest-deps.sh [--baseline <ref>]
#
# Without --baseline every drift fails. The scheduled run on main uses that
# form, which keeps the dependencies from rotting.
#
# --baseline <ref> attributes each drift before failing on it, as
# scripts/check-spec-freshness.sh does for the vendored specifications.
# Upstream publishes continuously, and the quarantine guarantees a steady
# drip: a version becomes drift exactly 86400s after it appears, whether or
# not anybody pushed, and a branch red for drift it did not cause hides the
# run that matters.
#
# With a baseline, a pin byte-identical to the baseline's carries drift the
# baseline already carried: upstream moved under the branch rather than the
# branch letting the pin rot. That is reported as INHERITED without failing. A
# pin the branch changed, rolled back, or added is the branch's own and is
# still held to the newest adoptable version, so a branch can never leave
# dependency freshness worse than the base it started from.
#
# Inherited drift is relocated, not forgiven: the scheduled run carries no
# baseline and fails on it there.
BASELINE=""
if [ "${1:-}" = "--baseline" ]; then
  BASELINE="${2:?--baseline needs a git ref}"
  shift 2
fi

if ! REPO_ROOT=$(git rev-parse --show-toplevel 2>/dev/null); then
  script_path=$0
  case "$script_path" in
    */*) ;;
    *) script_path="./$script_path" ;;
  esac
  REPO_ROOT="$(cd "$(dirname "$script_path")/.." && pwd)"
fi
cd "$REPO_ROOT"

if [ -n "$BASELINE" ] && ! git rev-parse --verify --quiet "$BASELINE^{commit}" >/dev/null; then
  echo "ERROR: baseline ref '$BASELINE' is not available in $REPO_ROOT; fetch it before running this check" >&2
  exit 2
fi

for tool in go curl jq timeout; do
  command -v "$tool" >/dev/null 2>&1 || {
    echo "ERROR: $tool not on PATH" >&2
    exit 1
  }
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
exec 3>&2

# go_proxy runs one `go list -m` query, a request to the module proxy the Go
# toolchain puts no deadline on. Each attempt gets its own deadline, and a
# stalled attempt or one the network failed (a TLS handshake or connection that
# timed out or reset) is retried; any other failure is the query's answer,
# returned as is. A query that stalls every time fails the run rather than
# reading as a module with no versions: the callers skip what they cannot look
# up, and a lookup that never answered is not a clean result.
go_proxy() {
  local attempt outcome
  for attempt in 1 2 3; do
    if GOFLAGS='' timeout "$go_proxy_deadline" go list -m "$@" 2>"$work/go-proxy.err"; then
      cat "$work/go-proxy.err" >&2
      return 0
    else
      outcome=$?
    fi
    if [[ $outcome -ne 124 ]] && ! grep -qE 'TLS handshake timeout|i/o timeout|connection reset by peer|connection refused|unexpected EOF' "$work/go-proxy.err"; then
      cat "$work/go-proxy.err" >&2
      return "$outcome"
    fi
    # To the run's own stderr (fd 3): callers discard the query's stderr.
    echo "  ..    go list -m $* failed on the network or stalled for ${go_proxy_deadline}s (attempt $attempt of 3)" >&3
  done
  cat "$work/go-proxy.err" >&2
  [[ $outcome -eq 124 ]] || return "$outcome"
  printf 'go list -m %s\n' "$*" >> "$work/go-proxy-stalled"
  return 124
}

# go_published_versions prints a module's published release versions, one per
# line. A listing the proxy refuses fails, with the toolchain's words in
# $work/go-versions.err: a module whose versions are unknown is not a module
# with nothing newer.
go_published_versions() {
  local listed
  listed=$(go_proxy -versions "$1" 2>"$work/go-versions.err") || return 1
  tr ' ' '\n' <<<"$listed" | tail -n +2 | grep -vE '\-(beta|alpha|rc|dev|preview)' || true
}

now_epoch=$(date -u +%s)
readonly now_epoch

fail=0
held=0
inherited=0

# rfc3339_epoch converts an RFC 3339 UTC timestamp (2026-06-10T14:10:43Z, with
# optional fractional seconds) to seconds since the Unix epoch, and fails on
# anything it cannot read exactly. Two portability constraints shape it. date(1)
# parses timestamps with incompatible flags on GNU and BSD, so the conversion is
# arithmetic (Howard Hinnant's days_from_civil) rather than a shell-out; and CI
# runs this script under both bash and zsh, which expose regex captures through
# different variables, so the fields come out of sed rather than a `=~` match.
# Only UTC is accepted: every registry this script talks to stamps Z, and
# silently misreading an offset would move a release in or out of the window.
rfc3339_epoch() {
  local ts=$1
  local fields y m d hh mm ss era yoe doy doe days
  fields=$(printf '%s\n' "$ts" | sed -n -E \
    's/^([0-9]{4})-([0-9]{2})-([0-9]{2})[Tt]([0-9]{2}):([0-9]{2}):([0-9]{2})(\.[0-9]+)?([Zz]|\+00:00)$/\1 \2 \3 \4 \5 \6/p')
  [ -n "$fields" ] || return 1
  read -r y m d hh mm ss <<<"$fields"
  y=$((10#$y))
  m=$((10#$m))
  d=$((10#$d))
  hh=$((10#$hh))
  mm=$((10#$mm))
  ss=$((10#$ss))
  if ((m <= 2)); then y=$((y - 1)); fi
  era=$(((y >= 0 ? y : y - 399) / 400))
  yoe=$((y - era * 400))
  doy=$(((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5 + d - 1))
  doe=$((yoe * 365 + yoe / 4 - yoe / 100 + doy))
  days=$((era * 146097 + doe - 719468))
  printf '%s\n' "$((days * 86400 + hh * 3600 + mm * 60 + ss))"
}

# describe_age renders a publication timestamp as a human-sized age, so a HELD
# line says how much longer the version has to wait.
describe_age() {
  local age=$1
  if ((age < 3600)); then
    printf '%dm\n' "$((age / 60))"
  else
    printf '%dh%dm\n' "$((age / 3600))" "$(((age % 3600) / 60))"
  fi
}

# publish_time prints the RFC 3339 publication time of one version of
# LOOKUP_SUBJECT, and prints nothing when the registry will not say. Each
# dependency class answers the question from its own registry's real
# publication metadata; the three lookups are defined with their sections
# below.
publish_time() {
  case $LOOKUP_CLASS in
    go) go_module_publish_time "$1" ;;
    terraform) tf_provider_publish_time "$1" ;;
    github) gh_tag_publish_time "$1" ;;
    npm) npm_version_publish_time "$1" ;;
    *)
      echo "ERROR: no publication-time source for dependency class '$LOOKUP_CLASS'" >&2
      return 1
      ;;
  esac
}

# adoptable_version walks the published versions of LOOKUP_SUBJECT (a
# LOOKUP_CLASS dependency) from the newest down and reports the newest one that
# has cleared the quarantine.
#
#   $1  the currently pinned version; the walk stops there, so a dependency
#       already on the newest version costs no publication-time lookups at all
#   $2  newline-separated published versions, in any order
#
# Sets ADOPTABLE to the newest adoptable version ("" when every version newer
# than the pin is still inside the window) and HELD_NOTE to a description of
# the versions it skipped for being too young. Returns non-zero, with
# UNREADABLE naming the version, when a publication time cannot be established.
adoptable_version() {
  local pinned=$1 versions=$2
  local v ts age
  ADOPTABLE=""
  HELD_NOTE=""
  UNREADABLE=""
  while IFS= read -r v; do
    [[ -z $v ]] && continue
    if [[ $v == "$pinned" ]]; then
      ADOPTABLE=$pinned
      return 0
    fi
    ts=$(publish_time "$v" || true)
    if [[ -z $ts ]]; then
      UNREADABLE="$v"
      return 1
    fi
    if ! age=$(rfc3339_epoch "$ts"); then
      UNREADABLE="$v (publication time \"$ts\" is not an RFC 3339 UTC timestamp)"
      return 1
    fi
    # A registry that has no publication record for a version can still answer
    # with a well-formed timestamp: the Go toolchain renders a module proxy
    # .info without a Time field as the zero time, 0001-01-01T00:00:00Z. Left
    # alone that reads as "published two millennia ago" and clears the
    # quarantine instantly — the exact silent adoption this gate exists to stop.
    # Nothing these registries serve predates the epoch, so treat it as no
    # answer at all.
    if ((age <= 0)); then
      UNREADABLE="$v (registry reported no publication time, only the placeholder \"$ts\")"
      return 1
    fi
    age=$((now_epoch - age))
    if ((age >= quarantine_seconds)); then
      ADOPTABLE=$v
      return 0
    fi
    HELD_NOTE="${HELD_NOTE:+$HELD_NOTE, }$v published $ts ($(describe_age "$age") ago)"
  done < <(printf '%s\n' "$versions" | sort -rV)
  return 0
}

# baseline_holds_pin answers whether the baseline ref records the same pin for
# this dependency, which is what makes the drift the baseline's rather than the
# branch's.
#
#   $1 file the pin lives in (repo-relative)  $2 dependency token  $3 pin
#
# The dependency token and the pin share a line in both formats that actually
# churn -- `module/path v1.2.3` in a go.mod require, and
# `uses: owner/repo@v1.2.3` in a workflow -- so a line in the baseline's copy
# of the file carrying both is the baseline recording that pin. A Terraform
# constraint spans two lines of a required_providers block, so those pass the
# file itself as the token and fall back to "the branch did not touch this
# file at all", which cannot wrongly forgive a branch that edited a pin.
#
# Absence is not inheritance: a file the baseline does not have is a file the
# branch added, and its pins are the branch's own.
baseline_holds_pin() {
  local file=$1 token=$2 pinned=$3 baseline_copy
  [ -n "$BASELINE" ] || return 1
  baseline_copy=$(git show "$BASELINE:$file" 2>/dev/null) || return 1
  if [ "$token" = "$file" ]; then
    [ "$baseline_copy" = "$(cat "$file" 2>/dev/null)" ]
    return
  fi
  printf '%s\n' "$baseline_copy" |
    grep -F -- "$token" |
    grep -qE "(^|[^0-9A-Za-z._-])${pinned//./\\.}([^0-9A-Za-z._-]|\$)"
}

# report_version_state turns one resolved dependency into a line of output: a
# FAIL for real drift, an INHERITED for drift the baseline already carried, a
# HELD for a newer version still inside the quarantine, and silence when the
# pin is exactly what should be adopted.
#   $1 label for the dependency  $2 pinned version
#   $3 file the pin lives in (optional)  $4 dependency token (optional)
report_version_state() {
  local label=$1 pinned=$2 file=${3:-} token=${4:-}
  if [[ -n $ADOPTABLE && $ADOPTABLE != "$pinned" ]]; then
    if [[ -n $file ]] && baseline_holds_pin "$file" "${token:-$file}" "$pinned"; then
      echo "  INHERITED  $label pinned $pinned (latest adoptable $ADOPTABLE)"
      echo "      pin unchanged from $BASELINE; the scheduled dependency freshness run holds this one"
      # Not failing the branch is not the same as saying nothing. Inherited
      # drift printed only into a passing job's log is drift nobody reads, and
      # the scheduled run fails somewhere that belongs to no branch. A warning
      # annotation puts it in front of whoever holds the open pull request,
      # which is where the bump has to land anyway.
      if [ -n "${GITHUB_ACTIONS:-}" ]; then
        echo "::warning title=Dependency is behind the newest adoptable version::${label} pinned ${pinned}, latest adoptable ${ADOPTABLE} — inherited from ${BASELINE} rather than caused by this branch, so it does not fail here. Bundle the bump into this pull request; the scheduled run has nowhere else to put it."
      fi
      inherited=$((inherited + 1))
      return
    fi
    echo "  FAIL  $label pinned $pinned (latest adoptable $ADOPTABLE)"
    fail=$((fail + 1))
    return
  fi
  if [[ -n $HELD_NOTE ]]; then
    echo "  HELD  $label stays on $pinned: $HELD_NOTE — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift yet"
    held=$((held + 1))
  fi
}

# 1. Go modules.
# The module proxy records when each version was published and the Go toolchain
# surfaces it: `go list -m -json <module>@<version>` prints the `Time` field
# proxy.golang.org serves at /<module>/@v/<version>.info, resolved through
# whatever GOPROXY the build itself uses. That is the real publication
# timestamp, not a heuristic derived from the version string or a VCS date.
# A proxy that has no publication record for a version omits Time and the
# toolchain prints the zero time instead of nothing; adoptable_version rejects
# that rather than reading it as an ancient, safely-adoptable release.
go_module_publish_time() {
  go_proxy -json "$LOOKUP_SUBJECT@$1" 2>/dev/null | jq -r '.Time // empty'
}

echo "=== Go module dependency freshness (adoption quarantine ${quarantine_seconds}s) ==="
while IFS= read -r mod_file; do
  [[ -z "$mod_file" ]] && continue
  mod_dir=$(dirname "$mod_file")
  pushd "$mod_dir" >/dev/null

  deps=$(awk '
    /^require \(/ { in_block=1; next }
    /^\)/ && in_block { in_block=0; next }
    in_block && !/\/\/ indirect/ {
      sub(/^[ \t]+/, ""); sub(/[ \t]*\/\/.*$/, "")
      if (NF >= 2) print $1, $2
    }
    /^require [^(]/ && !/\/\/ indirect/ {
      sub(/[ \t]*\/\/.*$/, "")
      if (NF >= 3) print $2, $3
    }
  ' go.mod)

  if [[ -z "$deps" ]]; then
    popd >/dev/null
    continue
  fi

  while IFS=' ' read -r name pinned; do
    [[ -z "$name" ]] && continue
    # A module this repository publishes is not an upstream dependency, and
    # the proxy cannot answer what its newest version is: the support modules
    # carry no per-module tags (release-please cuts one repo-wide vX.Y.Z), so
    # a pin is the pseudo-version of a release commit — which always sorts
    # below the bootstrap `*/v0.1.0` tags that were deleted from the repo but
    # survive in the proxy cache. Comparing the two reports every correct pin
    # as a downgrade. What is current for these modules is this tree, which
    # the compiler and the GOWORK=off build already check.
    if [[ $name == github.com/e6qu/sockerless-cloud/* ]]; then
      continue
    fi
    if ! published=$(go_published_versions "$name"); then
      echo "  FAIL  $mod_dir: the module proxy did not list $name's versions: $(tr '\n' ' ' <"$work/go-versions.err")"
      fail=$((fail + 1))
      continue
    fi
    if [[ -z "$published" ]]; then continue; fi
    LOOKUP_CLASS=go
    LOOKUP_SUBJECT=$name
    if ! adoptable_version "$pinned" "$published"; then
      echo "  FAIL  $mod_dir: $name publication time for $UNREADABLE could not be determined from the module proxy (a version of unknown age is never adopted)"
      fail=$((fail + 1))
      continue
    fi
    report_version_state "$mod_dir: $name" "$pinned" "$mod_file" "$name"
  done <<<"$deps"
  popd >/dev/null
done < <(git ls-files 'go.mod' '*/go.mod' | sort)

# 2. Terraform providers.
# The public registry's /v2/providers/<namespace>/<type>?include=provider-versions
# lists every version to walk, each with the `published-at` moment that build
# became downloadable.
tf_registry_value() {
  local source=$1 query=$2 version=${3:-}
  local dir="$work/terraform/$source" response value attempt
  local cache_file="$dir/${version:-index}.value"
  if ! [[ "$source" =~ ^[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$ ]]; then
    printf '  ..    Invalid Terraform provider source %s\n' "$source" >&3
    return 1
  fi
  if [[ -s "$cache_file" ]]; then
    cat "$cache_file"
    return
  fi
  # A provider many files pin asks the registry once: a question that already
  # failed its three attempts fails again at once, so an outage reports every
  # file instead of spending the job's deadline asking the same question.
  if [[ -e "$cache_file.failed" ]]; then
    printf '  ..    Terraform registry %s already failed three attempts\n' "$source${version:+ $version}" >&3
    return 1
  fi
  mkdir -p "$dir" || return
  response="$dir/provider.json"
  for attempt in 1 2 3; do
    # Every question about a provider reads one document; a question that
    # finds nothing usable in it fetches it again, since the registry can list
    # a version before its publication time.
    if { [[ "$attempt" -eq 1 && -s "$response" ]] ||
        { curl -fsSL --connect-timeout 8 --max-time 30 \
            --retry 4 --retry-delay 5 --retry-all-errors --retry-max-time 60 \
            -o "$response.tmp" "$terraform_registry/v2/providers/$source?include=provider-versions" 2>"$cache_file.err" &&
          mv "$response.tmp" "$response"; }; } &&
        value=$(jq -er --arg version "$version" "$query" <"$response" 2>>"$cache_file.err") &&
        [[ -n "$value" ]]; then
      printf '%s\n' "$value" >"$cache_file" || return
      printf '%s\n' "$value"
      return
    fi
    printf '  ..    Terraform registry %s returned no usable metadata (attempt %s of 3)\n' "$source${version:+ $version}" "$attempt" >&3
    cat "$cache_file.err" >&3
    if [[ "$attempt" -lt 3 ]]; then
      sleep "$attempt"
    fi
  done
  : >"$cache_file.failed"
  return 1
}

tf_provider_publish_time() {
  tf_registry_value "$LOOKUP_SUBJECT" \
    "first(.included[]? | select(.type == \"provider-versions\" and .attributes.version == \$version)) |
     .attributes[\"published-at\"] | strings |
     select(test(\"^[0-9]{4}-[0-9]{2}-[0-9]{2}[Tt][0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]+)?([Zz]|[+]00:00)$\"))" "$1"
}

echo
echo "=== Terraform provider freshness (adoption quarantine ${quarantine_seconds}s) ==="
while IFS= read -r tf; do
  [[ -z "$tf" ]] && continue
  # Parse required_providers blocks. Output lines: "<name>|<source>|<constraint>".
  # Brace depth is tracked so each provider entry is printed when its own brace
  # closes and the block ends at ITS closing brace: printing only at the block's
  # end reported just the last entry and hid every provider before it.
  parsed=$(awk '
    !in_rp && /required_providers[[:space:]]*\{/ { in_rp=1; depth=1; next }
    in_rp {
      opens = gsub(/\{/, "{"); closes = gsub(/\}/, "}")
      next_depth = depth + opens - closes
    }
    in_rp && /^[[:space:]]*[a-zA-Z_][a-zA-Z0-9_-]*[[:space:]]*=[[:space:]]*\{/ {
      n=$1; gsub("=","",n); gsub("[[:space:]]","",n); name=n; src=""; ver=""
    }
    in_rp && /source[[:space:]]*=/ {
      match($0, /"[^"]+"/); src=substr($0, RSTART+1, RLENGTH-2)
    }
    in_rp && /version[[:space:]]*=/ {
      match($0, /"[^"]+"/); ver=substr($0, RSTART+1, RLENGTH-2)
    }
    in_rp {
      depth = next_depth
      if (depth <= 1) {
        if (name != "" && src != "") { print name "|" src "|" ver }
        name=""; src=""; ver=""
      }
      if (depth <= 0) { in_rp=0 }
    }
  ' "$tf")

  [[ -z "$parsed" ]] && continue

  while IFS='|' read -r name source ver_constraint; do
    [[ -z "$source" ]] && continue
    # A provider entry with no version installs whatever is newest at `terraform
    # init`, walking straight past the adoption quarantine this check exists to
    # enforce, so it fails here rather than as a broken build.
    if [[ -z "$ver_constraint" ]]; then
      echo "  FAIL  $tf: $name ($source) declares no version — an unpinned provider installs the newest release at init, ignoring the ${quarantine_seconds}s adoption quarantine; pin it so a major shows up here as drift instead of as a broken build"
      fail=$((fail + 1))
      continue
    fi
    if ! versions=$(tf_registry_value "$source" \
        '.included[]? | select(.type == "provider-versions") | .attributes.version | strings |
         select(test("^[0-9]+[.][0-9]+[.][0-9]+$"))'); then
      echo "  FAIL  $tf: $name ($source) has no usable Terraform registry version index after three attempts"
      fail=$((fail + 1))
      continue
    fi
    LOOKUP_CLASS=terraform
    LOOKUP_SUBJECT=$source
    # The constraint is not a bare version ("~> 6.0", ">= 6.1.0"), so there is
    # no pin for the walk to stop at; it runs from the newest version down to
    # the first one that has cleared the quarantine.
    if ! adoptable_version '' "$versions"; then
      echo "  FAIL  $tf: $name ($source) publication time for $UNREADABLE could not be determined from the Terraform registry (a version of unknown age is never adopted)"
      fail=$((fail + 1))
      continue
    fi
    if [[ -z "$ADOPTABLE" ]]; then
      echo "  HELD  $tf: $name ($source) constraint $ver_constraint: $HELD_NOTE — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift yet"
      held=$((held + 1))
      continue
    fi
    # An exact pin names the one version Terraform may install, so it is behind
    # the moment a newer one is adoptable; comparing its major only would let a
    # pin sit ten minor versions back and still read as current. A constraint
    # carrying an operator ("~> 6.0", ">= 6.1.0") admits newer versions by
    # itself, so only its major has to keep up.
    exact_pin=$(echo "$ver_constraint" | sed -E 's/^[[:space:]]*=?[[:space:]]*//')
    if [[ "$exact_pin" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
      if [[ "$exact_pin" == "$ADOPTABLE" ]]; then
        if [[ -n "$HELD_NOTE" ]]; then
          echo "  HELD  $tf: $name ($source) pinned at $exact_pin: $HELD_NOTE — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift yet"
          held=$((held + 1))
        fi
        continue
      fi
      # A pin newer than the newest adoptable release is a version still inside
      # the quarantine window, which is the state a freshly bumped pin is in for
      # its first day. That is held, not drift: reporting it would demand a
      # downgrade of the very version the last upgrade adopted.
      newer=$(printf '%s\n%s\n' "$exact_pin" "$ADOPTABLE" | sort -V | tail -1)
      if [[ "$newer" == "$exact_pin" ]]; then
        echo "  HELD  $tf: $name ($source) pinned at $exact_pin, newer than the latest adoptable $ADOPTABLE — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift"
        held=$((held + 1))
        continue
      fi
      if baseline_holds_pin "$tf" "$tf" "$exact_pin"; then
        echo "  INHERITED  $tf: $name ($source) pinned at $exact_pin vs latest adoptable $ADOPTABLE"
        echo "      file unchanged from $BASELINE; the scheduled dependency freshness run holds this one"
        inherited=$((inherited + 1))
        continue
      fi
      echo "  FAIL  $tf: $name ($source) pinned at $exact_pin vs latest adoptable $ADOPTABLE (bump the pin, then \`terraform init -upgrade\`)"
      fail=$((fail + 1))
      continue
    fi
    constraint_major=$(echo "$ver_constraint" | sed -E 's/[^0-9]*([0-9]+).*/\1/')
    latest_major=$(echo "$ADOPTABLE" | sed -E 's/^([0-9]+).*/\1/')
    if [[ "$constraint_major" != "$latest_major" ]]; then
      if baseline_holds_pin "$tf" "$tf" "$ver_constraint"; then
        echo "  INHERITED  $tf: $name ($source) constraint $ver_constraint vs latest adoptable $ADOPTABLE"
        echo "      file unchanged from $BASELINE; the scheduled dependency freshness run holds this one"
        inherited=$((inherited + 1))
      else
        echo "  FAIL  $tf: $name ($source) constraint $ver_constraint vs latest adoptable $ADOPTABLE (run \`terraform init -upgrade\` then bump constraint)"
        fail=$((fail + 1))
      fi
    elif [[ -n "$HELD_NOTE" ]]; then
      echo "  HELD  $tf: $name ($source) constraint $ver_constraint: $HELD_NOTE — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift yet"
      held=$((held + 1))
    fi
  done <<<"$parsed"
  # Every .tf file, because a required_providers block lives wherever the
  # configuration puts it; a section that reads nothing reports nothing and
  # passes.
done < <(git ls-files '*.tf' | sort)

# 3. GitHub Actions.
echo
echo "=== GitHub Actions freshness (adoption quarantine ${quarantine_seconds}s) ==="
# Unauthenticated requests to the GitHub API are rate limited, and a throttled
# reply looks exactly like "no tags". Use whichever credential is already
# present rather than reporting every action as current, and treat every reply
# that is not HTTP 200 as a failure so a throttled run goes red instead of
# quietly declaring everything up to date.
gh_token=${GITHUB_TOKEN:-${GH_TOKEN:-}}
if [[ -z "$gh_token" ]] && command -v gh >/dev/null 2>&1; then
  gh_token=$(gh auth token 2>/dev/null || true)
fi
github_headers=(-H 'Accept: application/vnd.github+json')
if [[ -n "$gh_token" ]]; then
  github_headers+=(-H "Authorization: Bearer $gh_token")
fi

# The rate-limit protocol lives in its own file so the decision it makes can be
# exercised against crafted headers: a throttle is not something a test can ask
# GitHub for. Sourced through REPO_ROOT rather than BASH_SOURCE, which zsh —
# the other shell this check runs under in CI — does not set.
# shellcheck source-path=SCRIPTDIR
# shellcheck source=lib/github-throttle.sh
source "$REPO_ROOT/scripts/lib/github-throttle.sh"

# gh_api writes the body of <url> to <outfile> and succeeds only on HTTP 200.
# A bad credential (401) and a missing resource (404) fail here, so no caller
# can mistake either for an empty-but-valid answer.
#
# A throttled reply (403 or 429 carrying a rate-limit signal) is different in
# kind: it is transient, and the API says when to come back — `Retry-After`, or
# `X-RateLimit-Reset` once the remaining quota is zero. Failing the run on the
# first one turns a branch red for a reason nobody caused, so the documented
# wait is honoured and the request retried. The wait is never guessed: a 403
# that carries no rate-limit signal at all is a real refusal and fails at once.
gh_api() {
  local url=$1 out=$2 code headers attempt wait_for
  headers="$work/gh-headers.txt"
  for attempt in 1 2 3; do
    code=$(curl -sSL --max-time 30 -o "$out" -D "$headers" -w '%{http_code}' "${github_headers[@]}" "$url" 2>/dev/null || echo 000)
    [[ $code == 200 ]] && return 0
    [[ $code == 403 || $code == 429 ]] || return 1
    [[ $attempt == 3 ]] && return 1
    wait_for=$(gh_throttle_wait "$headers" "$(date +%s)") || return 1
    echo "  ..    GitHub API throttled on ${url#"$github_api"/repos/}; waiting ${wait_for}s as the reply asked" >&2
    sleep "$wait_for"
  done
  return 1
}

# gh_tag_publish_time prints when a tag of LOOKUP_SUBJECT became available.
#
# A GitHub Release is the moment a version becomes something people install, so
# its `published_at` is the timestamp that matters and is used whenever the tag
# has one. The release is fetched for that one tag rather than looked up in a
# page of the repository's releases: the list endpoint has been observed
# answering 200 with an empty array for a repository whose releases exist and
# are individually readable, and an absence read out of that page is
# indistinguishable from a tag that carries no release — which would silently
# age a version by days, adopting it before its quarantine had run. A 404 here
# says the tag genuinely has no release; anything else is a failure.
#
# Tags cut without a release carry only git's own record: an annotated tag
# object's `tagger.date`, or, for a lightweight tag — which stores no metadata
# of its own — the committer date of the commit it names. Anything unresolvable
# prints nothing, and the caller fails the run.
gh_tag_publish_time() {
  local tag=$1
  local release obj ref_type ref_sha ts code
  release="$work/gh-release.json"
  code=$(curl -sSL --max-time 30 -o "$release" -w '%{http_code}' "${github_headers[@]}" \
    "$github_api/repos/$LOOKUP_SUBJECT/releases/tags/$tag" 2>/dev/null || echo 000)
  case "$code" in
    200)
      ts=$(jq -r '.published_at // empty' "$release" 2>/dev/null || true)
      [[ -n $ts ]] || return 1
      printf '%s\n' "$ts"
      return 0
      ;;
    404) ;; # the tag carries no release, so git's own record is all there is
    *) return 1 ;;
  esac
  obj="$work/gh-object.json"
  gh_api "$github_api/repos/$LOOKUP_SUBJECT/git/ref/tags/$tag" "$obj" || return 1
  ref_type=$(jq -r '.object.type // empty' "$obj")
  ref_sha=$(jq -r '.object.sha // empty' "$obj")
  case "$ref_type" in
    tag)
      gh_api "$github_api/repos/$LOOKUP_SUBJECT/git/tags/$ref_sha" "$obj" || return 1
      ts=$(jq -r '.tagger.date // empty' "$obj")
      ;;
    commit)
      gh_api "$github_api/repos/$LOOKUP_SUBJECT/commits/$ref_sha" "$obj" || return 1
      ts=$(jq -r '.commit.committer.date // empty' "$obj")
      ;;
    *) return 1 ;;
  esac
  [[ -n $ts ]] || return 1
  printf '%s\n' "$ts"
}

if [[ -d .github/workflows ]]; then
  actions=$(
    while IFS= read -r workflow_file; do
      [[ -z "$workflow_file" ]] && continue
      awk '
        /^[[:space:]-]*uses:[[:space:]]*/ {
          ref=$0
          sub(/^[[:space:]-]*uses:[[:space:]]*/, "", ref)
          gsub(/["'\'']/, "", ref)
          split(ref, fields, /[[:space:]]/)
          ref=fields[1]
          if (ref ~ /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+@/) print FILENAME "|" ref
        }
      ' "$workflow_file"
    done < <(git ls-files '.github/workflows/*.yml' '.github/workflows/*.yaml' '.github/actions/*/action.yml' | sort) | sort -u
  )

  while IFS='|' read -r file action_ref; do
    [[ -z "$action_ref" ]] && continue
    repo=${action_ref%@*}
    pinned=${action_ref#*@}
    tagfile="$work/gh-tags.json"
    if ! gh_api "$github_api/repos/${repo}/tags?per_page=100" "$tagfile"; then
      echo "  FAIL  $file: $repo tags could not be read (set GITHUB_TOKEN, or authenticate the gh CLI; unauthenticated requests are rate limited)"
      fail=$((fail + 1))
      continue
    fi
    tags=$(jq -r '.[].name' "$tagfile" | grep -E '^v?[0-9]+\.[0-9]+(\.[0-9]+)?$' || true)
    if [[ -z "$tags" ]]; then
      echo "  FAIL  $file: $repo publishes no semantic tag to compare $pinned against"
      fail=$((fail + 1))
      continue
    fi
    LOOKUP_CLASS=github
    LOOKUP_SUBJECT=$repo
    if ! adoptable_version "$pinned" "$tags"; then
      echo "  FAIL  $file: $repo publication time for $UNREADABLE could not be determined from the GitHub API (a tag of unknown age is never adopted)"
      fail=$((fail + 1))
      continue
    fi
    report_version_state "$file: $repo" "$pinned" "$file" "$repo"
  done <<<"$actions"
fi

# 4. Go tools installed by workflows.
# `go install <pkg>@latest` resolves at job time, so a release published
# minutes earlier runs in CI with no quarantine and no commit — the same hole
# an unpinned Terraform provider opens. It also makes the download
# non-cacheable and the job's verdict irreproducible. Pin the version; this
# checks the pin the way it checks every other dependency.
#
# `go install` takes a package path, and the version belongs to the module
# containing it, so walk the path upwards until a module resolves.
# go_tool_module_error carries why the last attempt failed, so the caller
# reports the evidence rather than only "no module resolves".
go_tool_module_error=""

# Every prefix the walk tries short of the module is a path no proxy holds, and
# GOPROXY's `direct` fallback answers such a 404 by cloning the repository the
# path names (all of go.googlesource.com/tools for x/tools/cmd/deadcode), which
# outran the query deadline in CI. The walk asks the proxies alone.
#
# GOTOOLCHAIN=local because reading a setting needs no toolchain: under a Go
# older than the module's `go` line, `go env` otherwise downloads the newer
# toolchain first, through the very proxy a stalled run cannot reach, with no
# deadline.
go_tool_proxies=$(GOFLAGS='' GOTOOLCHAIN=local go env GOPROXY | tr ',|' '\n' | { grep -vxE 'direct|off' || true; } | paste -sd, -)
[[ -n "$go_tool_proxies" ]] || go_tool_proxies=$(GOFLAGS='' GOTOOLCHAIN=local go env GOPROXY)

go_tool_module() {
  # NOT named `path`: in zsh `path` is tied to `PATH` as an array, so a
  # function-local `path=github.com/mibk/dupl` replaces the command search
  # path and every command in the function stops resolving. CI runs this
  # script under bash and zsh.
  local candidate=$1
  local errfile
  go_tool_module_error=""
  errfile=$(mktemp)
  while [[ $candidate == *.*/* ]]; do
    # stderr to a file rather than `2>&1 >/dev/null`: under zsh's MULTIOS that
    # idiom does not mean what it means in bash.
    if GOPROXY=$go_tool_proxies go_proxy -versions "$candidate" >/dev/null 2>"$errfile"; then
      rm -f "$errfile"
      printf '%s\n' "$candidate"
      return 0
    fi
    # Keep the first failure: it is for the full package path the operator
    # wrote. Later ones only report that a truncated parent is not a module.
    if [ -z "$go_tool_module_error" ]; then
      go_tool_module_error=$(cat "$errfile" 2>/dev/null)
    fi
    candidate=${candidate%/*}
  done
  rm -f "$errfile"
  return 1
}

echo
echo "=== Workflow Go tool freshness (adoption quarantine ${quarantine_seconds}s) ==="
if [[ -d .github/workflows ]]; then
  tools=$(
    git ls-files '.github/workflows/*.yml' '.github/workflows/*.yaml' | sort | while IFS= read -r wf; do
      [[ -z "$wf" ]] && continue
      # `|| true`: a workflow with no `go install` makes grep exit 1, and
      # under pipefail that would abandon the whole scan silently.
      grep -oE 'go install [A-Za-z0-9_./-]+@[A-Za-z0-9_.+-]+' "$wf" 2>/dev/null \
        | sed -e 's/^go install //' -e "s|^|$wf\||" || true
    done | sort -u
  )
  while IFS='|' read -r file tool_ref; do
    [[ -z "$tool_ref" ]] && continue
    pkg=${tool_ref%@*}
    pinned=${tool_ref#*@}
    if [[ $pinned == latest ]]; then
      echo "  FAIL  $file: $pkg is installed @latest — pin the version so the tool clears the adoption quarantine like every other dependency"
      fail=$((fail + 1))
      continue
    fi
    module=$(go_tool_module "$pkg") || {
      echo "  FAIL  $file: no module resolves for $pkg, so its pin $pinned cannot be aged"
      [[ -n "$go_tool_module_error" ]] && echo "        go list said: ${go_tool_module_error}"
      fail=$((fail + 1))
      continue
    }
    if ! published=$(go_published_versions "$module"); then
      echo "  FAIL  $file: the module proxy did not list $module's versions: $(tr '\n' ' ' <"$work/go-versions.err")"
      fail=$((fail + 1))
      continue
    fi
    [[ -z "$published" ]] && continue
    LOOKUP_CLASS=go
    LOOKUP_SUBJECT=$module
    if ! adoptable_version "$pinned" "$published"; then
      echo "  FAIL  $file: $module publication time for $UNREADABLE could not be determined from the module proxy (a version of unknown age is never adopted)"
      fail=$((fail + 1))
      continue
    fi
    report_version_state "$file: $pkg" "$pinned" "$file" "$module"
  done <<<"$tools"
fi


# npm package freshness (the console user interface): the console packages
# are held to their newest release that has cleared the adoption quarantine,
# like every other class here, against npm's own publication metadata.
#
# npm_packument caches one package document per run, because a package
# appears in several of the four package.json files and the document is the
# same each time.
npm_packument() {
  local name=$1 cache
  cache="$work/npm-$(printf '%s' "$name" | tr '/@' '__').json"
  if [[ ! -f $cache ]]; then
    curl -fsSL --max-time 60 --retry 3 --retry-delay 3 -o "$cache" \
      "${DEPS_NPM_REGISTRY_URL:-https://registry.npmjs.org}/$name" 2>/dev/null || return 1
  fi
  printf '%s\n' "$cache"
}

# npm_version_publish_time answers from the packuments' own `time` maps, npm's
# record of when each version was published. A version is as young as the
# youngest release it pins exactly, followed through those pins: bun's
# minimum-release-age refuses the install until every one of them has aged
# out, so @playwright/test 1.65.0 published a day ago is not adoptable while
# the playwright-core 1.65.0 it pins is an hour old.
npm_version_publish_time() {
  npm_installable_time "$LOOKUP_SUBJECT" "$1" 0
}

npm_installable_time() {
  local name=$1 version=$2 depth=$3 doc ts youngest dep pinned dep_ts
  doc=$(npm_packument "$name") || return 1
  ts=$(jq -r --arg v "$version" '.time[$v] // empty' "$doc" 2>/dev/null || true)
  [[ -n $ts ]] || return 1
  youngest=$ts
  if ((depth < 8)); then
    while IFS='|' read -r dep pinned; do
      [[ -z $dep ]] && continue
      dep_ts=$(npm_installable_time "$dep" "$pinned" $((depth + 1))) || return 1
      if (($(rfc3339_epoch "$dep_ts") > $(rfc3339_epoch "$youngest"))); then
        youngest=$dep_ts
      fi
    done < <(jq -r --arg v "$version" '
        .versions[$v].dependencies // {}
        | to_entries[]
        | select(.value | test("^[0-9]+\\.[0-9]+\\.[0-9]+$"))
        | "\(.key)|\(.value)"' "$doc" 2>/dev/null)
  fi
  printf '%s\n' "$youngest"
}

# npm_release_versions lists a package's released versions, newest first, with
# prereleases dropped: a canary is not a release this repository adopts, and
# treating one as the newest would hold every package forever behind a version
# nobody intends to take.
npm_release_versions() {
  local doc
  doc=$(npm_packument "$1") || return 1
  jq -r '.versions | keys[]' "$doc" 2>/dev/null \
    | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -rV
}

echo "=== npm package freshness (adoption quarantine ${quarantine_seconds}s) ==="
while IFS= read -r manifest; do
  [[ -z "$manifest" ]] && continue
  while IFS='|' read -r name constraint; do
    [[ -z "$name" ]] && continue
    versions=$(npm_release_versions "$name") || {
      echo "  FAIL  $manifest: $name could not be read from the npm registry after three attempts — this is the registry being unreachable, not a stale pin"
      fail=$((fail + 1))
      continue
    }
    LOOKUP_CLASS=npm
    LOOKUP_SUBJECT=$name
    if ! adoptable_version '' "$versions"; then
      echo "  FAIL  $manifest: $name publication time for $UNREADABLE could not be determined from the npm registry (a version of unknown age is never adopted)"
      fail=$((fail + 1))
      continue
    fi
    [[ -z "$ADOPTABLE" ]] && continue
    # The constraint is "^x.y.z" or a bare "x.y.z"; either way the number in it
    # is what the tree resolves against, and it is behind once a newer release
    # has cleared the quarantine.
    pinned=${constraint#^}
    pinned=${pinned#~}
    [[ "$pinned" == "$ADOPTABLE" ]] && continue
    newest=$(printf '%s\n%s\n' "$pinned" "$ADOPTABLE" | sort -V | tail -1)
    if [[ "$newest" == "$pinned" ]]; then
      echo "  HELD  $manifest: $name pinned at $pinned, newer than the latest adoptable $ADOPTABLE — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift"
      held=$((held + 1))
      continue
    fi
    # Attributed like every other class: a pin byte-identical to the baseline's
    # is drift the baseline already carried, not this branch's.
    report_version_state "$manifest: $name" "$pinned" "$manifest" "\"$name\""
  done < <(jq -r '
      [(.dependencies // {}), (.devDependencies // {})]
      | add // {}
      | to_entries[]
      | select(.value | test("^[\\^~]?[0-9]+\\.[0-9]+\\.[0-9]+$"))
      | "\(.key)|\(.value)"' "$manifest")
done < <(git ls-files 'ui/package.json' 'ui/packages/*/package.json' | sort)

# 5. Container image pins.
# Every image this repository pins is pulled from mirror.gcr.io, Google's copy
# of Docker Hub, by tag and digest, because Docker Hub limits anonymous pulls
# per address and the shared runners exhaust it. A digest that never moves rots
# like any other pin, and nothing else watches these: there is no Dependabot
# here.
#
# Per pin, Docker Hub's tag API gives the digest it serves for the tag and when
# it pushed it, and its tag list gives newer releases with their push times. A
# newer release counts when it keeps the pin's variant (the suffix after the
# version, such as -alpine), its number of version components and its major
# version, and Docker Hub has pushed it since it last rebuilt the pinned tag:
# Ubuntu 24.10 is "newer" than 24.04 by number, but Docker Hub stopped
# rebuilding it while 24.04 still gets rebuilds, so it is an abandoned line,
# not an upgrade. mirror.gcr.io's own digest for the tag is the SHA-256 of the
# manifest it serves, which is what a digest is.

# sha256_file prints the sha256:<hex> digest of a file's bytes.
sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    printf 'sha256:%s\n' "$(sha256sum "$1" | cut -d' ' -f1)"
  else
    printf 'sha256:%s\n' "$(shasum -a 256 "$1" | cut -d' ' -f1)"
  fi
}

# image_fetch <output file> <url> [curl arguments...] downloads one registry
# document, retrying a registry that does not answer as the npm lookup does.
image_fetch() {
  local out=$1 url=$2
  shift 2
  curl -fsS --retry 2 --retry-all-errors --max-time 30 -A sockerless-cloud-image-pins \
    -o "$out" "$@" "$url" 2>/dev/null
}

manifest_types='application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'

# copy_digest <repository> <tag> prints the digest mirror.gcr.io serves.
copy_digest() {
  image_fetch "$work/manifest" "$gcr_mirror/v2/$1/manifests/$2" \
    -H "Accept: $manifest_types" || return 1
  sha256_file "$work/manifest"
}

# newer_releases <pinned tag> <tag list document> <pinned tag's push time>
# prints "<tag> <push time>" for each newer release, newest first.
newer_releases() {
  jq -r --arg tag "$1" --arg since "$3" '
    def parse: capture("^(?<p>v?)(?<n>[0-9]+(\\.[0-9]+)*)(?<s>-.*)?$")
      | .s = (.s // "") | .n = (.n | split(".") | map(tonumber));
    ([$tag | parse] | first) as $pin
    | if $pin == null then empty else
        [ .results[]
          | select(.tag_last_pushed != null and .tag_last_pushed > $since)
          | . as $row
          | ([.name | parse] | first) as $c
          | select($c != null and $c.p == $pin.p and $c.s == $pin.s
              and ($c.n | length) == ($pin.n | length)
              and $c.n[0] == $pin.n[0] and $c.n > $pin.n)
          | {n: $c.n, name: $row.name, pushed: $row.tag_last_pushed} ]
        | sort_by(.n) | reverse | .[] | "\(.name) \(.pushed)"
      end' "$2"
}

echo "=== Container image pin freshness (adoption quarantine ${quarantine_seconds}s) ==="
image_pattern='mirror\.gcr\.io/[a-z0-9._/-]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}'
git grep -oE "$image_pattern" -- ':!*.md' >"$work/image-pins" || true
while IFS= read -r ref; do
  [[ -z $ref ]] && continue
  files=$(grep -F ":$ref" "$work/image-pins" | cut -d: -f1 | sort -u | tr '\n' ' ')
  registry=${ref%%/*}
  rest=${ref#*/}
  digest=${rest##*@}
  rest=${rest%@*}
  tag=${rest##*:}
  repository=${rest%:*}
  hub=$repository
  [[ $hub == */* ]] || hub="library/$hub"
  label="$registry/$repository:$tag (${files% })"

  if ! image_fetch "$work/hub-tag.json" "$docker_hub/v2/repositories/$hub/tags/$tag" ||
    ! image_fetch "$work/hub-tags.json" \
      "$docker_hub/v2/repositories/$hub/tags?page_size=100&ordering=last_updated&name=$(printf '%s' "$tag" | sed -E 's/^(v?[0-9]+).*/\1./')"; then
    echo "  FAIL  $label could not be read from Docker Hub after three attempts — this is the registry being unreachable, not a stale pin"
    fail=$((fail + 1))
    continue
  fi
  hub_digest=$(jq -r '.digest // empty' "$work/hub-tag.json")
  hub_pushed=$(jq -r '.tag_last_pushed // empty' "$work/hub-tag.json")
  if [[ -z $hub_digest ]] || ! hub_epoch=$(rfc3339_epoch "$hub_pushed"); then
    echo "  FAIL  $label: Docker Hub gave no digest or push time for the tag (a digest of unknown age is never adopted)"
    fail=$((fail + 1))
    continue
  fi
  if ! mirrored=$(copy_digest "$repository" "$tag"); then
    echo "  FAIL  $label could not be read from $registry after three attempts — this is the registry being unreachable, not a stale pin"
    fail=$((fail + 1))
    continue
  fi

  problems=""
  notes=""
  if [[ $hub_digest != "$digest" ]]; then
    age=$((now_epoch - hub_epoch))
    if ((age >= quarantine_seconds)); then
      problems="Docker Hub has served $hub_digest for the tag since $hub_pushed"
    else
      notes="Docker Hub moved the tag to $hub_digest at $hub_pushed ($(describe_age "$age") ago)"
    fi
  elif [[ $mirrored != "$digest" ]]; then
    problems="$registry serves $mirrored for the tag, not the pinned digest"
  fi
  while read -r newer pushed; do
    [[ -z $newer ]] && continue
    if ! newer_epoch=$(rfc3339_epoch "$pushed"); then
      problems="${problems:+$problems; }newer release $newer has an unreadable push time \"$pushed\""
      break
    fi
    age=$((now_epoch - newer_epoch))
    if ((age >= quarantine_seconds)); then
      problems="${problems:+$problems; }newer release $newer has been on Docker Hub since $pushed"
      break
    fi
    notes="${notes:+$notes; }newer release $newer pushed $pushed ($(describe_age "$age") ago)"
  done < <(newer_releases "$tag" "$work/hub-tags.json" "$hub_pushed")

  if [[ -n $problems ]]; then
    # Inherited only when every file pinning it pins it exactly as the
    # baseline does. A while-read loop rather than `for file in $files`,
    # because zsh does not split an unquoted variable into words.
    attributed=1
    while IFS= read -r file; do
      baseline_holds_pin "$file" "$repository:$tag" "$digest" || attributed=0
    done < <(grep -F ":$ref" "$work/image-pins" | cut -d: -f1 | sort -u)
    if ((attributed)); then
      echo "  INHERITED  $label: $problems"
      echo "      pin unchanged from $BASELINE; the scheduled dependency freshness run holds this one"
      if [ -n "${GITHUB_ACTIONS:-}" ]; then
        echo "::warning title=Container image pin is behind Docker Hub::${label}: ${problems} — inherited from ${BASELINE} rather than caused by this branch, so it does not fail here. Bundle the bump into this pull request; the scheduled run has nowhere else to put it."
      fi
      inherited=$((inherited + 1))
    else
      echo "  FAIL  $label: $problems"
      fail=$((fail + 1))
    fi
  elif [[ -n $notes ]]; then
    echo "  HELD  $label stays on $digest: $notes — inside the ${quarantine_seconds}s adoption quarantine, so it is not drift yet"
    held=$((held + 1))
  fi
done < <(cut -d: -f2- "$work/image-pins" | sort -u)
echo "  $(cut -d: -f2- "$work/image-pins" | sort -u | grep -c .) pinned image(s) compared with Docker Hub and the copy they are pulled from"

echo
if [[ -s "$work/go-proxy-stalled" ]]; then
  echo "The module proxy never answered these queries, so the versions they would have checked are unknown; re-run once it answers:" >&2
  sed 's/^/  /' "$work/go-proxy-stalled" >&2
  exit 1
fi
if [[ $held -gt 0 ]]; then
  echo "$held newer version(s) held: published less than ${quarantine_seconds}s ago and deliberately not adopted yet. They are re-checked on every run and become drift once they age out."
fi
if [[ $inherited -gt 0 ]]; then
  echo "$inherited dependency drift(s) inherited from $BASELINE: upstream moved under this branch rather than this branch letting the pin rot, so they do not fail here. The scheduled dependency freshness run carries no baseline and fails on them there; bundling the bump into the open pull request is what clears it."
fi
if [[ $fail -gt 0 ]]; then
  echo "$fail dependency drift(s) detected. Run \`make upgrade-deps\` from the affected module dirs (Go), update the provider constraint + \`terraform init -upgrade\` (TF), pin GitHub Actions to the newest adoptable semantic tag, or move a container image pin to the digest (or newer release) Docker Hub serves once its copy serves the same digest, then re-run this check." >&2
  exit 1
fi
echo "OK: every dependency this branch owns is on the newest version that has cleared the ${quarantine_seconds}s adoption quarantine."
exit 0
