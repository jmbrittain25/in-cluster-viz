#!/bin/sh
# Checks out another of the three repositories beside this one, for the checks on
# GitHub: scripts/companion.sh multi-int-sim. It takes the branch with the name of
# the one being checked if there is one, so that a change to several repositories
# is tried as a whole, and main otherwise.
set -eu
url=https://github.com/jmbrittain25/$1.git
branch=${GITHUB_HEAD_REF:-${GITHUB_REF_NAME:-main}}
git ls-remote --exit-code --heads "$url" "refs/heads/$branch" > /dev/null || branch=main
echo "$1: $branch"
git clone --quiet --depth 1 --branch "$branch" "$url" "$(dirname "$0")/../../$1"
