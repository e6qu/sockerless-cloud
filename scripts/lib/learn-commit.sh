# shellcheck shell=bash
# learn_commit_id prints the source commit a Microsoft Learn page was built
# from, or nothing. Learn serves a page's Markdown in two shapes: one whose
# front matter carries git_commit_id, and a short one with only the title,
# description, canonical URL and update time. The HTML rendering always names
# the commit in <meta name="git_commit_id">, so read it there when the
# Markdown does not.
#
# Usage: learn_commit_id <markdown-file> <page-url>
learn_commit_id() {
  local markdown="$1" url="$2" sha
  sha="$(sed -n 's/^git_commit_id: *\([0-9a-f]\{40\}\) *$/\1/p' "$markdown" | head -1)"
  if [ -z "$sha" ]; then
    sha="$(curl -fsSL --max-time 30 --retry 4 --retry-all-errors --retry-max-time 120 "$url" 2>/dev/null |
      sed -n 's/.*<meta name="git_commit_id" content="\([0-9a-f]\{40\}\)".*/\1/p' | head -1)" || sha=""
  fi
  printf '%s' "$sha"
}
