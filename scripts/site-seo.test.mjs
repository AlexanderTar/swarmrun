// SEO checks on the built site. Parses site/dist, never the source: CI's
// `node --test` step runs before site-check.sh builds, and site/dist is
// gitignored, so the before() hook builds it.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import test, { before } from "node:test";
import assert from "node:assert/strict";

const ROOT = new URL("..", import.meta.url).pathname;
const DIST = `${ROOT}site/dist`;
const ORIGIN = "https://swarmrun.dev";

before(() => {
  execFileSync("sh", [`${ROOT}site/build.sh`], { stdio: "pipe" });
});

const read = (name) => readFileSync(`${DIST}/${name}`, "utf8");

// The <head> element of a built page.
function head(name) {
  const m = read(name).match(/<head>([\s\S]*?)<\/head>/);
  assert.ok(m, `${name} has a <head>`);
  return m[1];
}

// content of the first <meta> whose `attr` equals `key`.
function meta(h, attr, key) {
  for (const tag of h.match(/<meta\b[^>]*>/g) ?? []) {
    const a = tag.match(new RegExp(`${attr}="${key}"`));
    const c = tag.match(/content="([^"]*)"/);
    if (a && c) return c[1];
  }
  return undefined;
}

test("title names swarmrun", () => {
  const t = head("index.html").match(/<title>([^<]*)<\/title>/);
  assert.equal(t?.[1], "Swarm (swarmrun): run your coding agents as a team");
});

test("canonical link is the apex with a trailing slash", () => {
  const m = head("index.html").match(/<link\b[^>]*rel="canonical"[^>]*>/);
  assert.ok(m, "canonical link present");
  assert.match(m[0], new RegExp(`href="${ORIGIN}/"`));
});

test("Open Graph tags", () => {
  const h = head("index.html");
  assert.equal(meta(h, "property", "og:type"), "website");
  assert.equal(meta(h, "property", "og:site_name"), "Swarm");
  assert.equal(meta(h, "property", "og:url"), `${ORIGIN}/`);
  assert.equal(
    meta(h, "property", "og:title"),
    "Swarm (swarmrun): run your coding agents as a team",
  );
  assert.equal(meta(h, "property", "og:image"), `${ORIGIN}/social-preview.png`);
});

test("Twitter tags repeat the title, description and image", () => {
  const h = head("index.html");
  assert.equal(meta(h, "name", "twitter:card"), "summary_large_image");
  assert.equal(
    meta(h, "name", "twitter:title"),
    "Swarm (swarmrun): run your coding agents as a team",
  );
  assert.equal(meta(h, "name", "twitter:description"), meta(h, "name", "description"));
  assert.equal(meta(h, "name", "twitter:image"), `${ORIGIN}/social-preview.png`);
});

test("the og:image file is built", () => {
  assert.ok(existsSync(`${DIST}/social-preview.png`));
});
