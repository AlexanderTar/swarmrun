// scripts/cf-purge.sh against a stubbed curl: it never reaches the Cloudflare API.
import { execFileSync } from "node:child_process";
import { chmodSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import assert from "node:assert/strict";

const SCRIPT = new URL("./cf-purge.sh", import.meta.url).pathname;
const TOKEN = "tok-secret-1234567890";

// A curl stub: logs its argv, stdin and the request body to $STUB_LOG and
// answers the zone lookup with $STUB_ZONES and the purge with $STUB_PURGE.
function stubDir() {
  const dir = mkdtempSync(join(tmpdir(), "cf-purge-"));
  const curl = join(dir, "curl");
  writeFileSync(
    curl,
    `#!/bin/sh
{ printf 'ARGS: %s\\n' "$*"; printf 'STDIN: %s\\n' "$(cat)"; } >> "$STUB_LOG"
case "$*" in
  *purge_cache*) printf '%s' "$STUB_PURGE" ;;
  *zones*) printf '%s' "$STUB_ZONES" ;;
esac
exit "\${STUB_EXIT:-0}"
`,
  );
  chmodSync(curl, 0o755);
  return dir;
}

function run({ zones, purge = '{"success":true}', exit = 0, token = TOKEN }) {
  const dir = stubDir();
  const log = join(dir, "log");
  writeFileSync(log, "");
  const env = {
    PATH: `${dir}:${process.env.PATH}`,
    STUB_LOG: log,
    STUB_ZONES: zones,
    STUB_PURGE: purge,
    STUB_EXIT: String(exit),
  };
  if (token) env.CLOUDFLARE_API_TOKEN = token;
  let code = 0;
  let out = "";
  try {
    out = execFileSync("sh", [SCRIPT, "swarmrun.dev"], { env, encoding: "utf8", stdio: "pipe" });
  } catch (err) {
    code = err.status ?? 1;
    out = (err.stdout ?? "") + (err.stderr ?? "");
  }
  return { code, out, log: readFileSync(log, "utf8") };
}

const zone = (status) =>
  JSON.stringify({ success: true, result: [{ id: "zone123", name: "swarmrun.dev", status }] });

test("a missing zone logs a notice and exits 0 without purging", () => {
  const r = run({ zones: '{"success":true,"result":[]}' });
  assert.equal(r.code, 0);
  assert.match(r.out, /::notice::.*swarmrun\.dev/);
  assert.doesNotMatch(r.log, /purge_cache/);
});

test("a pending zone logs a notice and exits 0 without purging", () => {
  const r = run({ zones: zone("pending") });
  assert.equal(r.code, 0);
  assert.match(r.out, /::notice::.*pending/);
  assert.doesNotMatch(r.log, /purge_cache/);
});

test("an active zone is purged completely and the job passes", () => {
  const r = run({ zones: zone("active") });
  assert.equal(r.code, 0);
  assert.match(r.log, /zones\?name=swarmrun\.dev/);
  assert.match(r.log, /zones\/zone123\/purge_cache/);
  assert.match(r.log, /"purge_everything":\s*true/);
});

test("an active zone whose purge reports success false fails the job", () => {
  const r = run({
    zones: zone("active"),
    purge: '{"success":false,"errors":[{"code":1000,"message":"nope"}]}',
  });
  assert.notEqual(r.code, 0);
  assert.match(r.out, /nope/);
});

test("a failed zone lookup fails the job", () => {
  const r = run({ zones: '{"success":false,"errors":[{"code":9109,"message":"bad token"}]}' });
  assert.notEqual(r.code, 0);
  assert.doesNotMatch(r.log, /purge_cache/);
});

test("a non-JSON response fails the job and shows the start of the body", () => {
  const html = `<html><head><title>502 Bad Gateway</title></head><body>${"x".repeat(500)}TAIL-MARKER</body></html>`;
  const r = run({ zones: html });
  assert.notEqual(r.code, 0);
  assert.match(r.out, /502 Bad Gateway/);
  assert.doesNotMatch(r.out, /TAIL-MARKER/, "only the first bytes of the body are printed");
  assert.doesNotMatch(r.out, /parse error/i, "no raw jq errors");
  assert.doesNotMatch(r.log, /purge_cache/);
});

test("a curl failure fails the job", () => {
  const r = run({ zones: "", exit: 7 });
  assert.notEqual(r.code, 0);
});

test("a missing token fails before any request", () => {
  const r = run({ zones: zone("active"), token: "" });
  assert.notEqual(r.code, 0);
  assert.equal(r.log, "");
});

test("the token is never printed or put on a command line", () => {
  for (const r of [run({ zones: zone("active") }), run({ zones: zone("active"), purge: '{"success":false}' })]) {
    assert.ok(!r.out.includes(TOKEN), "token in output");
    assert.ok(!r.log.split("\n").filter((l) => l.startsWith("ARGS:")).join("\n").includes(TOKEN), "token in curl argv");
  }
});
