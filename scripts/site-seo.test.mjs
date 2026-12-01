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

// The homepage FAQ as [{ q, a, html }], one per <details>/<summary> pair in #faq.
function faq() {
  const sec = read("index.html").match(/<section id="faq"[\s\S]*?<\/section>/);
  assert.ok(sec, "home page has a #faq section");
  return [...sec[0].matchAll(/<details\b[^>]*>\s*<summary\b[^>]*>([\s\S]*?)<\/summary>([\s\S]*?)<\/details>/g)].map(
    (m) => ({ q: text(m[1]), a: text(m[2]), html: m[2] }),
  );
}

// Questions and the facts each answer must carry. README lines and the
// agent-teams docs (read 2026-12-01) are cited in the commit message.
const FAQ = [
  ["Is this Claude Code's agent teams or swarm mode?", [
    "No", "Claude Code", "agent teams", "team lead", "experimental", "separate", "board", "tmux",
  ]],
  ["Which coding agents does Swarm work with?", ["Claude Code", "Codex", "Antigravity", "Cursor", "Muse", "Grok"]],
  ["Which systems does Swarm run on?", ["macOS 14", "Linux", "systemd", "menu bar"]],
  ["Where does Swarm keep its data?", ["~/.swarm", "swarm.db", "specs", "plans", "not in your repositories"]],
  ["Whose name goes on the commits?", ["your name", "signature", "no agent attribution"]],
];

test("FAQ: the questions appear, in order, as details/summary pairs", () => {
  assert.deepEqual(faq().map((f) => f.q), FAQ.map(([q]) => q));
});

for (const [q, tokens] of FAQ) {
  test(`FAQ answer: ${q}`, () => {
    const item = faq().find((f) => f.q === q);
    assert.ok(item, `FAQ has "${q}"`);
    for (const t of tokens) assert.ok(item.a.toLowerCase().includes(t.toLowerCase()), `answer mentions "${t}": ${item.a}`);
  });
}

