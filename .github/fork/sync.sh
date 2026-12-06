#!/usr/bin/env bash
# Rebuilds this fork's "patched" branch: the upstream project's latest release, plus the fixes
# listed in .github/fork/fixes, plus this fork's own files (.github/fork, its workflow and
# PATCHED.md). Also keeps the fork's default branch equal to upstream's.
#
# Run by .github/workflows/fork-sync.yml, from a checkout of "patched" with all history, pushing
# with a token that may change workflow files (upstream commits do). Needs UPSTREAM
# (owner/name) and GH_TOKEN for the GitHub API; writes changed, version, sha and images (from
# .github/fork/images.json) to $GITHUB_OUTPUT.
#
# A fix is a branch of this fork, made from upstream's default branch (or from the release, when
# that branch has moved too far), whose own commits are the fix. Those commits are copied onto the
# release (cherry-pick), so nothing unreleased from upstream's default branch comes along. Once a release has the fix, the copy changes nothing and it is listed as included
# upstream: take its line out of the fixes file. Anything that does not apply stops the run with
# an error, and "patched" stays as it was.
set -euo pipefail

: "${UPSTREAM:?owner/name of the upstream repository}"
OUT="${GITHUB_OUTPUT:-/dev/stdout}"
KEEP="$(mktemp -d)"

git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"

# This fork's own files, from the "patched" being rebuilt.
cp -r .github/fork "$KEEP/fork"
cp .github/workflows/fork-sync.yml "$KEEP/fork-sync.yml"

BRANCH="$(gh api "repos/$UPSTREAM" --jq .default_branch)"
git remote add upstream "https://github.com/$UPSTREAM.git" 2>/dev/null || true
git fetch --quiet --no-tags upstream "$BRANCH"
git fetch --quiet --force upstream "+refs/tags/*:refs/tags/*"

# The default branch: as upstream's. Only ever moves forward; one that went its own way stops
# the run.
git push --quiet origin "refs/remotes/upstream/$BRANCH:refs/heads/$BRANCH"

# The newest stable release, vX.Y.Z. Not GitHub's "latest release": listmonk marks its betas
# (v7.0.0-beta.3) as that.
tag="$(gh api "repos/$UPSTREAM/releases" --paginate --jq '.[] | select(.draft == false and .prerelease == false) | .tag_name' |
  grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)"
[ -n "$tag" ] || { echo "::error::No stable release of $UPSTREAM found"; exit 1; }
echo "Upstream's latest stable release: $tag"
git checkout --quiet --detach "refs/tags/$tag"

applied=""
included=""
while IFS=$'\t' read -r branch link title || [ -n "$branch" ]; do
  case "$branch" in "" | "#"*) continue ;; esac
  git fetch --quiet origin "+refs/heads/$branch:refs/remotes/origin/$branch"
  commits="$(git rev-list --reverse --no-merges "refs/remotes/origin/$branch" "^refs/remotes/upstream/$BRANCH" "^refs/tags/$tag")"
  if [ -z "$commits" ]; then
    echo "::error::$branch has no commits of its own over upstream's $BRANCH. If upstream merged it, take it out of .github/fork/fixes."
    exit 1
  fi
  before="$(git rev-parse HEAD)"
  # shellcheck disable=SC2086 # one commit id per word
  if ! git cherry-pick --empty=drop $commits; then
    git cherry-pick --abort || true
    echo "::error::$branch does not apply to $tag with the fixes above it in .github/fork/fixes. Bring it up to date with upstream's $BRANCH, or make it fit the release."
    exit 1
  fi
  line="- [$title]($link) (branch \`$branch\` at $(git rev-parse --short=12 "refs/remotes/origin/$branch"))"
  if [ "$(git rev-parse HEAD)" = "$before" ]; then
    echo "$branch: already in $tag"
    included+="$line"$'\n'
  else
    echo "$branch: applied"
    applied+="$line"$'\n'
  fi
done <"$KEEP/fork/fixes"

# Only this fork's workflow: upstream's would deploy upstream's servers or need its secrets.
rm -rf .github/workflows .github/fork
mkdir -p .github/workflows
cp "$KEEP/fork-sync.yml" .github/workflows/fork-sync.yml
cp -r "$KEEP/fork" .github/fork

version="${tag#v}"
{
  echo "# $UPSTREAM $tag, patched"
  echo
  echo "This branch is the official release [$tag](https://github.com/$UPSTREAM/releases/tag/$tag) with the fixes below, which the release does not have yet."
  echo "It is rebuilt every day from the latest release, so it is force-pushed; each fix also has a branch of its own."
  echo
  echo "## Fixes"
  echo
  if [ -n "$applied" ]; then printf '%s' "$applied"; else echo "None."; fi
  if [ -n "$included" ]; then
    echo
    echo "## Fixes now in the release"
    echo
    printf '%s' "$included"
  fi
  echo
  echo "## Docker images"
  echo
  echo "For linux/amd64 and linux/arm64, tagged \`latest\` and \`$version-patched\`:"
  echo
  jq -r --arg owner "${GITHUB_REPOSITORY_OWNER:-jd82k}" '.[] | "- `ghcr.io/\($owner)/\(.name)`"' \
    "$KEEP/fork/images.json"
  echo
  echo "Use them as the official images; see the official documentation for everything else."
} >PATCHED.md

git add -A
git commit --quiet -m "Patched $tag: this fork's build and notes"

old="$(git rev-parse --verify --quiet refs/remotes/origin/patched || true)"
if [ -n "$old" ] && [ "$(git rev-parse 'HEAD^{tree}')" = "$(git rev-parse "$old^{tree}")" ]; then
  echo "Nothing changed."
  echo "changed=false" >>"$OUT"
else
  git push --quiet --force-with-lease="refs/heads/patched:$old" origin "HEAD:refs/heads/patched"
  echo "changed=true" >>"$OUT"
fi
echo "version=$version" >>"$OUT"
echo "sha=$(git rev-parse HEAD)" >>"$OUT"
echo "images=$(jq -c . .github/fork/images.json)" >>"$OUT"
