// Rendered tap checks on the built site, in headless Chromium with touch at a
// phone width. Playwright comes from web/node_modules (CI installs it in the
// site job). Parses the built site, never the source, so the before() hook builds it.
import { createRequire } from "node:module";
import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { buildAndServe } from "./site-test-server.mjs";

const ROOT = new URL("..", import.meta.url).pathname;
const { chromium } = createRequire(`${ROOT}web/package.json`)("@playwright/test");

let browser;
let site;
let origin;

before(async () => {
  site = await buildAndServe("swarm-site-taps");
  origin = site.origin;
  browser = await chromium.launch();
});

after(async () => {
  await browser?.close();
  site?.close();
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
// inline code chip: on every line the chip's box reaches 4 to 6px past the text
// on both sides (its own padding), never the page gutter's and never none.
for (const name of ["faq.html", "changelog.html"]) {
  test(`${name}: a wrapped inline command is a plain code chip on every line at 390 wide`, async () => {
    const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    const page = await ctx.newPage();
    await page.goto(`${origin}/${name}`);
    const wrapped = await page.$$eval("code", (els) =>
      els
        .filter((e) => e.getClientRects().length > 1)
        .map((e) => {
          const range = document.createRange();
          range.selectNodeContents(e);
          // One box per line: a <wbr> splits the chip's text into several boxes on the same line.
          const byLine = new Map();
          for (const r of range.getClientRects()) {
            const key = Math.round(r.top);
            const line = byLine.get(key);
            byLine.set(key, line ? { left: Math.min(line.left, r.left), right: Math.max(line.right, r.right) } : { left: r.left, right: r.right });
          }
          const text = [...byLine.values()];
          return {
            text: e.textContent.slice(0, 30),
            lines: [...e.getClientRects()].map((box, i) => ({ left: text[i].left - box.left, right: box.right - text[i].right })),
            textLines: text.length,
          };
        }),
    );
    assert.ok(wrapped.length > 0, `${name} has a command that wraps at 390`);
    for (const w of wrapped) {
      assert.equal(w.lines.length, w.textLines, `${w.text}: one text box per chip line`);
      w.lines.forEach((l, i) => {
        assert.ok(l.left >= 4 && l.left <= 6, `${w.text}: line ${i + 1} has ${l.left}px chip padding on the left`);
        assert.ok(l.right >= 4 && l.right <= 6, `${w.text}: line ${i + 1} has ${l.right}px chip padding on the right`);
      });
    }
    await ctx.close();
  });
}

// A link that is the whole paragraph (a "See how the board works" pointer) is a
// standalone target, not part of a sentence: on a phone it keeps a 44px-tall
// box, and its neighbours' boxes never cover it.
test("every standalone link in a .more paragraph is at least 44px tall at 390 wide and takes its own taps", async () => {
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const page = await ctx.newPage();
  await page.goto(`${origin}/index.html`);
  const solo = await page.$$eval("p.more", (ps) =>
    ps
      .filter((p) => p.children.length === 1 && p.children[0].tagName === "A" && p.textContent.trim() === p.children[0].textContent.trim())
      .map((p) => {
        const a = p.children[0];
        a.scrollIntoView({ block: "center", behavior: "instant" });
        const r = a.getBoundingClientRect();
        const hit = document.elementFromPoint(r.left + 8, r.top + r.height / 2);
        return { text: a.textContent.slice(0, 40), height: r.height, ownTap: hit === a || a.contains(hit) };
      }),
  );
  assert.ok(solo.length >= 4, `found the standalone links (got ${solo.length})`);
  for (const l of solo) {
    assert.ok(l.height >= 44, `${l.text}: ${l.height}px tall, needs 44px`);
    assert.ok(l.ownTap, `${l.text}: a tap on its own box hits it`);
  }
  await ctx.close();
});
