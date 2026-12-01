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

// Every JSON-LD block in the built home page, parsed.
function jsonLd() {
  const blocks = [
    ...read("index.html").matchAll(
      /<script type="application\/ld\+json">([\s\S]*?)<\/script>/g,
    ),
  ];
  return blocks.flatMap((b) => {
    const v = JSON.parse(b[1]);
    return v["@graph"] ?? [v];
  });
}

const byType = (type) => jsonLd().find((n) => n["@type"] === type);

test("SoftwareApplication JSON-LD", () => {
  const app = byType("SoftwareApplication");
  assert.ok(app, "SoftwareApplication block present");
  assert.equal(app["@context"] ?? "https://schema.org", "https://schema.org");
  assert.equal(app.name, "Swarm");
  assert.equal(app.alternateName, "swarmrun");
  assert.equal(app.url, `${ORIGIN}/`);
  assert.equal(app.applicationCategory, "DeveloperApplication");
  assert.equal(app.operatingSystem, "macOS, Linux");
  assert.equal(app.license, "https://www.apache.org/licenses/LICENSE-2.0");
  assert.equal(app.offers?.["@type"], "Offer");
  assert.equal(app.offers.price, "0");
  assert.equal(app.offers.priceCurrency, "USD");
});

test("SoftwareSourceCode JSON-LD", () => {
  const src = byType("SoftwareSourceCode");
  assert.ok(src, "SoftwareSourceCode block present");
  assert.equal(src.name, "Swarm");
  assert.equal(src.alternateName, "swarmrun");
  assert.equal(src.codeRepository, "https://github.com/AlexanderTar/swarmrun");
  assert.equal(src.programmingLanguage, "Go");
  assert.equal(src.license, "https://www.apache.org/licenses/LICENSE-2.0");
});

test("JSON-LD carries no version (a shallow CI checkout has no tags)", () => {
  for (const node of jsonLd()) {
    assert.equal(node.softwareVersion, undefined);
    assert.equal(node.version, undefined);
  }
});

test("robots.txt allows crawling and points at the sitemap", () => {
  const robots = read("robots.txt");
  assert.match(robots, /^User-agent: \*$/m);
  assert.doesNotMatch(robots, /^Disallow:\s*\/\s*$/m);
  assert.match(robots, new RegExp(`^Sitemap: ${ORIGIN}/sitemap\\.xml$`, "m"));
});

test("every sitemap URL maps to a built file", () => {
  const xml = read("sitemap.xml");
  const urls = [...xml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]);
  assert.ok(urls.length > 0, "sitemap lists at least the home page");
  assert.ok(urls.includes(`${ORIGIN}/`), "home page listed");
  for (const url of urls) {
    assert.ok(url.startsWith(`${ORIGIN}/`), `${url} is on the site origin`);
    const path = url.slice(ORIGIN.length + 1) || "index.html";
    const file = path.endsWith("/") ? `${path}index.html` : path;
    assert.ok(existsSync(`${DIST}/${file}`), `${url} maps to dist/${file}`);
  }
  assert.ok(!urls.some((u) => u.includes("404")), "the 404 page is not listed");
});