test("FAQ: the agent-teams answer links to the Claude Code agent-teams docs", () => {
  const item = faq().find((f) => f.q.startsWith("Is this Claude Code's agent teams"));
  assert.ok(item, "agent-teams question present");
  const a = item.html.match(/<a\b[^>]*href="https:\/\/code\.claude\.com\/docs\/en\/agent-teams"[^>]*>/);
  assert.ok(a, "links to https://code.claude.com/docs/en/agent-teams");
  assert.match(a[0], /target="_blank"/);
  assert.match(a[0], /rel="[^"]*noopener/);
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

// Guide and reference pages (the doc template, design/pages/doc-template.html).
// Each entry is one built page: its target question is answered in the lead
// paragraph, and `facts` are the README facts its article must carry (the
// commit message cites the README lines).
const PAGES = [
  {
    file: "guides/run-multiple-claude-code-agents.html",
    title: "Run multiple Claude Code agents in parallel · Swarm",
    h1: "Run multiple Claude Code agents in parallel",
    answer: ["Claude Code", "tmux", "board"],
    facts: [
      "detached tmux sessions", "tmux -L swarm", "~/.swarm/tmux.conf", "worktrees", "confirmed repositories",
      "swarm new", "swarm agents", "swarm attach", "swarm pause", "max_concurrent_agents",
    ],
  },
  {
    file: "guides/claude-code-and-codex-together.html",
    title: "Use Claude Code and Codex together: one writes, one reviews · Swarm",
    h1: "Use Claude Code and Codex together: one writes, one reviews",
    answer: ["Claude Code", "Codex", "reviews", "role"],
    facts: [
      "default agent, model and effort", "coder", "reviewer", "UI reviewer",
      "codex login", "swarm settings set roles", "swarm_advise",
    ],
  },
  {
    file: "agents.html",
    title: "Supported coding agents · Swarm",
    h1: "Supported coding agents",
    current: "/agents.html",
    answer: ["Claude Code", "Codex", "Antigravity CLI", "Cursor CLI", "Muse", "Grok Build"],
    facts: [
      "agy", "cursor-agent", "grok", "codex login", "cursor-agent login", "muse login", "grok login",
      "Not signed in", "enabled_agents", "swarm_advise",
    ],
  },
  {
    file: "workflow.html",
    title: "How work flows in Swarm: spec approval, delivery and review · Swarm",
    h1: "How work flows in Swarm",
    current: "/workflow.html",
    answer: ["approve", "spec", "package", "reviews"],
    facts: [
      "spike", "confirm", "approve", "plan lint", "batching warnings", "Start orchestrator", "swarm_workflow start",
      "root integration",
      "~/.swarm/specs", "~/.swarm/plans", "no agent attribution",
    ],
  },
  {
    file: "install.html",
    title: "Install Swarm on macOS and Linux · Swarm",
    h1: "Install Swarm on macOS and Linux",
    current: "/install.html",
    answer: ["macOS", "Linux"],
    facts: [
      "curl -fsSL https://swarmrun.dev/install.sh | sh", "swarm install", "swarm doctor", "macOS 14 or later", "Homebrew",
      "Go 1.27", "tmux 3.6", "Ghostty", "Ollama", "qwen3-embedding:0.6b", "commit signing", "systemd", "Pop!_OS 24.04",
      "make install", "127.0.0.1:7777", "dev.swarm.daemon", "Not signed in",
    ],
  },
  {
    file: "linux.html",
    title: "Run Swarm on Linux: systemd service, terminals and notifications · Swarm",
    h1: "Run Swarm on Linux",
    answer: ["Linux", "systemd", "menu bar"],
    facts: [
      "Pop!_OS 24.04", "Ubuntu", "dev.swarm.daemon.service", "~/.config/systemd/user", "systemctl --user status",
      "KillMode=process", "loginctl enable-linger", "tmux 3.6", "xdg-terminal-exec", "x-terminal-emulator",
      "swarm attach", "notify-send", "wl-copy", "xclip", "xsel", "~/.claude/.credentials.json",
      "swarm settings set", "swarm lan enable", "avahi-daemon", "avahi-utils", "swarm migrate",
    ],
  },
  {
    file: "board.html",
    title: "The Swarm board: kanban, hierarchy and dependency views · Swarm",
    h1: "The Swarm board",
    answer: ["board", "kanban", "approve"],
    facts: [
      "127.0.0.1:7777", "swarm open", "Hierarchy", "Kanban", "swimlanes", "Dependencies", "Needs you",
      "Start orchestrator", "New spike", "swarm attach", "swarm lan enable", "swarm lan status", "daemon.token",
    ],
  },
  {
    file: "faq.html",
    title: "Swarm FAQ: agents, systems, data and commits · Swarm",
    h1: "Frequently asked questions about Swarm",
    answer: ["Swarm", "agents", "Claude Code"],
    facts: ["~/.swarm", "swarm.db", "swarm doctor", "max_concurrent_agents"],
  },
  {
    file: "changelog.html",
    title: "Swarm changelog: what changed in every release · Swarm",
    h1: "Swarm changelog",
    answer: ["Swarm", "release", "GitHub"],
    facts: ["v1.1.0", "v1.0.0", "swarm install", "systemd"],
  },
];

const built = (f) => assert.ok(existsSync(`${DIST}/${f}`), `dist/${f} is built`);
const pageText = (html) => text(html.replace(/<(script|style)\b[\s\S]*?<\/\1>/g, ""));
const words = (s) => s.split(/\s+/).filter(Boolean).length;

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

for (const p of PAGES) {
  const url = `${ORIGIN}/${p.file}`;

  test(`${p.file}: built with title, description, canonical and Open Graph tags`, () => {
    built(p.file);
    const h = head(p.file);
    assert.equal(h.match(/<title>([^<]*)<\/title>/)?.[1], p.title);
    const description = meta(h, "name", "description");
    assert.ok(description && description.length >= 50 && description.length <= 160, `description is 50 to 160 characters: ${description}`);
    assert.equal(h.match(/<link\b[^>]*rel="canonical"[^>]*href="([^"]*)"/)?.[1], url);
    assert.equal(meta(h, "property", "og:url"), url);
    assert.equal(meta(h, "property", "og:title"), p.title);
    assert.equal(meta(h, "property", "og:description"), description);
    assert.equal(meta(h, "property", "og:image"), `${ORIGIN}/social-preview.png`);
    assert.equal(meta(h, "name", "twitter:card"), "summary_large_image");
  });

  test(`${p.file}: one h1, and the breadcrumb matches its JSON-LD`, () => {
    built(p.file);
    const h1s = [...read(p.file).matchAll(/<h1\b[^>]*>([\s\S]*?)<\/h1>/g)].map((m) => text(m[1]));
    assert.deepEqual(h1s, [p.h1]);
    const { visible, items } = crumbs(p.file);
    assert.deepEqual(visible, ["Home", p.h1]);
    assert.deepEqual(items.map((i) => i.name), visible);
    assert.deepEqual(items.map((i) => i.item), [`${ORIGIN}/`, url]);
  });

  test(`${p.file}: opens with an answer paragraph`, () => {
    built(p.file);
    const lead = read(p.file).match(/<p class="lead">([\s\S]*?)<\/p>/);
    assert.ok(lead, "has a <p class=\"lead\">");
    const a = text(lead[1]);
    assert.ok(words(a) >= 20 && words(a) <= 70, `answer is 20 to 70 words, got ${words(a)}: ${a}`);
    for (const t of p.answer) assert.ok(a.includes(t), `answer mentions "${t}": ${a}`);
  });

  test(`${p.file}: the article carries its README facts`, () => {
    built(p.file);
    const article = read(p.file).match(/<article\b[\s\S]*?<\/article>/);
    assert.ok(article, "has an <article>");
    const body = pageText(article[0]);
    for (const t of p.facts) assert.ok(body.includes(t), `article mentions "${t}"`);
  });

  test(`${p.file}: the header marks ${p.current ?? "no page"} as current`, () => {
    built(p.file);
    const header = read(p.file).match(/<header\b[\s\S]*?<\/header>/)?.[0];
    assert.ok(header, "has a <header>");
    const current = [...header.matchAll(/<a\b[^>]*aria-current="page"[^>]*>/g)].map((m) => m[0].match(/href="([^"]*)"/)?.[1]);
    assert.deepEqual(current, p.current ? [p.current] : []);
  });

  test(`${p.file}: listed in the sitemap and linked from the home page`, () => {
    assert.ok(read("sitemap.xml").includes(`<loc>${url}</loc>`), "sitemap lists it");
    assert.ok(read("index.html").includes(`href="/${p.file}"`), "home page links to it");
  });
}

// The full FAQ page: each question is an <h3> in the article, followed by its
// answer until the next heading. The first five are the homepage's five.
const MORE_FAQ = [
  ["What is Swarm (swarmrun)?", ["open-source", "daemon", "tmux", "127.0.0.1:7777", "menu bar"]],
  ["Is Swarm free and open source?", ["Apache License 2.0", "free"]],
  ["How do I install Swarm?", ["curl -fsSL https://swarmrun.dev/install.sh | sh", "swarm doctor", "macOS", "Linux"]],
  ["Does Swarm run on Linux?", ["systemd", "Pop!_OS 24.04", "Ubuntu", "menu bar"]],
  ["Is there a kanban board for my coding agents?", ["kanban", "swimlanes", "hierarchy", "dependency", "127.0.0.1:7777"]],
  ["How do I run several Claude Code agents at once?", ["tmux", "worktrees", "max_concurrent_agents", "swarm agents"]],
  ["Can Claude Code and Codex work together?", ["Claude Code", "Codex", "coder", "reviewer"]],
  ["Do I approve the plan before any code is written?", ["approve", "one section at a time", "Needs you"]],
  ["Which repositories can the agents change?", ["confirm", "worktrees", "confirmed repositories"]],
];
const FULL_FAQ = [...FAQ, ...MORE_FAQ];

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

test("faq.html lists every question, in order, the homepage's five first", () => {
  assert.deepEqual(fullFaq().map((f) => f.q), FULL_FAQ.map(([q]) => q));
});

for (const [q, tokens] of FULL_FAQ) {
  test(`faq.html answer: ${q}`, () => {
    const item = fullFaq().find((f) => f.q === q);
    assert.ok(item, `faq.html has "${q}"`);
    for (const t of tokens) assert.ok(item.a.toLowerCase().includes(t.toLowerCase()), `answer mentions "${t}": ${item.a}`);
  });
}

test("faq.html: the agent-teams answer links to the Claude Code agent-teams docs", () => {
  const item = fullFaq().find((f) => f.q.startsWith("Is this Claude Code's agent teams"));
  assert.ok(item, "agent-teams question present");
  const a = item.html.match(/<a\b[^>]*href="https:\/\/code\.claude\.com\/docs\/en\/agent-teams"[^>]*>/);
  assert.ok(a, "links to https://code.claude.com/docs/en/agent-teams");
  assert.match(a[0], /target="_blank"/);
  assert.match(a[0], /rel="[^"]*noopener/);
});

test("faq.html: the homepage keeps five questions and links the full FAQ", () => {
  assert.equal(faq().length, 5);
  assert.ok(read("index.html").includes('href="/faq.html"'));
});

test("faq.html: no FAQPage markup", () => {
  assert.doesNotMatch(read("faq.html"), /FAQPage/);
});
