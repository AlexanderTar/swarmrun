// Builds site/dist/changelog.html from site/releases.json, so the site build
// stays offline. `node scripts/gen-changelog.mjs --fetch` refreshes
// site/releases.json from GitHub (needs the gh CLI); run it when a release is
// published and commit the result.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

const REPO = "AlexanderTar/swarmrun";
const ROOT = fileURLToPath(new URL("..", import.meta.url));
const MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];

const esc = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
const external = (url, inner) => `<a href="${esc(url)}" target="_blank" rel="noopener noreferrer">${inner}</a>`;

// Inline Markdown: `code`, **bold**, [text](http(s) url) and bare URLs. Anything else is text, escaped.
const INLINE = /`([^`]+)`|\*\*([^*]+)\*\*|\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)|(https?:\/\/[^\s<)]*[^\s<).,;:])/g;
function inline(s) {
  let out = "";
  let last = 0;
  for (const m of s.matchAll(INLINE)) {
    out += esc(s.slice(last, m.index));
    if (m[1] !== undefined) out += `<code${m[1].length > 40 ? ' class="cmd-wrap"' : ""}>${m[1].length > 30 && !m[1].includes(" ") ? esc(m[1]).replaceAll("/", "/<wbr>") : esc(m[1])}</code>`; // over 40 characters wraps at spaces; a path over 30 characters may also break after a slash (<wbr> works inside nowrap, so never at a hyphen); shorter ones stay whole
    else if (m[2] !== undefined) out += `<strong>${inline(m[2])}</strong>`;
    else if (m[3] !== undefined) out += external(m[4], inline(m[3]));
    else out += external(m[5], esc(m[5]));
    last = m.index + m[0].length;
  }
  return out + esc(s.slice(last));
}

// ponytail: the Markdown GitHub release notes here use: ## and ### headings,
// - lists, paragraphs and the inline forms above. Tables, code fences, numbered
// lists and nested lists would need a real Markdown parser.
export function markdownToHtml(md) {
  const out = [];
  let para = [];
  let items = [];
  const flush = () => {
    if (para.length) out.push(`<p>${inline(para.join(" "))}</p>`);
    if (items.length) out.push(`<ul>\n${items.map((i) => `  <li>${inline(i)}</li>`).join("\n")}\n</ul>`);
    para = [];
    items = [];
  };
  for (const line of md.replace(/\r/g, "").split("\n")) {
    const heading = line.match(/^(##|###) +(.+)$/);
    const item = line.match(/^[-*] +(.+)$/);
    if (heading) {
      flush();
      const tag = heading[1] === "##" ? "h3" : "h4";
      out.push(`<${tag}>${inline(heading[2].trim())}</${tag}>`);
    } else if (item) {
      if (para.length) flush();
      items.push(item[1].trim());
    } else if (line.trim() === "") {
      flush();
    } else {
      if (items.length) flush();
      para.push(line.trim());
    }
  }
  flush();
  return out.join("\n");
}

const day = (iso) => iso.slice(0, 10);
const longDate = (iso) => {
  const [y, m, d] = day(iso).split("-").map(Number);
  return `${d} ${MONTHS[m - 1]} ${y}`;
};
const time = (iso) => `<time datetime="${day(iso)}">${longDate(iso)}</time>`;

export function renderChangelog(releases, template) {
  if (!releases.length) throw new Error("gen-changelog: no releases in the releases file");
  for (const marker of ["<!--updated-->", "<!--releases-->"]) {
    if (!template.includes(marker)) throw new Error(`gen-changelog: template has no ${marker}`);
  }
  const sorted = [...releases].sort((a, b) => b.publishedAt.localeCompare(a.publishedAt));
  const body = sorted
    .map((r) => {
      if (!/^https?:\/\//.test(r.url)) throw new Error(`gen-changelog: ${r.tag} has no http(s) url`);
      const id = r.tag.replace(/[^A-Za-z0-9._-]/g, "-");
      return [
        `      <h2 id="${id}">${esc(r.name || r.tag)}</h2>`,
        `      <p class="fine">${time(r.publishedAt)} · ${external(r.url, "Release page on GitHub")}</p>`,
        markdownToHtml(r.body ?? ""),
      ].join("\n");
    })
    .join("\n\n");
  return template.replace("<!--updated-->", () => `Updated ${time(sorted[0].publishedAt)}`).replace("<!--releases-->", () => body);
}

// Published releases only, newest first. `gh` runs the GitHub CLI and returns its stdout.
export function fetchReleases(gh) {
  const list = JSON.parse(gh(["release", "list", "--repo", REPO, "--limit", "100", "--json", "tagName,name,publishedAt,isDraft,isPrerelease"]));
  return list
    .filter((r) => !r.isDraft && !r.isPrerelease)
    .sort((a, b) => b.publishedAt.localeCompare(a.publishedAt))
    .map((r) => {
      const view = JSON.parse(gh(["release", "view", r.tagName, "--repo", REPO, "--json", "body,url"]));
      return { tag: r.tagName, name: r.name, publishedAt: r.publishedAt, url: view.url, body: view.body };
    });
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const { values } = parseArgs({
    options: {
      releases: { type: "string", default: `${ROOT}site/releases.json` },
      template: { type: "string", default: `${ROOT}site/changelog.tmpl` },
      out: { type: "string", default: `${ROOT}site/dist/changelog.html` },
      fetch: { type: "boolean", default: false },
    },
  });
  if (values.fetch) {
    const releases = fetchReleases((args) => execFileSync("gh", args, { encoding: "utf8" }));
    writeFileSync(values.releases, `${JSON.stringify(releases, null, 2)}\n`);
    process.stdout.write(`gen-changelog: wrote ${releases.length} releases to ${values.releases}\n`);
  } else {
    const releases = JSON.parse(readFileSync(values.releases, "utf8"));
    mkdirSync(dirname(values.out), { recursive: true });
    writeFileSync(values.out, renderChangelog(releases, readFileSync(values.template, "utf8")));
  }
}
