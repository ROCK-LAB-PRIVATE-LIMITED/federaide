#!/usr/bin/env bash
# Publish only generated SVGs. Keep source branches and the working tree intact.
set -euo pipefail
[[ -n "$METRICS" ]]
ref=refs/heads/ci-badges
export GIT_INDEX_FILE="$RUNNER_TEMP/badges.index"
parent=""
if git ls-remote --exit-code origin "$ref" >/dev/null; then
  git fetch --depth=1 origin "$ref"
  parent=$(git rev-parse FETCH_HEAD)
  git read-tree FETCH_HEAD
else
  git read-tree --empty
fi

read -ra metrics <<< "$METRICS"
for metric in "${metrics[@]}"; do
  [[ $metric =~ ^([a-z-]+)=([0-9]+([.][0-9]+)?%?)$ ]] || exit 1
  key=${BASH_REMATCH[1]}
  value=${BASH_REMATCH[2]}
  label=${key//-/ }
  blob=$(git hash-object -w --stdin <<SVG
<svg xmlns="http://www.w3.org/2000/svg" width="168" height="20" role="img" aria-label="$label $value">
  <title>$label $value</title>
  <rect width="168" height="20" rx="3" fill="#087c76"/>
  <path fill="#374151" d="M3 0H112V20H3Q0 20 0 17V3Q0 0 3 0"/>
  <g fill="white" font-family="Verdana,sans-serif" font-size="11" text-anchor="middle">
    <text x="56" y="14">$label</text><text x="140" y="14">$value</text>
  </g>
</svg>
SVG
)
  git update-index --add --cacheinfo "100644,$blob,$key.svg"
done
tree=$(git write-tree)
if [[ -n "$parent" ]] && [[ "$tree" == "$(git rev-parse FETCH_HEAD^{tree})" ]]; then exit 0; fi
commit=$(git -c user.name=github-actions[bot] -c user.email=41898282+github-actions[bot]@users.noreply.github.com commit-tree "$tree" ${parent:+-p "$parent"} -m "Test metrics for $GITHUB_SHA")
git push origin "$commit:$ref"
