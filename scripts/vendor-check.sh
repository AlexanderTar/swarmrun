#!/usr/bin/env bash
# vendor-check.sh: keep skills/vendor/<skill> reproducible from its upstream pin.
#
#   vendor-check.sh [--root DIR] --verify  [skill...]   rebuild each skill from its pin plus
#                                                       vendor-patches/<skill>/*.patch and
#                                                       diff it against skills/vendor/<skill>
#   vendor-check.sh [--root DIR] --diff    skill        print the hand edits in skills/vendor/<skill>
#                                                       that no patch covers yet, as a new patch
#   vendor-check.sh [--root DIR] --refresh [skill...]   for each source whose upstream changed, re-copy
#                                                       it, re-apply the patches and move the pin
#                                                       (graphify also bumps the CLI pin and its docs)
#
# --refresh prints "refreshed <skill>" for a skill it moved and "patch-failed <skill> <patch>" for one
# whose patch no longer applies (that skill is left untouched, the others still refresh, and the exit
# code is 1). Any other failure exits 2.
#
# A "- Exclude: <path-in-skill>" line drops upstream files we don't ship (before the patches apply).
# The pins live in each skill's VENDORED.md, one "- Pin:" line per upstream source:
#   - Pin: git <repo-url>@<commit> <path-in-repo> [<dest-in-skill>]
#   - Pin: pypi <package>@<version> <wheel-sha256> <path-in-wheel> [<dest-in-skill>]
# The path (a directory or a file) is copied into <dest-in-skill> (default: the skill root).
# Swarm's own edits are the patches, applied in file-name order with `git apply`; they are
# made against the tree the pins produce, with VENDORED.md left out of the comparison.
# internal/install/skills is the generated mirror: never edit it, run `make skills-sync`.
set -euo pipefail
shopt -s nullglob

die() {
  echo "vendor-check: $*" >&2
  exit 2
}

ROOT=$(cd "$(dirname "$0")/.." && pwd)
MODE=""
SKILLS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --root) ROOT=$(cd "${2:?--root needs a directory}" && pwd); shift ;;
    --verify | --diff | --refresh) MODE=$1 ;;
    -*) die "unknown flag $1" ;;
    *) SKILLS+=("$1") ;;
  esac
  shift
done
[ -n "$MODE" ] || die "usage: vendor-check.sh [--root DIR] (--verify [skill...] | --refresh [skill...] | --diff skill)"

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

