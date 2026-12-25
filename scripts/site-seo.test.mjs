// SEO checks on the built site. Parses site/dist, never the source: CI's
// `node --test` step runs before site-check.sh builds, and site/dist is
// gitignored, so this file builds it first (the per-page tests are declared
// from the built sitemap).
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";

const ROOT = new URL("..", import.meta.url).pathname;
const DIST = `${ROOT}site/dist`;
const ORIGIN = "https://swarmrun.dev";

execFileSync("sh", [`${ROOT}site/build.sh`], { stdio: "pipe" });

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

const title = (name) => head(name).match(/<title>([^<]*)<\/title>/)?.[1];

test("title names swarmrun", () => {
  assert.match(title("index.html") ?? "", /swarmrun/);
});

// Crawlers ask for /favicon.ico whatever the pages link to.
test("favicon.ico is served from the site root", () => {
  assert.ok(existsSync(`${DIST}/favicon.ico`), "dist/favicon.ico is built");
  const icon = readFileSync(`${DIST}/favicon.ico`);
  assert.deepEqual([...icon.subarray(0, 4)], [0, 0, 1, 0], "starts with the ICO header");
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
  assert.equal(meta(h, "property", "og:image"), `${ORIGIN}/social-preview.png`);
});

test("Twitter tags repeat the title, description and image", () => {
  const h = head("index.html");
  assert.equal(meta(h, "name", "twitter:card"), "summary_large_image");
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
const text = (html) => html.replace(/<wbr>/g, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

// The homepage FAQ as [{ q, a, html }], one per <details>/<summary> pair in #faq.
function faq() {
  const sec = read("index.html").match(/<section id="faq"[\s\S]*?<\/section>/);
  assert.ok(sec, "home page has a #faq section");
  return [...sec[0].matchAll(/<details\b[^>]*>\s*<summary\b[^>]*>([\s\S]*?)<\/summary>([\s\S]*?)<\/details>/g)].map(
    (m) => ({ q: text(m[1]), a: text(m[2]), html: m[2] }),
  );
}

const AGENT_TEAMS = 'href="https://code.claude.com/docs/en/agent-teams"';

// Some answer links to the Claude Code agent-teams docs, in a new tab.
function assertLinksAgentTeams(items) {
  const a = items.map((f) => f.html.match(new RegExp(`<a\\b[^>]*${AGENT_TEAMS}[^>]*>`))).find(Boolean);
  assert.ok(a, "an answer links to https://code.claude.com/docs/en/agent-teams");
  assert.match(a[0], /target="_blank"/);
  assert.match(a[0], /rel="[^"]*noopener/);
}

test("FAQ: every entry has a question and an answer", () => {
  assert.ok(faq().length > 0, "home page has FAQ entries");
  for (const f of faq()) assert.ok(f.q && f.a, `question and answer are not empty: ${JSON.stringify(f.q)}`);
});

test("FAQ: an answer links to the Claude Code agent-teams docs", () => {
  assertLinksAgentTeams(faq());
});

test("FAQ: no FAQPage markup (Google retired FAQ rich results in May 2026)", () => {
  assert.equal(byType("FAQPage"), undefined);
  assert.doesNotMatch(read("index.html"), /itemtype="[^"]*FAQPage/);
});

test("site/definition.txt is the first paragraph of the home page", () => {
  const definition = readFileSync(`${ROOT}site/definition.txt`, "utf8").trim();
  assert.ok(definition.length > 0, "definition.txt is not empty");
  assert.ok(!definition.includes("\n"), "definition.txt is one sentence on one line");
  const body = read("index.html").match(/<body>([\s\S]*)<\/body>/)[1];
  const first = body.match(/<p\b[^>]*>([\s\S]*?)<\/p>/);
  assert.ok(first, "home page has a paragraph");
  assert.equal(text(first[1]), definition);
});

// Every page the sitemap lists, as [{ url, file }].
const SITEMAP = [...read("sitemap.xml").matchAll(/<loc>([^<]+)<\/loc>/g)].map(([, url]) => ({
  url,
  file: url.slice(ORIGIN.length + 1) || "index.html",
}));

const pageText = (html) => text(html.replace(/<(script|style)\b[\s\S]*?<\/\1>/g, ""));
const description = (name) => meta(head(name), "name", "description");
const canonical = (name) => head(name).match(/<link\b[^>]*rel="canonical"[^>]*href="([^"]*)"/)?.[1];
const h1s = (name) => [...read(name).matchAll(/<h1\b[^>]*>([\s\S]*?)<\/h1>/g)].map((m) => text(m[1]));

// The page's visible breadcrumb names and its BreadcrumbList JSON-LD items.
function crumbs(name) {
  const html = read(name);
  const nav = html.match(/<nav class="crumbs"[\s\S]*?<\/nav>/);
  assert.ok(nav, `${name} has a breadcrumb nav`);
  const visible = [...nav[0].matchAll(/<li>([\s\S]*?)<\/li>/g)].map((m) => text(m[1]));
  const ld = [...html.matchAll(/<script type="application\/ld\+json">([\s\S]*?)<\/script>/g)]
    .map((m) => JSON.parse(m[1]))
    .find((v) => v["@type"] === "BreadcrumbList");
  assert.ok(ld, `${name} has a BreadcrumbList`);
  return { visible, items: ld.itemListElement };
}

