// Rendered check on the built site: at a 375px phone, with the browser's default
// text at 16, 24 and 32px (100%, 150%, 200%), no inline code text runs past the
// page gutter (1rem, so 16/24/32px). Playwright comes from web/node_modules (see site-taps.test.mjs).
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

let browser;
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
  browser = await chromium.launch();
});

after(async () => {
  await browser?.close();
  server?.close();
  rmSync(DIST, { recursive: true, force: true });
});

for (const fontPx of [16, 24, 32]) {
  test(`no inline code runs past the page gutter at ${WIDTH}px wide with ${fontPx}px default text`, async () => {
    const ctx = await browser.newContext({ viewport: { width: WIDTH, height: 800 }, hasTouch: true, isMobile: true });
    const failures = [];
    let chips = 0;
    for (const file of pages) {
      const page = await ctx.newPage();
      await page.goto(`${origin}/${file}`);
      // The reader's default text size: rem-based type scales with the root size.
      await page.addStyleTag({ content: `html { font-size: ${fontPx}px !important; }` });
      const over = await page.$$eval(
        "code",
        (els, width) => {
          // The content edge: the viewport minus the page container's own gutter (1rem).
          const edge = width - parseFloat(getComputedStyle(document.querySelector(".wrap")).paddingRight);
          // Code in a box that scrolls sideways on its own (a pre, a .table) is reachable, not clipped.
          const scrolls = (e) => {
            for (let n = e.parentElement; n && n !== document.body; n = n.parentElement) {
              if (["auto", "scroll"].includes(getComputedStyle(n).overflowX)) return true;
            }
            return false;
          };
          return els
            .filter((e) => !scrolls(e))
            .map((e) => {
              const range = document.createRange();
              range.selectNodeContents(e);
              const right = Math.max(...[...range.getClientRects()].map((r) => r.right));
              return { text: e.textContent.slice(0, 50), right: Math.round(right * 10) / 10, edge, over: right > edge + 0.5 };
            });
        },
        WIDTH,
      );
      chips += over.length;
      for (const o of over.filter((x) => x.over)) failures.push(`${file}: "${o.text}" ends at ${o.right}px, edge ${o.edge}px`);
      await page.close();
    }
    assert.ok(chips > 20, `found the inline code chips (got ${chips})`);
    assert.deepEqual(failures, [], "inline code past the content edge");
    await ctx.close();
  });
}