PYPI=${VENDOR_PYPI_URL:-https://pypi.org}
VENDOR="$ROOT/skills/vendor"
PATCHES="$ROOT/vendor-patches"

if [ ${#SKILLS[@]} -eq 0 ]; then
  for md in "$VENDOR"/*/VENDORED.md; do
    SKILLS+=("$(basename "$(dirname "$md")")")
  done
fi

# pins SKILL: the "- Pin:" lines of its VENDORED.md, without the prefix.
pins() {
  sed -n 's/^- Pin: //p' "$VENDOR/$1/VENDORED.md"
}

# clone URL: a full clone of the upstream, cached for the run; prints its path.
clone() {
  local dir
  dir="$WORK/git/$(printf '%s' "$1" | cksum | cut -d' ' -f1)"
  if [ ! -d "$dir" ]; then
    git clone -q --no-checkout "$1" "$dir" >&2 || die "cannot clone $1"
  fi
  printf '%s\n' "$dir"
}

# place SRC TREE DEST: copy the file or directory SRC to TREE/DEST.
place() {
  if [ -d "$1" ]; then
    mkdir -p "$2/$3"
    cp -R "$1/." "$2/$3/"
  else
    [ "$3" != . ] || die "a file pin needs a destination path"
    mkdir -p "$(dirname "$2/$3")"
    cp "$1" "$2/$3"
  fi
}

# stage TREE KIND ARGS...: add one pinned source to TREE.
stage() {
  local tree=$1 kind=$2
  shift 2
  case "$kind" in
    git)
      local url=${1%@*} sha=${1##*@} path=$2 dest=${3:-.} repo tmp
      repo=$(clone "$url")
      tmp=$(mktemp -d "$WORK/src.XXXXXX")
      git -C "$repo" archive "$sha" -- "$path" | tar -x -C "$tmp" || die "$url has no $path at $sha"
      place "$tmp/$path" "$tree" "$dest"
      ;;
    pypi)
      local pkg=${1%@*} version=${1##*@} sha=$2 path=${3//\{version\}/${1##*@}} dest=${4:-.} whl
      whl=$(wheel "$pkg" "$version" "$sha")
      [ -e "$whl/$path" ] || die "$pkg $version has no $path"
      place "$whl/$path" "$tree" "$dest"
      ;;
    *) die "unknown pin kind $kind" ;;
  esac
}

# pypi_release PKG [VERSION]: "<version> <wheel-url> <wheel-sha256>" of that release, or the latest.
pypi_release() {
  curl -fsSL "$PYPI/pypi/$1${2:+/$2}/json" | python3 -I -c '
import json, sys
d = json.load(sys.stdin)
for u in d["urls"]:
    if u["packagetype"] == "bdist_wheel":
        print(d["info"]["version"], u["url"], u["digests"]["sha256"])
        break' || die "cannot read PyPI release $1 ${2:-latest}"
}

# wheel PKG VERSION SHA256: download the release's wheel, check it against the pinned hash,
# unpack it once per run; prints the directory.
wheel() {
  local dir="$WORK/pypi/$1-$2" url got
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir"
    url=$(pypi_release "$1" "$2" | cut -d' ' -f2)
    [ -n "$url" ] || die "$1 $2 has no wheel on PyPI"
    curl -fsSL -o "$WORK/pypi/$1-$2.whl" "$url" || die "cannot download $url"
    got=$(python3 -I -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$WORK/pypi/$1-$2.whl")
    [ "$got" = "$3" ] || die "$1 $2: wheel sha256 is $got, the pin says $3"
    python3 -I -m zipfile -e "$WORK/pypi/$1-$2.whl" "$dir"
  fi
  printf '%s\n' "$dir"
}

# build SKILL TREE [PINFILE]: the skill's tree as its pins (default: its VENDORED.md's) and patches
# produce it. Returns 3 (naming the patch in FAILED_PATCH) when a patch no longer applies.
build() {
  local skill=$1 tree=$2 pinfile=${3:-} kind rest patch path
  mkdir -p "$tree"
  while read -r kind rest; do
    [ -n "$kind" ] || continue
    # shellcheck disable=SC2086 # the pin line is space-separated words by design
    stage "$tree" "$kind" $rest
  done < <(if [ -n "$pinfile" ]; then cat "$pinfile"; else pins "$skill"; fi)
  while read -r path; do
    rm -rf "${tree:?}/$path"
  done < <(sed -n 's/^- Exclude: //p' "$VENDOR/$skill/VENDORED.md")
  for patch in "$PATCHES/$skill"/*.patch; do
    if ! (cd "$tree" && git apply --whitespace=nowarn "$patch") 2>"$WORK/apply.err"; then
      FAILED_PATCH=$(basename "$patch")
      echo "vendor-check: $skill: patch $FAILED_PATCH does not apply:" >&2
      sed 's/^/  /' "$WORK/apply.err" >&2
      return 3
    fi
  done
}

# compare TREE SKILL: diff TREE against the vendored dir, ignoring VENDORED.md.
compare() {
  diff -r -x VENDORED.md "$1" "$VENDOR/$2"
}

verify() {
  local skill failed=0 tree
  for skill in "${SKILLS[@]}"; do
    [ -f "$VENDOR/$skill/VENDORED.md" ] || die "$skill is not a vendored skill"
    tree="$WORK/tree/$skill"
    if ! build "$skill" "$tree"; then
      failed=1
      continue
    fi
    if ! compare "$tree" "$skill" >"$WORK/diff.out"; then
      echo "vendor-check: $skill differs from its pin plus patches; run --diff $skill and add the result as a patch:"
      cat "$WORK/diff.out"
      failed=1
    else
      echo "vendor-check: $skill ok"
    fi
  done
  return $failed
}

# show_diff SKILL: the edits the patches don't cover, as a patch for vendor-patches/SKILL/.
show_diff() {
  local skill=$1 out=$WORK/diff/$1
  [ -f "$VENDOR/$skill/VENDORED.md" ] || die "$skill is not a vendored skill"
  build "$skill" "$out/a" || return 1
  mkdir -p "$out/b"
  cp -R "$VENDOR/$skill/." "$out/b/"
  rm -f "$out/a/VENDORED.md" "$out/b/VENDORED.md"
  # git diff --no-index exits 1 when the trees differ.
  (cd "$out" && git diff --no-index --no-prefix --binary a b) || [ $? -eq 1 ]
}

# bump KIND ARGS...: print the pin line as it reads against the upstream's latest, which is the
# same line when the pinned path (git) or the release (pypi) did not change.
bump() {
  local kind=$1 repo head latest wsha
  shift
  case "$kind" in
    git)
      repo=$(clone "${1%@*}")
      head=$(git -C "$repo" rev-parse HEAD)
      if git -C "$repo" diff --quiet "${1##*@}" "$head" -- "$2" 2>/dev/null; then
        echo "git $*"
      else
        echo "git ${1%@*}@$head ${*:2}"
      fi
      ;;
    pypi)
      read -r latest _ wsha < <(pypi_release "${1%@*}")
      if [ "$latest" = "${1##*@}" ]; then
        echo "pypi $*"
      else
        echo "pypi ${1%@*}@$latest $wsha ${*:3}"
      fi
      ;;
    *) die "unknown pin kind $kind" ;;
  esac
}

# replace_literal FILE OLD NEW: swap OLD for NEW where it stands alone (not inside a longer
# number or dotted version).
replace_literal() {
  OLD=$2 NEW=$3 perl -pi -e 's/(?<![0-9.])\Q$ENV{OLD}\E(?![0-9])/$ENV{NEW}/g' "$1"
}

# bump_graphify_cli OLD NEW: the graphify CLI pin (internal/install/graphify.go) and every doc and
# test that names that version, outside the vendored trees and the generated mirror.
bump_graphify_cli() {
  local f files
  files=$(grep -rlF --include='*.go' --include='*.md' -e "$1" "$ROOT/internal" "$ROOT/cmd" "$ROOT/skills" "$ROOT/README.md" 2>/dev/null |
    grep -v -e '/internal/install/skills/' -e '/skills/vendor/[^/]*/' || true)
  for f in $files; do
    replace_literal "$f" "$1" "$2"
  done
}

# refresh_pins SKILL OLDPINS NEWPINS: move the pin values and the date in VENDORED.md.
refresh_pins() {
  local skill=$1 old new oldv newv md="$VENDOR/$1/VENDORED.md"
  while IFS= read -r old <&3 && IFS= read -r new <&4; do
    [ "$old" != "$new" ] || continue
    oldv=$(echo "$old" | cut -d' ' -f2)
    newv=$(echo "$new" | cut -d' ' -f2)
    echo "  ${newv%@*}: ${oldv##*@} -> ${newv##*@}"
    replace_literal "$md" "${oldv##*@}" "${newv##*@}"
    if [ "${old%% *}" = pypi ]; then
      # a wheel's hash is the pin's third word
      replace_literal "$md" "$(echo "$old" | cut -d' ' -f3)" "$(echo "$new" | cut -d' ' -f3)"
      [ "$skill" != graphify ] || bump_graphify_cli "${oldv##*@}" "${newv##*@}"
    fi
  done 3<"$2" 4<"$3"
  D=$(date +%F) perl -pi -e 's/^- Vendored on: .*/- Vendored on: $ENV{D}/' "$md"
}

refresh() {
  local skill failed=0 tree newpins kind rest line moved
  mkdir -p "$WORK/newpins"
  for skill in "${SKILLS[@]}"; do
    [ -f "$VENDOR/$skill/VENDORED.md" ] || die "$skill is not a vendored skill"
    newpins="$WORK/newpins/$skill"
    : >"$newpins"
    moved=0
    while read -r kind rest; do
      [ -n "$kind" ] || continue
      # shellcheck disable=SC2086 # the pin line is space-separated words by design
      line=$(bump "$kind" $rest)
      [ "$line" = "$kind $rest" ] || moved=1
      printf '%s\n' "$line" >>"$newpins"
    done < <(pins "$skill")
    [ $moved -eq 1 ] || continue

    tree="$WORK/tree/$skill"
    if ! build "$skill" "$tree" "$newpins"; then
      echo "patch-failed $skill $FAILED_PATCH"
      failed=1
      continue
    fi
    echo "refreshed $skill"
    pins "$skill" >"$WORK/oldpins"
    find "$VENDOR/$skill" -mindepth 1 -maxdepth 1 ! -name VENDORED.md -exec rm -rf {} +
    cp -R "$tree/." "$VENDOR/$skill/"
    refresh_pins "$skill" "$WORK/oldpins" "$newpins"
  done
  return $failed
}

case "$MODE" in
  --verify) verify ;;
  --refresh) refresh ;;
  --diff)
    [ ${#SKILLS[@]} -eq 1 ] || die "--diff takes exactly one skill"
    show_diff "${SKILLS[0]}"
    ;;
esac