test("the sitemap lists every indexable page", () => {
  const pages = readdirSync(DIST, { recursive: true })
    .filter((f) => f.endsWith(".html") && meta(head(f), "name", "robots") !== "noindex")
    .sort();
  assert.deepEqual(SITEMAP.map((p) => p.file).sort(), pages);
});

for (const [what, value] of Object.entries({ title, description, canonical })) {
  test(`every sitemap page has its own ${what}`, () => {
    const seen = new Map();
    for (const { file } of SITEMAP) {
      const v = value(file);
      assert.ok(v, `${file} has a ${what}`);
      assert.ok(!seen.has(v), `${file} and ${seen.get(v)} share the ${what}: ${v}`);
      seen.set(v, file);
    }
  });
}

for (const { url, file } of SITEMAP) {
  test(`${file}: canonical, Open Graph and Twitter tags repeat the page`, () => {
    const h = head(file);
    const d = description(file);
    assert.ok(d.length >= 50 && d.length <= 160, `description is 50 to 160 characters: ${d}`);
    assert.equal(canonical(file), url);
    assert.equal(meta(h, "property", "og:url"), url);
    assert.equal(meta(h, "property", "og:title"), title(file));
    assert.equal(meta(h, "property", "og:description"), d);
    assert.equal(meta(h, "property", "og:image"), `${ORIGIN}/social-preview.png`);
    assert.equal(meta(h, "name", "twitter:card"), "summary_large_image");
    assert.equal(meta(h, "name", "twitter:title"), title(file));
    assert.equal(meta(h, "name", "twitter:description"), d);
  });

  test(`${file}: one h1`, () => {
    assert.equal(h1s(file).length, 1);
    assert.ok(h1s(file)[0], "the h1 is not empty");
  });
}

// Guide and reference pages (the doc template, design/pages/doc-template.html).
for (const { url, file } of SITEMAP.filter((p) => p.file !== "index.html")) {
  test(`${file}: the breadcrumb matches the h1 and its JSON-LD`, () => {
    const { visible, items } = crumbs(file);
    assert.deepEqual(visible, ["Home", h1s(file)[0]]);
    assert.deepEqual(items.map((i) => i.name), visible);
    assert.deepEqual(items.map((i) => i.item), [`${ORIGIN}/`, url]);
  });

  test(`${file}: opens with a lead paragraph`, () => {
    const lead = read(file).match(/<p class="lead">([\s\S]*?)<\/p>/);
    assert.ok(lead && text(lead[1]), "has a non-empty <p class=\"lead\">");
  });

  test(`${file}: the header marks itself current if it links itself`, () => {
    const header = read(file).match(/<header\b[\s\S]*?<\/header>/)?.[0];
    assert.ok(header, "has a <header>");
    const links = [...header.matchAll(/<a\b[^>]*>/g)].map((m) => ({
      href: m[0].match(/href="([^"]*)"/)?.[1],
      current: m[0].includes('aria-current="page"'),
    }));
    const self = links.filter((l) => l.href === `/${file}`).map((l) => l.href);
    assert.deepEqual(links.filter((l) => l.current).map((l) => l.href), self);
  });

  test(`${file}: linked from the home page`, () => {
    assert.ok(read("index.html").includes(`href="/${file}"`), "home page links to it");
  });
}

test("changelog.html has every release in site/releases.json", () => {
  const releases = JSON.parse(readFileSync(`${ROOT}site/releases.json`, "utf8"));
  assert.ok(releases.length > 0, "releases.json lists releases");
  const body = pageText(read("changelog.html"));
  for (const r of releases) assert.ok(body.includes(r.tag), `changelog lists ${r.tag}`);
});

// The full FAQ page: each question is an <h3> in the article, followed by its
// answer until the next heading.
function fullFaq() {
  const article = read("faq.html").match(/<article\b[\s\S]*?<\/article>/)?.[0];
  assert.ok(article, "faq.html has an <article>");
  const parts = article.split(/(?=<h[23]\b)/).filter((p) => p.startsWith("<h3"));
  return parts.map((p) => ({
    q: text(p.match(/<h3\b[^>]*>([\s\S]*?)<\/h3>/)[1]),
    a: text(p.replace(/<h3\b[\s\S]*?<\/h3>/, "").replace(/<nav class="pager"[\s\S]*$/, "")),
    html: p,
  }));
}

test("faq.html: repeats the homepage's questions first, then answers more", () => {
  const home = faq().map((f) => f.q);
  const full = fullFaq();
  assert.deepEqual(full.slice(0, home.length).map((f) => f.q), home);
  assert.ok(full.length > home.length, "has more questions than the homepage");
  for (const f of full) assert.ok(f.q && f.a, `question and answer are not empty: ${JSON.stringify(f.q)}`);
});

test("faq.html: an answer links to the Claude Code agent-teams docs", () => {
  assertLinksAgentTeams(fullFaq());
});

test("faq.html: the homepage links the full FAQ", () => {
  assert.ok(read("index.html").includes('href="/faq.html"'));
});

test("faq.html: no FAQPage markup", () => {
  assert.doesNotMatch(read("faq.html"), /FAQPage/);
});

test("site/ tracks no editor or sed backup files", () => {
  const tracked = execFileSync("git", ["-C", ROOT, "ls-files", "site"], { encoding: "utf8" }).split("\n").filter(Boolean);
  const stray = tracked.filter((f) => /(-E|~|\.bak|\.orig|\.swp)$/.test(f));
  assert.deepEqual(stray, []);
});
