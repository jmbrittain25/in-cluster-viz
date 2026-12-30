#!/bin/sh
# The three repositories meet only in files and messages, so each has its own copy
# of the packages that read and write them. multi-int-sim is their home: change
# them there first, then copy.
#
#   scripts/formats.sh check [multi-int-sim]   say where the copies here differ
#   scripts/formats.sh copy  [multi-int-sim]   take them over
#
# The folder is where multi-int-sim is checked out, beside this repository if not given.
set -eu
cd "$(dirname "$0")/.."
home=${2:-../multi-int-sim}
own=$(sed -n 's/^module //p' go.mod)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for p in class feed geo kafka objstore wire; do
  mkdir -p "$tmp/internal"
  cp -R "$home/internal/$p" "$tmp/internal/$p"
done
find "$tmp" -name '*.go' -exec sed -i.bak "s#github.com/jmbrittain25/multi-int-sim/#$own/#" {} +
find "$tmp" -name '*.bak' -delete
case ${1:-} in
check)
  bad=0
  for p in class feed geo kafka objstore wire; do diff -r "$tmp/internal/$p" "internal/$p" || bad=1; done
  [ $bad = 0 ] || { echo "The formats differ from multi-int-sim. If its version is right, run scripts/formats.sh copy." >&2; exit 1; }
  echo "The formats are those of multi-int-sim." ;;
copy)
  for p in class feed geo kafka objstore wire; do rm -rf "internal/$p"; cp -R "$tmp/internal/$p" "internal/$p"; done ;;
*) sed -n '2,10s/^# \{0,1\}//p' "$0"; exit 2 ;;
esac
