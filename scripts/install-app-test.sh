#!/bin/sh
# make install-app tests: runs the real Makefile target against a temp APP_DIR with stub
# osascript, pgrep, pkill, open, cp and mv first on PATH, so it never quits, launches or
# replaces the real Swarm.app and never builds it (make -o app).
# POSIX sh, set -eu.
set -eu

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PASS=0
FAIL=0

ok() {
  PASS=$((PASS + 1))
  printf 'ok: %s\n' "$1"
}

not_ok() {
  FAIL=$((FAIL + 1))
  printf 'FAIL: %s\n%s\n' "$1" "${2:-}" >&2
}

REAL_MV="$(command -v mv)"
REAL_CP="$(command -v cp)"

# new_env makes a temp APP_DIR holding an old Swarm.app (marker "old") and a fresh build (marker "new").
new_env() {
  TMP_ROOT="$(mktemp -d)"
  STUB_BIN="$TMP_ROOT/bin"
  APP_DIR="$TMP_ROOT/Applications"
  BUILT="$TMP_ROOT/build/Swarm.app"
  mkdir -p "$STUB_BIN" "$APP_DIR/Swarm.app/Contents" "$BUILT/Contents"
  printf old >"$APP_DIR/Swarm.app/Contents/version"
  printf new >"$BUILT/Contents/version"
  for tool in osascript pkill open; do
    printf '#!/bin/sh\nexit 0\n' >"$STUB_BIN/$tool"
  done
  printf '#!/bin/sh\nexit 1\n' >"$STUB_BIN/pgrep" # no Swarm process is running
  # cp fails after writing part of the destination when FAIL_CP is set.
  cat >"$STUB_BIN/cp" <<STUB
#!/bin/sh
if [ -n "\${FAIL_CP:-}" ]; then
  for last; do :; done
  mkdir -p "\$last" && printf partial >"\$last/partial"
  echo "cp: injected failure" >&2
  exit 1
fi
exec "$REAL_CP" "\$@"
STUB
  # mv fails when moving the new copy into place and FAIL_MV is set; moving the old app back works.
  cat >"$STUB_BIN/mv" <<STUB
#!/bin/sh
if [ -n "\${FAIL_MV:-}" ]; then
  case "\$1" in */.Swarm.app.new) echo "mv: injected failure" >&2; exit 1 ;; esac
fi
exec "$REAL_MV" "\$@"
STUB
  chmod +x "$STUB_BIN"/*
}

# run_install runs make install-app and sets RC and OUT.
run_install() {
  set +e
  OUT="$(cd "$REPO_ROOT" && PATH="$STUB_BIN:$PATH" make -o app install-app APP_DIR="$APP_DIR" APP_SRC="$BUILT" 2>&1)"
  RC=$?
  set -e
  unset FAIL_CP FAIL_MV # a one-shot prefix assignment can outlive a function call in sh
}

version() { cat "$APP_DIR/Swarm.app/Contents/version" 2>/dev/null || printf missing; }

debris() {
  find "$APP_DIR" -mindepth 1 -maxdepth 1 ! -name Swarm.app | sort | tr '\n' ' '
}

# 1. Success swaps in the new app and leaves no temporary copy.
new_env
run_install
if [ "$RC" -eq 0 ] && [ "$(version)" = new ] && [ -z "$(debris)" ]; then
  ok "a successful install swaps in the new app and leaves no temporary copy"
else
  not_ok "a successful install swaps in the new app and leaves no temporary copy" "rc=$RC version=$(version) debris=$(debris)
$OUT"
fi

# 2. A failing copy keeps the old app and cleans up.
new_env
FAIL_CP=1 run_install
if [ "$RC" -ne 0 ] && [ "$(version)" = old ] && [ -z "$(debris)" ]; then
  ok "a failing copy keeps the old app and leaves no temporary copy"
else
  not_ok "a failing copy keeps the old app and leaves no temporary copy" "rc=$RC version=$(version) debris=$(debris)
$OUT"
fi

# 3. A failing move into place restores the old app.
new_env
FAIL_MV=1 run_install
if [ "$RC" -ne 0 ] && [ "$(version)" = old ] && [ -z "$(debris)" ]; then
  ok "a failing move into place restores the old app"
else
  not_ok "a failing move into place restores the old app" "rc=$RC version=$(version) debris=$(debris)
$OUT"
fi

# 4. A run that died between the two moves left no Swarm.app; the next run recovers and installs.
new_env
"$REAL_MV" "$APP_DIR/Swarm.app" "$APP_DIR/.Swarm.app.old"
FAIL_CP=1 run_install
if [ "$RC" -ne 0 ] && [ "$(version)" = old ]; then
  ok "an interrupted earlier install is rolled back before a failing one"
else
  not_ok "an interrupted earlier install is rolled back before a failing one" "rc=$RC version=$(version) debris=$(debris)
$OUT"
fi

# 5. First install, with no app yet.
new_env
rm -rf "$APP_DIR/Swarm.app"
run_install
if [ "$RC" -eq 0 ] && [ "$(version)" = new ] && [ -z "$(debris)" ]; then
  ok "the first install works with no app in place"
else
  not_ok "the first install works with no app in place" "rc=$RC version=$(version) debris=$(debris)
$OUT"
fi

printf '%s passed, %s failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
