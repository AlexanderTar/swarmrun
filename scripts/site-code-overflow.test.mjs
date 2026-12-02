// Rendered checks on the built site, at a 375px-wide window with the browser's default
// text at 16, 24 and 32px (100%, 150%, 200%):
//  - no inline code text runs past the page gutter (1rem, so 16/24/32px);
//  - at 16px a short chip (up to 40 characters) stays on one line, so names like
//    xdg-terminal-exec don't split at their hyphen.
// The default size is set as Chromium's own default font size, not an html rule: the site's
// em media queries follow the browser default, which a page style can't change. Not isMobile:
// mobile emulation pins em in media queries to 16px. Playwright comes from web/node_modules
// (see site-taps.test.mjs).
import { execFileSync } from "node:child_process";
import { mkdtempSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { createRequire } from "node:module";
import test, { before, after } from "node:test";
import assert from "node:assert/strict";

const ROOT = new URL("..", import.meta.url).pathname;
const { chromium } = createRequire(`${ROOT}web/package.json`)("@playwright/test");

// Own build directory: the other site tests build in parallel processes.
const DIST = mkdtempSync(`${tmpdir()}/swarm-site-code-overflow-`);
const WIDTH = 375;

let server;
let origin;
let pages = [];

before(async () => {
  execFileSync("sh", [`${ROOT}site/build.sh`], { stdio: "pipe", env: { ...process.env, DIST } });
  const html = (dir) => readdirSync(`${DIST}/${dir}`).filter((f) => f.endsWith(".html") && f !== "404.html").map((f) => `${dir}${f}`);
  pages = [...html(""), ...html("guides/")];
  const { createServer } = await import("node:http");
  const { readFile } = await import("node:fs/promises");
  server = createServer(async (req, res) => {
    const path = new URL(req.url, "http://x").pathname;
    try {
      res.setHeader("content-type", path.endsWith(".css") ? "text/css" : path.endsWith(".woff2") ? "font/woff2" : "text/html");
      res.end(await readFile(`${DIST}${path === "/" ? "/index.html" : path}`));
    } catch {
      res.statusCode = 404;
      res.end();
    }
  }).listen(0, "127.0.0.1");
  await new Promise((r) => server.once("listening", r));
  origin = `http://127.0.0.1:${server.address().port}`;
});

after(async () => {
  server?.close();
  rmSync(DIST, { recursive: true, force: true });
});

// Every inline code chip (outside a pre or a .table)
// with the right edge of its text and how many lines it spans.
async function measure(page) {
  return page.$$eval(
    "code",
    (els, width) => {
      // The content edge: the viewport minus the page container's own gutter (1rem).
      const edge = width - parseFloat(getComputedStyle(document.querySelector(".wrap")).paddingRight);
      // Code in a pre or a .table scrolls sideways on its own: reachable, not clipped.
      return els
        .filter((e) => !e.closest("pre, .table"))
        .map((e) => {
          const range = document.createRange();
          range.selectNodeContents(e);
          const rects = [...range.getClientRects()];
          const right = Math.max(...rects.map((r) => r.right));
          const lines = new Set(rects.map((r) => Math.round(r.top))).size;
          return { text: e.textContent, right: Math.round(right * 10) / 10, edge, lines };
        });
    },
    WIDTH,
  );
}

for (const fontPx of [16, 24, 32]) {
  test(`inline code stays inside the page gutter at ${WIDTH}px wide with ${fontPx}px default text${fontPx === 16 ? ", and short chips stay on one line" : ""}`, async () => {
    const browser = await chromium.launch({ args: [`--blink-settings=defaultFontSize=${fontPx},defaultFixedFontSize=${fontPx}`] });
    const ctx = await browser.newContext({ viewport: { width: WIDTH, height: 800 } });
    const past = [];
    const split = [];
    let chips = 0;
    for (const file of pages) {
      const page = await ctx.newPage();
      await page.goto(`${origin}/${file}`);
      const rootPx = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).fontSize));
      assert.equal(rootPx, fontPx, "the browser default text size took effect");
      const found = await measure(page);
      chips += found.length;
      for (const c of found) {
        if (c.right > c.edge + 0.5) past.push(`${file}: "${c.text.slice(0, 50)}" ends at ${c.right}px, edge ${c.edge}px`);
        if (fontPx === 16 && c.text.length <= 40 && c.lines > 1) split.push(`${file}: "${c.text}" spans ${c.lines} lines`);
      }
      await page.close();
    }
    await browser.close();
    assert.ok(chips > 20, `found the inline code chips (got ${chips})`);
    assert.deepEqual(past, [], "inline code past the content edge");
    assert.deepEqual(split, [], "short inline code split over lines at default text");
  });
}
