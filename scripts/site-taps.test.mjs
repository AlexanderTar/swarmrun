// Rendered tap checks on the built site, in headless Chromium with touch at a
// phone width. Playwright comes from web/node_modules (CI installs it in the
// site job). Parses site/dist, never the source, so the before() hook builds it.
import { execFileSync } from "node:child_process";
import { createRequire } from "node:module";
import test, { before, after } from "node:test";
import assert from "node:assert/strict";

const ROOT = new URL("..", import.meta.url).pathname;
const { chromium } = createRequire(`${ROOT}web/package.json`)("@playwright/test");

let browser;
let server;
let origin;

before(async () => {
  execFileSync("sh", [`${ROOT}site/build.sh`], { stdio: "pipe" });
  const { createServer } = await import("node:http");
  const { readFile } = await import("node:fs/promises");
  server = createServer(async (req, res) => {
    const path = new URL(req.url, "http://x").pathname;
    try {
      res.setHeader("content-type", path.endsWith(".css") ? "text/css" : "text/html");
      res.end(await readFile(`${ROOT}site/dist${path === "/" ? "/index.html" : path}`));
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
});

// Which element a finger lands on at 50% and 75% down each link's glyph box
// (a link broken across lines has one client rect per line; each is probed).
async function probe(page, selector) {
  return page.$$eval(selector, (links) => {
    const out = [];
    for (const a of links) {
      a.scrollIntoView({ block: "center", behavior: "instant" });
      const range = document.createRange();
      range.selectNodeContents(a);
      for (const r of range.getClientRects()) {
        for (const f of [0.5, 0.75]) {
          const x = r.left + r.width / 2;
          const y = r.top + r.height * f;
          const hit = document.elementFromPoint(x, y);
          out.push({ text: a.textContent.slice(0, 40), f, ok: hit === a || a.contains(hit), hit: hit ? `${hit.tagName}:${hit.textContent.slice(0, 30)}` : null });
        }
      }
    }
    return out;
  });
}

test("every link in the homepage install sentence takes the tap on its own text at 390 wide", async () => {
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const page = await ctx.newPage();
  await page.goto(`${origin}/index.html`);
  const results = await probe(page, "#install .more a");
  assert.ok(results.length >= 6, `probed the install sentence's links (got ${results.length} points)`);
  const missed = results.filter((r) => !r.ok);
  assert.deepEqual(missed, [], "a tap on a link's glyph box must open that link");
  await ctx.close();
});

// A command longer than the screen wraps at spaces. It must stay an ordinary
// inline code run: no page-container rules (max-width, auto margins, gutter
// padding), and the chip keeps its padding and background on every line.
for (const name of ["faq.html", "changelog.html"]) {
  test(`${name}: a wrapped inline command is a plain code chip on every line at 390 wide`, async () => {
    const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    const page = await ctx.newPage();
    await page.goto(`${origin}/${name}`);
    const wrapped = await page.$$eval("code", (els) =>
      els
        .filter((e) => e.getClientRects().length > 1)
        .map((e) => {
          const c = getComputedStyle(e);
          return { text: e.textContent.slice(0, 30), maxWidth: c.maxWidth, marginLeft: c.marginLeft, paddingLeft: parseFloat(c.paddingLeft), decoration: c.boxDecorationBreak };
        }),
    );
    assert.ok(wrapped.length > 0, `${name} has a command that wraps at 390`);
    for (const w of wrapped) {
      assert.equal(w.maxWidth, "none", `${w.text}: no container max-width`);
      assert.equal(w.marginLeft, "0px", `${w.text}: no auto margins`);
      assert.ok(w.paddingLeft <= 6, `${w.text}: chip padding, not gutter padding (${w.paddingLeft}px)`);
      assert.equal(w.decoration, "clone", `${w.text}: continuation lines keep the chip's padding`);
    }
    await ctx.close();
  });
}
