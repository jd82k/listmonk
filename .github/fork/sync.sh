#!/usr/bin/env bash
# Rebuilds this fork's "patched" branch: the upstream project's default branch (master), plus the fixes
# listed in .github/fork/fixes, plus this fork's own files (.github/fork, its workflow and
# PATCHED.md). Also keeps the fork's default branch equal to upstream's.
#
# Run by .github/workflows/fork-sync.yml, from a checkout of "patched" with all history, pushing
# with a token that may change workflow files (upstream commits do). Needs UPSTREAM
# (owner/name) and GH_TOKEN for the GitHub API; writes changed, version, sha and images (from
# .github/fork/images.json) to $GITHUB_OUTPUT.
#
# A fix is a branch of this fork, made from upstream's default branch, whose own commits are the
# fix. Those commits are copied onto upstream's default branch (cherry-pick). Once upstream has the
# fix, the copy changes nothing and it is listed as included upstream: take its line out of the
# fixes file. Anything that does not apply stops the run with an error, and "patched" stays as it
# was.
#
# The version is <upstream's newest release>-nightly.g<upstream commit>, e.g.
# 7.0.0-beta.3-nightly.g185b0a6f. listmonk runs its database migrations at every start, without
# recording them, for a version with "nightly" in it: upstream's unreleased migrations may still
# change.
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

# The default branch: as upstream's. Only ever moves forward; one that went its own way stops
# the run.
git push --quiet origin "refs/remotes/upstream/$BRANCH:refs/heads/$BRANCH"

# The newest release, vX.Y.Z or a beta or release candidate of it (listmonk does not mark its
# betas as prereleases), only for the version string. Releases come newest first; "nightly" is a
# moving tag, not a release.
tag="$(gh api "repos/$UPSTREAM/releases" --paginate --jq '.[] | select(.draft == false) | .tag_name' |
  grep -m 1 -E '^v[0-9]+\.[0-9]+\.[0-9]+(-(beta|rc)\.[0-9]+)?$' || true)"
[ -n "$tag" ] || { echo "::error::No release of $UPSTREAM found"; exit 1; }
base="$(git rev-parse --short=8 "refs/remotes/upstream/$BRANCH")"
version="${tag#v}-nightly.g$base"
echo "Upstream's $BRANCH at $base, newest release $tag: version $version"
git checkout --quiet --detach "refs/remotes/upstream/$BRANCH"

applied=""
included=""
# A branch built on one above it in fixes brings only its own commits.
earlier=()
while IFS=$'\t' read -r branch link title || [ -n "$branch" ]; do
  case "$branch" in "" | "#"*) continue ;; esac
  git fetch --quiet origin "+refs/heads/$branch:refs/remotes/origin/$branch"
  commits="$(git rev-list --reverse --no-merges "refs/remotes/origin/$branch" "^refs/remotes/upstream/$BRANCH" "${earlier[@]}")"
  if [ -z "$commits" ]; then
    echo "::error::$branch has no commits of its own over upstream's $BRANCH and the fixes above it. If upstream merged it, take it out of .github/fork/fixes."
    exit 1
  fi
  before="$(git rev-parse HEAD)"
  # shellcheck disable=SC2086 # one commit id per word
  if ! git cherry-pick --empty=drop $commits; then
    git cherry-pick --abort || true
    echo "::error::$branch does not apply to upstream's $BRANCH with the fixes above it in .github/fork/fixes. Bring it up to date with upstream's $BRANCH."
    exit 1
  fi
  earlier+=("^refs/remotes/origin/$branch")
  line="- [$title]($link) (branch \`$branch\` at $(git rev-parse --short=12 "refs/remotes/origin/$branch"))"
  if [ "$(git rev-parse HEAD)" = "$before" ]; then
    echo "$branch: already in upstream's $BRANCH"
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

{
  echo "# $UPSTREAM $BRANCH, patched"
  echo
  echo "This branch is upstream's development branch \`$BRANCH\` at [$base](https://github.com/$UPSTREAM/commit/$base) (newest release: $tag) with the fixes below."
  echo "It is rebuilt every day from upstream's \`$BRANCH\`, so it is force-pushed; each fix also has a branch of its own."
  echo "Being unreleased code, listmonk runs its database migrations at every start (its version has \"nightly\" in it)."
  echo
  echo "## Fixes"
  echo
  if [ -n "$applied" ]; then printf '%s' "$applied"; else echo "None."; fi
  if [ -n "$included" ]; then
    echo
    echo "## Fixes now upstream"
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
git commit --quiet -m "Patched $BRANCH at $base: this fork's build and notes"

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
