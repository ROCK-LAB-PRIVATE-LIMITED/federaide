#!/usr/bin/env bash
# Only update the named README images on the latest published release.
set -euo pipefail
: "${METRICS:?}" "${GITHUB_REPOSITORY:?}" "${GITHUB_SHA:?}"
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
read -ra metrics <<< "$METRICS"
for metric in "${metrics[@]}"; do
  [[ $metric =~ ^([a-z-]+)=([0-9]+([.][0-9]+)?%?)$ ]] || exit 1
  key=${BASH_REMATCH[1]}
  value=${BASH_REMATCH[2]}
  case "$key" in
    go-statements) label=test%20coverage ;;
    tui-statements|tools-statements) label=${key//-/%20} ;;
    *) exit 1 ;;
  esac
  image="$dir/ci-$key.png"
  curl -fsSL --retry 3 --max-time 30 \
    "https://img.shields.io/badge/$label-${value//%/%25}-087c76.png" -o "$image"
  [[ $(file -b --mime-type "$image") == image/png ]] || exit 1
done

# A slower build must not overwrite metrics from a newer main commit.
head=$(gh api "repos/$GITHUB_REPOSITORY/commits/main" --jq .sha)
if [[ $head != "$GITHUB_SHA" ]]; then
  echo "A newer commit is on main. Skipping badge upload."
  exit 0
fi
tag=$(gh release view --repo "$GITHUB_REPOSITORY" --json tagName --jq .tagName)
gh release upload "$tag" "$dir"/ci-*.png --repo "$GITHUB_REPOSITORY" --clobber
