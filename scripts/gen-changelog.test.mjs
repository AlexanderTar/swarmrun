// gen-changelog builds site/dist/changelog.html from a committed releases JSON,
// so the build stays offline. These tests use fixture releases, never the network.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import assert from "node:assert/strict";
import { fetchReleases, markdownToHtml, renderChangelog } from "./gen-changelog.mjs";

const SCRIPT = new URL("gen-changelog.mjs", import.meta.url).pathname;
const text = (html) => html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

const TEMPLATE = `<main><p class="updated"><!--updated--></p><article><!--releases--></article></main>`;

const FIXTURE = [
  {
    tag: "v1.0.0",
    name: "Swarm v1.0.0",
    publishedAt: "2026-10-19T08:55:50Z",
    url: "https://github.com/AlexanderTar/swarmrun/releases/tag/v1.0.0",
    body: "First release.\n\n## New\n- The `swarm` daemon\n- Board at **127.0.0.1:7777**",
  },
  {
    tag: "v1.1.0",
    name: "Swarm v1.1.0",
    publishedAt: "2026-11-19T13:01:02Z",
    url: "https://github.com/AlexanderTar/swarmrun/releases/tag/v1.1.0",
    body: "Swarm now runs on Linux. See [swarmrun.dev](https://swarmrun.dev).\n\n## Fixed\n- Hooks no longer fail on `<id>` paths\n- Escapes <script>alert(1)</script> text",
  },
];

const headings = (html) => [...html.matchAll(/<h2 id="([^"]+)">([\s\S]*?)<\/h2>/g)].map((m) => [m[1], text(m[2])]);

test("lists releases newest first, whatever order the JSON is in", () => {
  const html = renderChangelog(FIXTURE, TEMPLATE);
  assert.deepEqual(headings(html).map(([id]) => id), ["v1.1.0", "v1.0.0"]);
  assert.deepEqual(headings(html).map(([, t]) => t), ["Swarm v1.1.0", "Swarm v1.0.0"]);
});

test("each release has its date and an external link to its GitHub page", () => {
  const html = renderChangelog(FIXTURE, TEMPLATE);
  assert.match(html, /<time datetime="2026-11-19">19 November 2026<\/time>/);
  assert.match(html, /<time datetime="2026-10-19">19 October 2026<\/time>/);
  const link = html.match(/<a\b[^>]*href="https:\/\/github\.com\/AlexanderTar\/swarmrun\/releases\/tag\/v1\.1\.0"[^>]*>/);
  assert.ok(link, "links to the v1.1.0 release page");
  assert.match(link[0], /target="_blank"/);
  assert.match(link[0], /rel="noopener noreferrer"/);
});

test("the updated line shows the latest release date", () => {
  const html = renderChangelog(FIXTURE, TEMPLATE);
  assert.match(html, /<p class="updated">Updated <time datetime="2026-11-19">19 November 2026<\/time><\/p>/);
});

test("release notes become headings, lists, code, bold and external links", () => {
  const html = renderChangelog(FIXTURE, TEMPLATE);
  assert.match(html, /<h3>New<\/h3>\s*<ul>\s*<li>The <code>swarm<\/code> daemon<\/li>\s*<li>Board at <strong>127\.0\.0\.1:7777<\/strong><\/li>\s*<\/ul>/);
  assert.match(html, /<p>Swarm now runs on Linux\. See <a href="https:\/\/swarmrun\.dev" target="_blank" rel="noopener noreferrer">swarmrun\.dev<\/a>\.<\/p>/);
});

test("markup in a release body is escaped, never passed through", () => {
  const html = renderChangelog(FIXTURE, TEMPLATE);
  assert.doesNotMatch(html, /<script>/);
  assert.ok(html.includes("&lt;script&gt;alert(1)&lt;/script&gt;"));
  assert.ok(html.includes("<code>&lt;id&gt;</code>"));
});

test("a release link that is not http(s) is left as text", () => {
  assert.equal(markdownToHtml("[x](javascript:alert(1))"), "<p>[x](javascript:alert(1))</p>");
});

test("no releases is an error, so a bad releases file fails the build", () => {
  assert.throws(() => renderChangelog([], TEMPLATE), /no releases/i);
});

test("the command line writes the page from a releases file and a template", () => {
  const dir = mkdtempSync(join(tmpdir(), "gen-changelog-"));
  writeFileSync(join(dir, "releases.json"), JSON.stringify(FIXTURE));
  writeFileSync(join(dir, "page.tmpl"), TEMPLATE);
  execFileSync("node", [SCRIPT, "--releases", join(dir, "releases.json"), "--template", join(dir, "page.tmpl"), "--out", join(dir, "out.html")]);
  assert.deepEqual(headings(readFileSync(join(dir, "out.html"), "utf8")).map(([id]) => id), ["v1.1.0", "v1.0.0"]);
});

test("fetchReleases keeps published releases, newest first, with their notes", () => {
  const calls = [];
  const gh = (args) => {
    calls.push(args.join(" "));
    if (args[1] === "list") {
      return JSON.stringify([
        { tagName: "v1.0.0", name: "Swarm v1.0.0", publishedAt: "2026-10-19T08:55:50Z", isDraft: false, isPrerelease: false },
        { tagName: "v1.2.0-rc1", name: "rc", publishedAt: "2026-12-01T00:00:00Z", isDraft: false, isPrerelease: true },
        { tagName: "v1.1.0", name: "Swarm v1.1.0", publishedAt: "2026-11-19T13:01:02Z", isDraft: false, isPrerelease: false },
        { tagName: "v1.3.0", name: "draft", publishedAt: "2026-12-02T00:00:00Z", isDraft: true, isPrerelease: false },
      ]);
    }
    const tag = args[2];
    return JSON.stringify({ body: `Notes for ${tag}`, url: `https://github.com/AlexanderTar/swarmrun/releases/tag/${tag}` });
  };
  const releases = fetchReleases(gh);
  assert.deepEqual(releases.map((r) => r.tag), ["v1.1.0", "v1.0.0"]);
  assert.deepEqual(releases[0], {
    tag: "v1.1.0",
    name: "Swarm v1.1.0",
    publishedAt: "2026-11-19T13:01:02Z",
    url: "https://github.com/AlexanderTar/swarmrun/releases/tag/v1.1.0",
    body: "Notes for v1.1.0",
  });
  assert.ok(calls.every((c) => c.includes("--repo AlexanderTar/swarmrun")), "every gh call names the repo");
});

test("a release url that is not http(s) is refused, so a hand-edited file cannot inject a javascript: link", () => {
  const bad = [{ ...FIXTURE[0], url: "javascript:alert(1)" }];
  assert.throws(() => renderChangelog(bad, TEMPLATE), /v1\.0\.0/);
});
