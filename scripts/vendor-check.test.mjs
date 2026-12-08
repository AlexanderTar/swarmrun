// Tests for scripts/vendor-check.sh against fake upstream git repos in temp dirs;
// nothing here touches the network or the real skills/vendor tree.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { createHash } from "node:crypto";
import test from "node:test";
import assert from "node:assert/strict";

const SH = new URL("./vendor-check.sh", import.meta.url).pathname;

function sh(cwd, cmd, ...args) {
  return execFileSync(cmd, args, { cwd, encoding: "utf8" }).trim();
}

function put(dir, rel, body) {
  const p = join(dir, rel);
  mkdirSync(dirname(p), { recursive: true });
  writeFileSync(p, body);
}

const git = (dir, ...args) =>
  sh(dir, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", ...args);

// A fake upstream repo: one commit per call to commit(), HEAD is the latest.
function upstream(files) {
  const dir = mkdtempSync(join(tmpdir(), "vendor-up-"));
  git(dir, "init", "-q", "-b", "main");
  const up = {
    dir,
    commit(more, msg = "change") {
      for (const [rel, body] of Object.entries(more)) put(dir, rel, body);
      git(dir, "add", "-A");
      git(dir, "commit", "-q", "-m", msg);
      return git(dir, "rev-parse", "HEAD");
    },
  };
  up.sha = up.commit(files, "first");
  return up;
}

const SKILL_V1 = "# Demo\nline one\nline two\nline three\n";
const SKILL_V1_PATCHED = "# Demo\nline one\nline two (swarm)\nline three\n";
const PATCH = `diff --git a/SKILL.md b/SKILL.md
--- a/SKILL.md
+++ b/SKILL.md
@@ -1,4 +1,4 @@
 # Demo
 line one
-line two
+line two (swarm)
 line three
`;

function vendoredMd(name, pins, extra = "") {
  return `# Vendored: ${name}\n- Source: test\n${pins.map((p) => `- Pin: ${p}\n`).join("")}- License: MIT\n- Vendored on: 2026-01-01\n- Changes: a patch\n${extra}`;
}

// A repo root holding skills/vendor/demo vendored from the upstream's skills/demo
// at its first commit, with the given patch applied by hand.
function root({ up, body = SKILL_V1_PATCHED, patch = PATCH } = {}) {
  const r = mkdtempSync(join(tmpdir(), "vendor-root-"));
  put(r, "skills/vendor/demo/SKILL.md", body);
  put(r, "skills/vendor/demo/LICENSE", "MIT\n");
  put(r, "skills/vendor/demo/VENDORED.md", vendoredMd("demo", [`git ${up.dir}@${up.sha} skills/demo`]));
  if (patch) put(r, "vendor-patches/demo/0001-swarm.patch", patch);
  return r;
}

function run(r, ...args) {
  const res = spawnSync("bash", [SH, "--root", r, ...args], { encoding: "utf8" });
  return { code: res.status, out: (res.stdout ?? "") + (res.stderr ?? "") };
}

const DEMO = { "skills/demo/SKILL.md": SKILL_V1, "skills/demo/LICENSE": "MIT\n" };

test("--verify passes when the vendored tree is the pinned upstream plus its patches", () => {
  const up = upstream(DEMO);
  const r = run(root({ up }), "--verify");
  assert.equal(r.code, 0, r.out);
});

test("--verify fails on a hand edit that has no patch, and names the skill and file", () => {
  const up = upstream(DEMO);
  const r0 = root({ up, body: SKILL_V1_PATCHED + "a stray hand edit\n" });
  const r = run(r0, "--verify");
  assert.notEqual(r.code, 0, "a hand edit with no patch must fail");
  assert.match(r.out, /demo/);
  assert.match(r.out, /SKILL\.md/);
});

test("--verify fails when a file was added or removed without a patch", () => {
  const up = upstream(DEMO);
  const added = root({ up });
  put(added, "skills/vendor/demo/extra.md", "new\n");
  assert.notEqual(run(added, "--verify").code, 0, "an added file must fail");

  const removed = root({ up });
  execFileSync("rm", [join(removed, "skills/vendor/demo/LICENSE")]);
  assert.notEqual(run(removed, "--verify").code, 0, "a removed file must fail");
});

test("--verify passes for a skill with no patches and ignores VENDORED.md edits", () => {
  const up = upstream(DEMO);
  const r0 = root({ up, body: SKILL_V1, patch: null });
  put(r0, "skills/vendor/demo/VENDORED.md", vendoredMd("demo", [`git ${up.dir}@${up.sha} skills/demo`], "- note: freely editable\n"));
  const r = run(r0, "--verify");
  assert.equal(r.code, 0, r.out);
});

test("--verify assembles a skill from several pins, file pins and a destination path", () => {
  const up = upstream(DEMO);
  const other = upstream({ "command.md": "rules\n" });
  const r0 = root({ up });
  put(
    r0,
    "skills/vendor/demo/VENDORED.md",
    vendoredMd("demo", [`git ${up.dir}@${up.sha} skills/demo`, `git ${other.dir}@${other.sha} command.md references/rules.md`]),
  );
  put(r0, "skills/vendor/demo/references/rules.md", "rules\n");
  const r = run(r0, "--verify");
  assert.equal(r.code, 0, r.out);
});

test("--diff prints the hand edits as a patch that makes --verify pass", () => {
  const up = upstream(DEMO);
  const r0 = root({ up, body: SKILL_V1_PATCHED, patch: null });
  assert.notEqual(run(r0, "--verify").code, 0, "the edit has no patch yet");
  const d = run(r0, "--diff", "demo");
  assert.equal(d.code, 0, d.out);
  put(r0, "vendor-patches/demo/0001-edit.patch", d.out);
  const r = run(r0, "--verify");
  assert.equal(r.code, 0, r.out);
});

test("--verify checks only the skills named", () => {
  const up = upstream(DEMO);
  const r0 = root({ up, body: SKILL_V1_PATCHED + "oops\n" });
  put(r0, "skills/vendor/other/SKILL.md", SKILL_V1);
  put(r0, "skills/vendor/other/LICENSE", "MIT\n");
  put(r0, "skills/vendor/other/VENDORED.md", vendoredMd("other", [`git ${up.dir}@${up.sha} skills/demo`]));
  assert.equal(run(r0, "--verify", "other").code, 0, "other matches its pin");
  assert.notEqual(run(r0, "--verify", "demo").code, 0);
  const both = run(r0, "--verify");
  assert.notEqual(both.code, 0);
  assert.match(both.out, /demo/);
});

// A fake PyPI: <dir>/pypi/<pkg>/json is the latest release, <dir>/pypi/<pkg>/<version>/json one
// release; each lists a wheel by file:// URL, as the real JSON API lists https URLs.
function fakePypi(pkg) {
  const dir = mkdtempSync(join(tmpdir(), "vendor-pypi-"));
  return {
    dir,
    env: { VENDOR_PYPI_URL: `file://${dir}` },
    release(version, files) {
      const src = mkdtempSync(join(tmpdir(), "vendor-wheel-"));
      for (const [rel, body] of Object.entries(files)) put(src, rel, body);
      const whl = join(dir, `${pkg}-${version}-py3-none-any.whl`);
      execFileSync("zip", ["-q", "-r", whl, "."], { cwd: src });
      const sha = createHash("sha256").update(readFileSync(whl)).digest("hex");
      const json = JSON.stringify({
        info: { version },
        urls: [{ packagetype: "bdist_wheel", url: `file://${whl}`, digests: { sha256: sha } }],
      });
      put(dir, `pypi/${pkg}/${version}/json`, json);
      put(dir, `pypi/${pkg}/json`, json);
      return sha;
    },
  };
}

const WHEEL_V1 = {
  "demopkg/skill-agents.md": "# wheel skill\n",
  "demopkg/refs/a.md": "a\n",
  "demopkg-1.0.0.dist-info/licenses/LICENSE": "Apache\n",
};

function wheelRoot(sha, version = "1.0.0") {
  const r = mkdtempSync(join(tmpdir(), "vendor-root-"));
  put(r, "skills/vendor/wheely/SKILL.md", "# wheel skill\n");
  put(r, "skills/vendor/wheely/references/a.md", "a\n");
  put(r, "skills/vendor/wheely/LICENSE", "Apache\n");
  put(
    r,
    "skills/vendor/wheely/VENDORED.md",
    vendoredMd("wheely", [
      `pypi demopkg@${version} ${sha} demopkg/skill-agents.md SKILL.md`,
      `pypi demopkg@${version} ${sha} demopkg/refs references`,
      `pypi demopkg@${version} ${sha} demopkg-{version}.dist-info/licenses/LICENSE LICENSE`,
    ]),
  );
  return r;
}

function runEnv(r, env, ...args) {
  const res = spawnSync("bash", [SH, "--root", r, ...args], { encoding: "utf8", env: { ...process.env, ...env } });
  return { code: res.status, out: (res.stdout ?? "") + (res.stderr ?? "") };
}

test("--verify rebuilds a skill from a PyPI wheel pin, mapping files and a {version} path", () => {
  const pypi = fakePypi("demopkg");
  const sha = pypi.release("1.0.0", WHEEL_V1);
  const r = runEnv(wheelRoot(sha), pypi.env, "--verify");
  assert.equal(r.code, 0, r.out);
});

test("--verify refuses a wheel whose sha256 is not the pinned one", () => {
  const pypi = fakePypi("demopkg");
  pypi.release("1.0.0", WHEEL_V1);
  const r = runEnv(wheelRoot("0".repeat(64)), pypi.env, "--verify");
  assert.notEqual(r.code, 0, "a wheel that does not match its pinned hash must fail");
  assert.match(r.out, /sha256/);
});
