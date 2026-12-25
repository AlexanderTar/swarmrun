// Tests for scripts/vendor-check.sh against fake upstream git repos in temp dirs;
// nothing here touches the network or the real skills/vendor tree.
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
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

const TAIL = "line four\nline five\nline six\nline seven\nline eight\nline nine\n";
const SKILL_V1 = `# Demo\nline one\nline two\nline three\n${TAIL}`;
const SKILL_V1_PATCHED = `# Demo\nline one\nline two (swarm)\nline three\n${TAIL}`;
const PATCH = `diff --git a/SKILL.md b/SKILL.md
--- a/SKILL.md
+++ b/SKILL.md
@@ -1,6 +1,6 @@
 # Demo
 line one
-line two
+line two (swarm)
 line three
 line four
 line five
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

// --refresh

const read = (r, rel) => readFileSync(join(r, rel), "utf8");
const pinSha = (r, skill) => read(r, `skills/vendor/${skill}/VENDORED.md`).match(/^- Pin: git \S+@(\S+) /m)[1];

test("--refresh re-vendors a skill whose upstream moved: new files, patches kept, pin and date bumped", () => {
  const up = upstream(DEMO);
  const r0 = root({ up });
  const old = up.sha;
  const sha2 = up.commit({
    "skills/demo/SKILL.md": SKILL_V1.replace("line nine", "line 9"),
    "skills/demo/extra.md": "new upstream file\n",
  });
  const r = run(r0, "--refresh");
  assert.equal(r.code, 0, r.out);
  assert.match(r.out, /^refreshed demo/m);
  assert.equal(read(r0, "skills/vendor/demo/SKILL.md"), SKILL_V1_PATCHED.replace("line nine", "line 9"));
  assert.equal(read(r0, "skills/vendor/demo/extra.md"), "new upstream file\n");
  const md = read(r0, "skills/vendor/demo/VENDORED.md");
  assert.equal(pinSha(r0, "demo"), sha2);
  assert.ok(!md.includes(old), "the old commit is gone from VENDORED.md");
  assert.doesNotMatch(md, /Vendored on: 2026-01-01/);
  assert.match(md, /Vendored on: \d{4}-\d\d-\d\d/);
  assert.equal(run(r0, "--verify").code, 0, "the refreshed tree verifies against its new pin");
});

test("--refresh drops a file upstream removed", () => {
  const up = upstream({ ...DEMO, "skills/demo/old.md": "bye\n" });
  const r0 = root({ up });
  put(r0, "skills/vendor/demo/old.md", "bye\n");
  git(up.dir, "rm", "-q", "skills/demo/old.md");
  up.commit({}, "remove old.md");
  assert.equal(run(r0, "--refresh").code, 0);
  assert.equal(existsSync(join(r0, "skills/vendor/demo/old.md")), false);
});

test("--refresh leaves a skill alone when upstream moved but its path did not change", () => {
  const up = upstream(DEMO);
  const r0 = root({ up });
  const before = read(r0, "skills/vendor/demo/VENDORED.md");
  up.commit({ "elsewhere/README.md": "unrelated\n" });
  const r = run(r0, "--refresh");
  assert.equal(r.code, 0, r.out);
  assert.doesNotMatch(r.out, /^refreshed/m);
  assert.equal(read(r0, "skills/vendor/demo/VENDORED.md"), before);
});

test("--refresh moves only the pin whose source changed", () => {
  const up = upstream(DEMO);
  const other = upstream({ "command.md": "rules\n" });
  const r0 = root({ up });
  put(
    r0,
    "skills/vendor/demo/VENDORED.md",
    vendoredMd("demo", [`git ${up.dir}@${up.sha} skills/demo`, `git ${other.dir}@${other.sha} command.md references/rules.md`]),
  );
  put(r0, "skills/vendor/demo/references/rules.md", "rules\n");
  const sha2 = other.commit({ "command.md": "rules v2\n" });
  assert.equal(run(r0, "--refresh").code, 0);
  const md = read(r0, "skills/vendor/demo/VENDORED.md");
  assert.match(md, new RegExp(`${up.sha} skills/demo`), "the unchanged source keeps its pin");
  assert.match(md, new RegExp(`${sha2} command.md`));
  assert.equal(read(r0, "skills/vendor/demo/references/rules.md"), "rules v2\n");
});

test("--refresh reports a patch that no longer applies, exits non-zero and touches nothing; other skills still refresh", () => {
  const up = upstream(DEMO);
  const fresh = upstream({ "skills/fresh/SKILL.md": "v1\n" });
  const r0 = root({ up });
  put(r0, "skills/vendor/fresh/SKILL.md", "v1\n");
  put(r0, "skills/vendor/fresh/VENDORED.md", vendoredMd("fresh", [`git ${fresh.dir}@${fresh.sha} skills/fresh`]));
  const demoBefore = read(r0, "skills/vendor/demo/SKILL.md");
  const mdBefore = read(r0, "skills/vendor/demo/VENDORED.md");
  up.commit({ "skills/demo/SKILL.md": SKILL_V1.replace("line two", "line TWO rewritten upstream") });
  const sha2 = fresh.commit({ "skills/fresh/SKILL.md": "v2\n" });

  const r = run(r0, "--refresh");
  assert.notEqual(r.code, 0, "a failing patch must fail the run");
  assert.match(r.out, /^patch-failed demo 0001-swarm\.patch/m);
  assert.equal(read(r0, "skills/vendor/demo/SKILL.md"), demoBefore, "the failing skill is left as it was");
  assert.equal(read(r0, "skills/vendor/demo/VENDORED.md"), mdBefore, "and keeps its pin");
  assert.equal(read(r0, "skills/vendor/fresh/SKILL.md"), "v2\n", "a healthy skill refreshes in the same run");
  assert.equal(pinSha(r0, "fresh"), sha2);
});

test("--refresh follows a newer PyPI release and bumps the graphify CLI pin and its docs", () => {
  const pypi = fakePypi("graphifyy");
  const sha1 = pypi.release("0.9.71", {
    "graphify/skill-agents.md": "# graphify 0.9.71\n",
    "graphify/skills/agents/references/a.md": "a\n",
    "graphifyy-0.9.71.dist-info/licenses/LICENSE": "Apache\n",
  });
  const r0 = mkdtempSync(join(tmpdir(), "vendor-root-"));
  put(r0, "skills/vendor/graphify/SKILL.md", "# graphify 0.9.71\n");
  put(r0, "skills/vendor/graphify/references/a.md", "a\n");
  put(r0, "skills/vendor/graphify/LICENSE", "Apache\n");
  put(
    r0,
    "skills/vendor/graphify/VENDORED.md",
    vendoredMd(
      "graphify",
      [
        `pypi graphifyy@0.9.71 ${sha1} graphify/skill-agents.md SKILL.md`,
        `pypi graphifyy@0.9.71 ${sha1} graphify/skills/agents/references references`,
        `pypi graphifyy@0.9.71 ${sha1} graphifyy-{version}.dist-info/licenses/LICENSE LICENSE`,
      ],
    ),
  );
  put(r0, "internal/install/graphify.go", 'package install\n\nconst GraphifyVersion = "0.9.71"\n');
  put(r0, "README.md", "- graphify 0.9.71 is installed through uv\n- version 10.9.71 is something else\n");
  assert.equal(runEnv(r0, pypi.env, "--verify").code, 0);

  const sha2 = pypi.release("0.9.72", {
    "graphify/skill-agents.md": "# graphify 0.9.72\n",
    "graphify/skills/agents/references/a.md": "a2\n",
    "graphifyy-0.9.72.dist-info/licenses/LICENSE": "Apache\n",
  });
  const r = runEnv(r0, pypi.env, "--refresh");
  assert.equal(r.code, 0, r.out);
  assert.match(r.out, /^refreshed graphify/m);
  assert.equal(read(r0, "skills/vendor/graphify/SKILL.md"), "# graphify 0.9.72\n");
  assert.equal(read(r0, "skills/vendor/graphify/references/a.md"), "a2\n");
  const md = read(r0, "skills/vendor/graphify/VENDORED.md");
  assert.match(md, new RegExp(`pypi graphifyy@0.9.72 ${sha2} `));
  assert.ok(!md.includes(sha1) && !md.includes("0.9.71"));
  assert.equal(read(r0, "internal/install/graphify.go"), 'package install\n\nconst GraphifyVersion = "0.9.72"\n');
  assert.equal(read(r0, "README.md"), "- graphify 0.9.72 is installed through uv\n- version 10.9.71 is something else\n");
  assert.equal(runEnv(r0, pypi.env, "--verify").code, 0, "the refreshed tree verifies against its new pin");
});

test("an Exclude line keeps an upstream directory out of the skill, through verify and refresh alike", () => {
  const up = upstream({ ...DEMO, "skills/demo/tests/t.py": "assert 1\n" });
  const r0 = root({ up });
  put(
    r0,
    "skills/vendor/demo/VENDORED.md",
    vendoredMd("demo", [`git ${up.dir}@${up.sha} skills/demo`], "- Exclude: tests\n"),
  );
  assert.equal(run(r0, "--verify").code, 0, "the excluded directory is not expected in the vendored tree");

  const sha2 = up.commit({ "skills/demo/tests/t.py": "assert 2\n", "skills/demo/tests/new.py": "x\n", "skills/demo/extra.md": "e\n" });
  const r = run(r0, "--refresh");
  assert.equal(r.code, 0, r.out);
  assert.equal(pinSha(r0, "demo"), sha2);
  assert.equal(existsSync(join(r0, "skills/vendor/demo/tests")), false);
  assert.equal(read(r0, "skills/vendor/demo/extra.md"), "e\n");
  assert.equal(run(r0, "--verify").code, 0);
});