test("llms.txt summarises the site and links to the home page and repo", () => {
  const txt = read("llms.txt");
  assert.match(txt, /^# Swarm \(swarmrun\)$/m);
  assert.match(txt, /^> .+/m, "blockquote summary");
  assert.ok(txt.includes(`${ORIGIN}/`));
  assert.ok(txt.includes("https://github.com/AlexanderTar/swarmrun"));
});

// The attributes of the first <link> tag with the given rel and href.
function hasLink(h, rel, href) {
  return (h.match(/<link\b[^>]*>/g) ?? []).some(
    (tag) => new RegExp(`rel="${rel}"`).test(tag) && new RegExp(`href="${href}"`).test(tag),
  );
}

test("404.html is noindex, links home and uses the design tokens", () => {
  const h = head("404.html");
  assert.equal(meta(h, "name", "robots"), "noindex");
  assert.match(h, /<title>[^<]*swarmrun[^<]*<\/title>/i);
  assert.ok(hasLink(h, "stylesheet", "/tokens\\.css"), "links /tokens.css");
  assert.ok(hasLink(h, "stylesheet", "/styles\\.css"), "links /styles.css");
  assert.doesNotMatch(h, /rel="canonical"/);
  const body = read("404.html");
  assert.match(body, /<a [^>]*href="\/"/);
});

test("404.html has a working skip link, a GitHub link in the header and the licence footer", () => {
  const body = read("404.html");
  const skip = body.match(/<a\b[^>]*href="#([^"]+)"/);
  assert.ok(skip, "has a skip link");
  assert.ok(body.includes(`id="${skip[1]}"`), `skip target #${skip[1]} exists`);
  const header = body.match(/<header\b[\s\S]*?<\/header>/)?.[0];
  assert.ok(header, "has a <header>");
  assert.ok(header.includes('href="https://github.com/AlexanderTar/swarmrun"'), "header links to the repo");
  const footer = body.match(/<footer\b[\s\S]*?<\/footer>/)?.[0];
  assert.ok(footer, "has a <footer>");
  assert.match(footer, /Apache-2\.0/);
  // A 404 is served at any path, so its assets must be absolute.
  assert.doesNotMatch(body, /(?:src|href)="(?:assets\/|tokens\.css|styles\.css)/);
});

test("llms.txt puts its links under an H2", () => {
  const txt = read("llms.txt");
  const h2 = txt.search(/^## Links$/m);
  assert.ok(h2 > 0, "has a '## Links' section");
  assert.ok(txt.indexOf("- [", h2) > h2, "link list follows the H2");
  assert.ok(!/^- \[/m.test(txt.slice(0, h2)), "no links before the H2");
});

// Visible text of an HTML fragment.
const text = (html) => html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

// The homepage facts block as { label: text }, read from the built page.
function facts() {
  const block = read("index.html").match(/<dl class="facts">([\s\S]*?)<\/dl>/);
  assert.ok(block, "home page has a <dl class=\"facts\"> block");
  const pairs = [...block[1].matchAll(/<dt>([\s\S]*?)<\/dt>\s*<dd>([\s\S]*?)<\/dd>/g)];
  return Object.fromEntries(pairs.map((m) => [text(m[1]), text(m[2])]));
}

// Every fact comes from a README line (see the commit message for the lines).
const FACTS = {
  "What it is": ["local tool", "plans and delivers software", "team of coding agents", "Mac or Linux desktop"],
  "Who it's for": ["coding agents", "supervise", "agent CLI", "signed in"],
  "The three parts": [
    "daemon", "epics, stories, tasks, bugs and spikes", "tmux",
    "web board", "127.0.0.1:7777", "kanban", "dependency-graph",
    "menu bar app", "macOS only",
  ],
  "Supported agents": ["Claude Code", "Codex", "Antigravity", "Cursor", "Muse", "Grok"],
  "Eight roles": [
    "orchestrator", "coder", "reviewer", "UI reviewer", "designer",
    "researcher", "debugger", "mechanical worker",
  ],
  "Platforms": ["macOS 14 or later", "Linux", "systemd"],
  "Where your data lives": ["~/.swarm", "specs", "plans", "not in your repositories"],
  "Who commits": ["under your name", "no agent attribution"],
  "License": ["Apache License 2.0"],
};

for (const [label, tokens] of Object.entries(FACTS)) {
  test(`facts block: ${label}`, () => {
    const body = facts()[label];
    assert.ok(body, `facts block has a "${label}" entry`);
    for (const t of tokens) assert.ok(body.toLowerCase().includes(t.toLowerCase()), `"${label}" mentions "${t}": ${body}`);
  });
}

test("facts block lists exactly the nine facts, in order", () => {
  assert.deepEqual(Object.keys(facts()), Object.keys(FACTS));
});
