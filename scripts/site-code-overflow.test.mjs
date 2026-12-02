// Rendered checks on the built site, at phone widths (320, 360, 375 and 390px) with the
// browser's default text at 16, 17, 24 and 32px (100%, 150%, 200% and a step between):
//  - no inline code text, and no text right after a chip (a closing bracket or comma), runs
//    past the page gutter (1rem, so 16/24/32px);
//  - at 375px and wider with 16px text, a short chip (up to 30 characters) stays on one line,
//    so names like xdg-terminal-exec don't split at their hyphen.
// The default size is set as Chromium's own default font size, not an html rule: the site's
// em media queries follow the browser default, which a page style can't change. Not isMobile:
// it doesn't change how em in a media query resolves, and the viewport option sets the width
// without it. Playwright comes from web/node_modules (see site-taps.test.mjs).
import { readdirSync } from "node:fs";
import { createRequire } from "node:module";
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { buildAndServe } from "./site-test-server.mjs";

const ROOT = new URL("..", import.meta.url).pathname;
const { chromium } = createRequire(`${ROOT}web/package.json`)("@playwright/test");

let site;
let pages = [];

before(async () => {
  site = await buildAndServe("swarm-site-code-overflow");
  const html = (dir) => readdirSync(`${site.dist}/${dir}`).filter((f) => f.endsWith(".html") && f !== "404.html").map((f) => `${dir}${f}`);
  pages = [...html(""), ...html("guides/")];
});

after(() => site?.close());

// Every inline code chip (outside a pre or a .table)
// with the right edge of its text and how many lines it spans.
async function measure(page, width) {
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
          // The text straight after the chip, up to the next space: it must stay on screen too.
          const next = e.nextSibling;
          let after = 0;
          if (next && next.nodeType === Node.TEXT_NODE && next.length > 0) {
            const r = document.createRange();
            r.setStart(next, 0);
            r.setEnd(next, Math.min(next.length, (/^\S+/.exec(next.data) ?? [""])[0].length || 1));
            after = Math.max(0, ...[...r.getClientRects()].map((q) => q.right));
          }
          return { text: e.textContent, right: Math.round(right * 10) / 10, after: Math.round(after * 10) / 10, edge, lines };
        });
    },
    width,
  );
}

for (const width of [320, 360, 375, 390]) {
  for (const fontPx of [16, 17, 24, 32]) {
    const shortStay = fontPx === 16 && width >= 375;
    test(`inline code stays inside the page gutter at ${width}px wide with ${fontPx}px default text${shortStay ? ", and short chips stay on one line" : ""}`, async () => {
      const browser = await chromium.launch({ args: [`--blink-settings=defaultFontSize=${fontPx},defaultFixedFontSize=${fontPx}`] });
      const ctx = await browser.newContext({ viewport: { width, height: 800 } });
      const past = [];
      const split = [];
      let chips = 0;
      for (const file of pages) {
        const page = await ctx.newPage();
        await page.goto(`${site.origin}/${file}`);
        const rootPx = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).fontSize));
        assert.equal(rootPx, fontPx, "the browser default text size took effect");
        const found = await measure(page, width);
        chips += found.length;
        for (const c of found) {
          if (c.right > c.edge + 0.5) past.push(`${file}: "${c.text.slice(0, 50)}" ends at ${c.right}px, edge ${c.edge}px`);
          else if (c.after > c.edge + 0.5) past.push(`${file}: text after "${c.text.slice(0, 50)}" ends at ${c.after}px, edge ${c.edge}px`);
          if (shortStay && c.text.length <= 30 && c.lines > 1) split.push(`${file}: "${c.text}" spans ${c.lines} lines`);
        }
        await page.close();
      }
      await browser.close();
      assert.ok(chips > 20, `found the inline code chips (got ${chips})`);
      assert.deepEqual(past, [], "inline code past the content edge");
      assert.deepEqual(split, [], "short inline code split over lines at default text");
    });
  }
}
