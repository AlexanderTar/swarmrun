#!/usr/bin/env bash
# vendor-check.sh: keep skills/vendor/<skill> reproducible from its upstream pin.
#
#   vendor-check.sh [--root DIR] --verify  [skill...]   rebuild each skill from its pin plus
#                                                       vendor-patches/<skill>/*.patch and
#                                                       diff it against skills/vendor/<skill>
#   vendor-check.sh [--root DIR] --diff    skill        print the hand edits in skills/vendor/<skill>
#                                                       that no patch covers yet, as a new patch
#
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
    --verify | --diff) MODE=$1 ;;
    -*) die "unknown flag $1" ;;
    *) SKILLS+=("$1") ;;
  esac
  shift
done
[ -n "$MODE" ] || die "usage: vendor-check.sh [--root DIR] (--verify [skill...] | --diff skill)"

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

# wheel PKG VERSION SHA256: download the release's wheel, check it against the pinned hash,
# unpack it once per run; prints the directory.
wheel() {
  local dir="$WORK/pypi/$1-$2" url got
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir"
    url=$(curl -fsSL "$PYPI/pypi/$1/$2/json" | python3 -I -c '
import json, sys
for u in json.load(sys.stdin)["urls"]:
    if u["packagetype"] == "bdist_wheel":
        print(u["url"])
        break') || die "cannot read the PyPI release $1 $2"
    [ -n "$url" ] || die "$1 $2 has no wheel on PyPI"
    curl -fsSL -o "$WORK/pypi/$1-$2.whl" "$url" || die "cannot download $url"
    got=$(python3 -I -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$WORK/pypi/$1-$2.whl")
    [ "$got" = "$3" ] || die "$1 $2: wheel sha256 is $got, the pin says $3"
    python3 -I -m zipfile -e "$WORK/pypi/$1-$2.whl" "$dir"
  fi
  printf '%s\n' "$dir"
}

# build SKILL TREE: the skill's tree as its pins and patches produce it.
# Returns 3 (after naming the patch) when a patch no longer applies.
build() {
  local skill=$1 tree=$2 kind rest patch
  mkdir -p "$tree"
  while read -r kind rest; do
    [ -n "$kind" ] || continue
    # shellcheck disable=SC2086 # the pin line is space-separated words by design
    stage "$tree" "$kind" $rest
  done < <(pins "$skill")
  for patch in "$PATCHES/$skill"/*.patch; do
    if ! (cd "$tree" && git apply --whitespace=nowarn "$patch") 2>"$WORK/apply.err"; then
      echo "vendor-check: $skill: patch $(basename "$patch") does not apply:" >&2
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

case "$MODE" in
  --verify) verify ;;
  --diff)
    [ ${#SKILLS[@]} -eq 1 ] || die "--diff takes exactly one skill"
    show_diff "${SKILLS[0]}"
    ;;
esac
