import { expect, type Locator, type Page, type TestInfo, test } from "@playwright/test";
import { noHorizontalOverflow, settled } from "./helpers";

// Desktop-only checks (32px density, mouse drag, side-by-side inbox) skip on the touch projects, which
// cover the same flows through Move to…, the Filters popover and the no-overflow checks below.
const desktopOnly = (testInfo: TestInfo, why: string) =>
  test.skip(testInfo.project.name !== "mock", why);

// Below sm the header has no New orchestrator button; it lives in the New item menu.
// Decided by the viewport, not by isVisible(): isVisible() does not wait, so on a slow runner it ran before the
// header rendered and wrongly took the phone path (no such menu item at tablet and desktop widths).
async function openNewOrchestrator(page: Page) {
  const button = page.getByRole("button", { name: "New orchestrator", exact: true });
  if ((page.viewportSize()?.width ?? 0) >= 640) return button.click();
  await page.getByRole("button", { name: "New item" }).click();
  await page.getByRole("menuitem", { name: "New orchestrator" }).click();
}

test.beforeEach(async ({ request }) => {
  await request.get("/__mock/reset");
});

test("Details and form sheets use their separate narrow breakpoints", async ({ page }) => {
  for (const width of [1000, 800, 600]) {
    await page.setViewportSize({ width, height: 800 });
    await page.goto("/#/hierarchy?item=TASK-102");
    const details = page.getByRole("dialog", { name: "TASK-102" });
    await expect(details).toBeVisible();
    expect(Math.round((await details.boundingBox())?.width ?? 0)).toBe(width);

    await page.goto("/");
    await page.getByRole("button", { name: "New item" }).click();
    await page.getByRole("menuitem", { name: "Task" }).click();
    const form = page.getByRole("dialog", { name: "New item" });
    await expect(form).toBeVisible();
    expect(Math.round((await form.boundingBox())?.width ?? 0)).toBe(width < 640 ? width : 480);
  }
});

for (const width of [375, 390])
  test(`form sheet controls fit a narrow viewport at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/");
    const newItem = await page.getByRole("button", { name: "New item" }).boundingBox();
    expect(newItem && newItem.x + newItem.width).toBeLessThanOrEqual(width);
    await openNewOrchestrator(page);
    const sheet = page.getByRole("dialog", { name: "New orchestrator" });
    await page.screenshot({ animations: "disabled" });
    const model = sheet.getByRole("combobox", { name: "Model", exact: true });
    const modelBox = await model.boundingBox();
    const rescanBox = await sheet.getByRole("button", { name: "Rescan" }).boundingBox();
    expect(modelBox?.width).toBeGreaterThanOrEqual(160);
    expect(rescanBox && rescanBox.x + rescanBox.width).toBeLessThanOrEqual(width);
    // Intent: label above the control, every option inside the sheet.
    const sheetBox = (await sheet.boundingBox())!;
    const label = await sheet.getByText("Intent", { exact: true }).boundingBox();
    const group = sheet.getByRole("radiogroup", { name: "Intent" });
    const groupBox = (await group.boundingBox())!;
    expect(groupBox.y).toBeGreaterThanOrEqual(label!.y + label!.height - 1);
    expect(groupBox.x).toBeLessThanOrEqual(label!.x + 1);
    for (const radio of await group.getByRole("radio").all()) {
      const box = (await radio.boundingBox())!;
      expect(box.x + box.width).toBeLessThanOrEqual(sheetBox.x + sheetBox.width - 8);
    }
    // Agent rows stack label over control too, not just Intent.
    for (const name of ["Agent", "Advisor"]) {
      const lbl = (await sheet
        .locator("label", { hasText: new RegExp(`^${name}$`) })
        .first()
        .boundingBox())!;
      const control = (await sheet.getByRole("combobox", { name, exact: true }).boundingBox())!;
      expect(control.y, `${name} control sits below its label`).toBeGreaterThanOrEqual(
        lbl.y + lbl.height - 1,
      );
    }
    // Footer: helper text on its own line, buttons full width and stacked.
    const cancel = (await sheet
      .getByRole("button", { name: "Cancel", exact: true })
      .boundingBox())!;
    const submit = (await sheet.getByRole("button", { name: /^(Start|Queue)/ }).boundingBox())!;
    expect(cancel.width).toBeGreaterThan(300);
    expect(submit.width).toBeGreaterThan(300);
    // Primary action first, Cancel last in the stack.
    expect(cancel.y).toBeGreaterThanOrEqual(submit.y + submit.height - 1);
  });

test("checkpoint rows stack below sm", async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout (below sm)");
  await page.goto("/#/hierarchy?item=TASK-101");
  const details = page.getByRole("dialog", { name: "TASK-101" });
  await details.getByRole("tab", { name: "Checkpoints" }).click();
  const row = details.getByRole("group").first().getByRole("button").first();
  await expect(row).toBeVisible();
  const [time, summary] = [row.locator("span").nth(0), row.locator("span").last()];
  const t = (await time.boundingBox())!;
  const s = (await summary.boundingBox())!;
  expect(s.y).toBeGreaterThanOrEqual(t.y + t.height - 1);
  // Every part stays inside the bordered group, and the advice title wraps instead of clipping.
  const group = (await details.getByRole("group").first().boundingBox())!;
  for (const box of [t, s, (await row.locator("span").nth(2).boundingBox())!])
    expect(box.y + box.height).toBeLessThanOrEqual(group.y + group.height);
  for (const advice of await details.getByRole("button", { name: /^Advice/ }).all()) {
    const { scrollWidth, clientWidth } = await advice.evaluate((e) => ({
      scrollWidth: e.scrollWidth,
      clientWidth: e.clientWidth,
    }));
    expect(scrollWidth).toBeLessThanOrEqual(clientWidth);
  }
  await noHorizontalOverflow(page);
});

test("foundation controls keep dark palette, contrast and density under a light OS", async ({
  page,
}, testInfo) => {
  desktopOnly(testInfo, "32px density is desktop-only");
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  await expect(page.locator("body")).toHaveCSS("background-color", "rgb(11, 11, 14)");
  await expect(page.locator("body")).toHaveCSS("font-family", /^"?Onest Variable"?,/);
  await page.addScriptTag({
    type: "module",
    content: `
      const [React, ReactDOM, button, badge, input, select, tabs] = await Promise.all([
        import('/node_modules/.vite/deps/react.js'),
        import('/node_modules/.vite/deps/react-dom_client.js'),
        import('/src/components/ui/button.tsx'),
        import('/src/components/ui/badge.tsx'),
        import('/src/components/ui/input.tsx'),
        import('/src/components/ui/select.tsx'),
        import('/src/components/ui/tabs.tsx'),
      ]);
      const e = React.createElement ?? React.default.createElement;
      const createRoot = ReactDOM.createRoot ?? ReactDOM.default.createRoot;
      const host = document.createElement('div');
      host.id = 'foundation-fixture';
      document.body.append(host);
      createRoot(host).render(e(React.Fragment ?? React.default.Fragment, null,
        e(button.Button, { 'data-testid': 'button-default' }, 'Default'),
        e(button.Button, { 'data-testid': 'button-sm', size: 'sm' }, 'Small'),
        e(button.Button, { 'data-testid': 'button-icon', size: 'icon' }, '+'),
        e(button.Button, { 'data-testid': 'button-destructive', variant: 'destructive' }, 'Delete'),
        e(button.Button, { 'data-testid': 'button-outline', variant: 'outline' }, 'Outline'),
        e(button.Button, { 'data-testid': 'button-link', variant: 'link' }, 'Link'),
        e(badge.Badge, { 'data-testid': 'badge-destructive', variant: 'destructive' }, 'Error'),
        e(input.Input, { 'data-testid': 'input' }),
        e(select.Select, null, e(select.SelectTrigger, { 'data-testid': 'select' }, e(select.SelectValue, { placeholder: 'Choose' }))),
        e(tabs.Tabs, { defaultValue: 'one' }, e(tabs.TabsList, null, e(tabs.TabsTrigger, { value: 'one', 'data-testid': 'tab' }, 'One')))
      ));
    `,
  });
  const fixture = page.locator("#foundation-fixture");
  await expect(fixture.getByTestId("button-default")).toHaveCSS("height", "32px");
  await expect(fixture.getByTestId("button-sm")).toHaveCSS("height", "28px");
  await expect(fixture.getByTestId("button-icon")).toHaveCSS("width", "32px");
  await expect(fixture.getByTestId("input")).toHaveCSS("height", "32px");
  await expect(fixture.getByTestId("select")).toHaveCSS("height", "32px");
  await expect(fixture.getByTestId("button-destructive")).toHaveCSS("color", "rgb(11, 11, 14)");
  await expect(fixture.getByTestId("badge-destructive")).toHaveCSS("color", "rgb(11, 11, 14)");
  await expect(fixture.getByTestId("button-link")).toHaveCSS("color", "rgb(162, 152, 255)");
  await expect(fixture.getByTestId("button-outline")).toHaveCSS(
    "background-color",
    /^oklab\(.* \/ 0\.3\)$/,
  );
  await expect(fixture.getByTestId("input")).toHaveCSS("background-color", /^oklab\(.* \/ 0\.3\)$/);
  await expect(fixture.getByTestId("button-default")).not.toHaveCSS("transition-property", "all");
  await expect(fixture.getByTestId("tab")).not.toHaveCSS("transition-property", "all");
  const lightColors = await fixture
    .locator("[data-testid]")
    .evaluateAll((nodes) =>
      nodes.map((node) => [getComputedStyle(node).color, getComputedStyle(node).backgroundColor]),
    );
  await page.emulateMedia({ colorScheme: "dark" });
  const darkColors = await fixture
    .locator("[data-testid]")
    .evaluateAll((nodes) =>
      nodes.map((node) => [getComputedStyle(node).color, getComputedStyle(node).backgroundColor]),
    );
  expect(darkColors).toEqual(lightColors);
});

test("hierarchy, filters and view switching keep the selection", async ({ page }, testInfo) => {
  test.skip(
    testInfo.project.name === "mobile",
    "Details covers the header on phones; see the Filters popover test",
  );
  await page.goto("/#/hierarchy?item=TASK-102");
  await expect(page.getByRole("treeitem", { name: /^EPIC-12 / })).toBeVisible();
  await expect(page.getByTestId("details-panel")).toContainText("Persist session");
  const kanban = page.getByRole("tab", { name: "Kanban" });
  if ((page.viewportSize()?.width ?? 0) >= 1100) {
    await kanban.click();
    await expect(page).toHaveURL(/#\/kanban\?item=TASK-102$/);
  } else {
    // Below 1100 px the non-modal Details sheet is full width on purpose (Sheet.tsx), so it covers the
    // view tabs: the user closes it first, which also drops the selection. So only the desktop project
    // checks that a view switch keeps the selection; the tablet project checks the covering and the switch.
    const details = page.getByRole("dialog", { name: "TASK-102" });
    await settled(details);
    const covered = await kanban.evaluate((el) => {
      const r = el.getBoundingClientRect();
      return !!document
        .elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)
        ?.closest("[role=dialog]");
    });
    expect(covered, "Details covers the Kanban tab below 1100 px").toBe(true);
    await details.getByRole("button", { name: "Close" }).first().click();
    await kanban.click();
    await expect(page).toHaveURL(/#\/kanban$/);
  }
  await page.getByRole("searchbox", { name: "Search name or key…" }).fill("session");
  await expect(page.getByText("1 matches")).toBeVisible();
});

test("phone filters live in a popover with a count and the match total", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/hierarchy");
  await expect(page.getByRole("combobox", { name: "Type" })).toHaveCount(0);
  await page.getByRole("searchbox", { name: "Search name or key…" }).fill("session");
  await page.getByRole("button", { name: "Filters" }).click();
  await page.getByRole("combobox", { name: "Type" }).click();
  await page.getByRole("option", { name: "Tasks" }).click();
  await expect(page).toHaveURL(/type=task/);
  await expect(page.getByText(/\d+ matches/)).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "Filters, 2 active" })).toBeVisible();
});

async function drag(page: import("@playwright/test").Page, from: string, to: string) {
  const a = await page.getByTestId(from).boundingBox();
  const b = await page.getByTestId(to).boundingBox();
  if (!a || !b) throw new Error("missing boxes");
  await page.mouse.move(a.x + 30, a.y + 12);
  await page.mouse.down();
  await page.mouse.move(a.x + 45, a.y + 20, { steps: 4 });
  await page.mouse.move(b.x + 60, b.y + 40, { steps: 12 });
  return async () => page.mouse.up();
}

test("dragging an allowed card shows Updating… and settles", async ({ page }, testInfo) => {
  desktopOnly(testInfo, "mouse drag; touch uses Move to…");
  await page.goto("/#/kanban");
  const drop = await drag(page, "card-TASK-103", "cell-EPIC-12-blocked");
  await drop();
  await expect(page.getByTestId("cell-EPIC-12-blocked").getByTestId("card-TASK-103")).toBeVisible();
  await expect(page.getByTestId("card-TASK-103")).not.toContainText("Updating…");
  await expect(page.getByText("Moved TASK-103 to Blocked")).toBeVisible();
});

test("dragging to a refused column shows the lock, returns the card and toasts", async ({
  page,
}, testInfo) => {
  desktopOnly(testInfo, "mouse drag; touch uses Move to…");
  await page.goto("/#/kanban");
  const drop = await drag(page, "card-TASK-101", "cell-EPIC-12-ready");
  await expect(page.getByTestId("cell-EPIC-12-ready")).toContainText(
    "Couldn't update status. The item remains In progress.",
  );
  await drop();
  await expect(
    page.getByText("Couldn't update status. The item remains In progress.").last(),
  ).toBeVisible();
  await expect(
    page.getByTestId("cell-EPIC-12-in_progress").getByTestId("card-TASK-101"),
  ).toBeVisible();
});

test("kanban snaps 85vw columns, names collapsed headers and Move to… is 44px on phones", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout (below sm)");
  await page.goto("/#/kanban");
  const ready = page.getByTestId("col-ready");
  await expect(ready).toBeVisible();
  const viewport = page.viewportSize()!.width;
  const box = await ready.boundingBox();
  expect(Math.round(box!.width)).toBe(Math.round(viewport * 0.85));
  await expect(ready.locator("xpath=../../..")).toHaveCSS("scroll-snap-type", /x mandatory/);
  const done = page.getByTestId("col-done");
  await done.scrollIntoViewIfNeeded();
  await expect(done.getByText(/^Done · \d+$/)).toBeVisible();
  const more = page.getByTestId("card-TASK-103").getByRole("button", { name: "Move to… TASK-103" });
  await more.scrollIntoViewIfNeeded();
  const moreBox = await more.boundingBox();
  expect(moreBox!.width).toBeGreaterThanOrEqual(44);
  expect(moreBox!.height).toBeGreaterThanOrEqual(44);
  await more.click();
  await page.getByRole("menuitem", { name: "Blocked", exact: true }).click();
  await expect(page.getByTestId("cell-EPIC-12-blocked").getByTestId("card-TASK-103")).toBeVisible();
  await noHorizontalOverflow(page);
});

test("kanban lane headers wrap inside the screen and collapsed names are not cut on phones", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout (below sm)");
  await page.goto("/#/kanban");
  const viewport = page.viewportSize()!.width;
  const lane = page.getByTestId("lane-EPIC-12").getByRole("button").first();
  await expect(lane).toBeVisible();
  const laneBox = (await lane.boundingBox())!;
  expect(laneBox.width).toBeLessThanOrEqual(viewport);
  expect(await lane.evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
  for (const s of ["draft", "done", "cancelled"]) {
    const col = page.getByTestId(`col-${s}`);
    await col.scrollIntoViewIfNeeded();
    expect(await col.evaluate((e) => e.scrollWidth <= e.clientWidth), s).toBe(true);
    await expect(col).toContainText("·");
  }
  // Collapsed headers read 'DRAFT · 0': one space each side of the dot, in the expanded headers' casing.
  await expect(page.getByTestId("col-draft")).toHaveText(/^DRAFT · \d+$/, { useInnerText: true });
  const card = page.getByTestId("card-TASK-101");
  const cell = (await page.getByTestId("cell-EPIC-12-in_progress").boundingBox())!;
  const cardBox = (await card.boundingBox())!;
  expect(cardBox.width).toBeGreaterThan(cell.width - 28);
});

test("kanban lane header text stays inside its button and every lane header is on screen after load on phones", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout (below sm)");
  await page.goto("/#/kanban");
  await expect(page.getByTestId("lane-EPIC-12")).toBeVisible();
  const lanes = await page.locator('[data-testid^="lane-"]').all();
  for (const l of lanes) {
    const btn = l.getByRole("button").first();
    const fits = await btn.evaluate((b) => {
      const r = b.getBoundingClientRect();
      const kids = [...b.children].map((c) => c.getBoundingClientRect().bottom);
      return { h: r.height, ok: Math.max(...kids) <= r.bottom + 0.5 };
    });
    expect(fits.h).toBeGreaterThanOrEqual(44);
    expect(fits.ok).toBe(true);
  }
  for (const width of [390, 375]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/#/kanban");
    await page.reload();
    await expect(page.getByTestId("lane-EPIC-12")).toBeVisible();
    for (const l of await page.locator('[data-testid^="lane-"]').all()) {
      const box = (await l.getByRole("button").first().boundingBox())!;
      expect(box.x, `${width}`).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width, `${width}`).toBeLessThanOrEqual(width + 0.5);
    }
  }
});

test("kanban lane headers stay on screen at every horizontal scroll offset and after reload below md", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name === "mock", "below md only");
  const onScreen = async (width: number, label: string) => {
    for (const l of await page.locator('[data-testid^="lane-"]').all()) {
      const box = (await l.getByRole("button").first().boundingBox())!;
      expect(box.x, label).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width, label).toBeLessThanOrEqual(width + 0.5);
    }
  };
  for (const width of testInfo.project.name === "tablet" ? [767, 700] : [390, 375]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/#/kanban");
    await expect(page.getByTestId("lane-EPIC-12")).toBeVisible();
    for (const s of ["draft", "ready", "in_progress", "blocked", "done", "cancelled"]) {
      const col = page.getByTestId(`col-${s}`);
      await col.evaluate((e) => e.scrollIntoView({ inline: "start", block: "nearest" }));
      await page.waitForTimeout(300);
      await onScreen(width, `${width} scrolled to ${s}`);
    }
    // One reload per width, from the far-right offset (the most demanding scroll position for the
    // sticky headers), instead of one per column: every reload refetches the board and costs
    // ~1s on emulated mobile, and six identical restore cycles per width pushed the test past its
    // 30s budget without asserting anything the offset checks above don't cover.
    await page.reload();
    await expect(page.getByTestId("lane-EPIC-12")).toBeVisible();
    await page.waitForTimeout(300);
    await onScreen(width, `${width} reloaded`);
  }
});

test("Move to… works from the keyboard", async ({ page }) => {
  await page.goto("/#/kanban");
  // the card itself picks up "Move to… TASK-110" in its own accessible name (dnd-kit gives it
  // role="button", and the nested Move-to button's aria-label bleeds into name-from-content), so
  // scope to the card to get the actual Move-to button.
  await page
    .getByTestId("card-TASK-110")
    .getByRole("button", { name: "Move to… TASK-110" })
    .focus();
  await page.keyboard.press("Enter");
  await page.getByRole("menuitem", { name: /^Cancelled/ }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByTestId("card-TASK-110")).toHaveCount(0);
  // TASK-110 was the last open item in BUG-7: moving it to Cancelled makes the whole lane
  // "finished", which auto-collapses the lane itself (buildLanes' defaultCollapsed) on top of
  // the Cancelled column's own default collapse.
  await page.getByTestId("lane-BUG-7").getByRole("button").click();
  await page.getByTestId("col-cancelled").click();
  await expect(page.getByTestId("cell-BUG-7-cancelled").getByTestId("card-TASK-110")).toBeVisible();
});

test("the inbox shows a question read-only and approves a section", async ({ page }) => {
  await page.goto("/#/inbox?req=req_question");
  await expect(page.getByRole("textbox")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "CRDT" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Open orchestrator terminal" })).toBeVisible();
  // The question no longer resolves from the board, so the approval is opened directly
  // (it used to be auto-selected once the answered question left the list).
  await page.goto("/#/inbox?req=req_section");
  await expect(page.getByText("A local queue of pending messages.")).toBeVisible();
  await page.getByRole("button", { name: "Approve section" }).click();
  await expect(page.getByText("Already resolved.")).toBeVisible();
});

test("phone inbox lists full height, opens a review full-width and Back returns", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout (below md)");
  await page.goto("/#/inbox");
  const list = page.getByRole("list", { name: "Needs you" });
  await expect(list).toBeVisible();
  const view = await page.getByTestId("view").boundingBox();
  const listBox = await list.boundingBox();
  expect(listBox!.height).toBeGreaterThan(300);
  // The row button must grow with its three lines instead of squeezing them to nothing.
  const lines = await list
    .getByRole("button", { name: /Waiting for your input/ })
    .first()
    .locator("span")
    .evaluateAll((els) => els.map((e) => e.getBoundingClientRect().height));
  for (const h of lines) expect(h).toBeGreaterThanOrEqual(16);
  await expect(page.getByRole("button", { name: "← Back" })).toBeHidden();
  await list
    .getByRole("button", { name: /Waiting for your input/ })
    .first()
    .click();
  await expect(page).toHaveURL(/req=/);
  await expect(list).toBeHidden();
  const back = page.getByRole("button", { name: "← Back" });
  await expect(back).toBeVisible();
  const backBox = await back.boundingBox();
  expect(backBox!.height).toBeGreaterThanOrEqual(44);
  const review = await page.getByRole("heading", { level: 2 }).last().boundingBox();
  expect(review!.x + review!.width).toBeLessThanOrEqual(view!.x + view!.width);
  await noHorizontalOverflow(page);
  await back.click();
  await expect(page).not.toHaveURL(/req=/);
  await expect(list).toBeVisible();
});

test("epic review fits and works at 390px", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/inbox?req=req_accept");
  const title = page.getByRole("heading", { name: "Finish epic · EPIC-12 › Authentication" });
  const accept = page.getByRole("button", { name: "Create PR + auto-merge", exact: true });
  const changes = page.getByRole("button", { name: "Request changes" });
  await expect(title).toBeVisible();
  for (const control of [title, accept, changes]) {
    const box = await control.boundingBox();
    expect(box?.width).toBeGreaterThan(0);
    expect(box?.x).toBeGreaterThanOrEqual(0);
    expect(box && box.x + box.width).toBeLessThanOrEqual(390);
  }
  expect((await title.boundingBox())?.width).toBeGreaterThanOrEqual(300);
  await page.screenshot({ path: "test-results/needs-you-mobile.png", animations: "disabled" });
  await changes.focus();
  await expect(changes).toBeFocused();
  await changes.click();
  await expect(page.getByRole("textbox", { name: "Comment", exact: true })).toBeVisible();
  await accept.click();
  await expect(page.getByText("Already resolved.")).toBeVisible();
});

test("desktop inbox keeps its list beside the selected review", async ({ page }, testInfo) => {
  desktopOnly(testInfo, "desktop layout");
  await page.goto("/#/inbox?req=req_accept");
  await page.getByRole("radio", { name: "Approvals" }).click();
  const list = page.getByRole("list", { name: "Needs you" });
  const title = page.getByRole("heading", { name: "Finish epic · EPIC-12 › Authentication" });
  await expect(title).toBeVisible();
  const listBox = await list.boundingBox();
  const titleBox = await title.boundingBox();
  expect(listBox && titleBox && listBox.x + listBox.width).toBeLessThan(titleBox?.x ?? 0);
  // The list pane is not capped to the phone's max-h-48 (192px) on desktop.
  const pane = await list.locator("xpath=..").boundingBox();
  expect(pane!.height).toBeGreaterThan(300);
  await page.screenshot({ path: "test-results/needs-you-desktop.png", animations: "disabled" });
});

test("the dependency graph renders and expands a hop", async ({ page }, testInfo) => {
  desktopOnly(testInfo, "Details covers the graph below 1100px; P8 covers Dependencies on phones");
  await page.goto("/#/dependencies?item=TASK-104");
  await expect(page.getByTestId("node-TASK-98")).toBeVisible();
  await page.getByRole("radio", { name: "Neighbourhood" }).click();
  await expect(page.getByTestId("node-TASK-98")).toHaveCount(0);
  await page.getByRole("combobox", { name: "Hops" }).click();
  await page.getByRole("option", { name: "2" }).click();
  await expect(page.getByTestId("node-TASK-98")).toBeVisible();
});

test("losing the connection shows the banner and disables moves", async ({ page, request }) => {
  await page.goto("/#/kanban");
  // scope to the card, see the note in the keyboard Move-to test above
  const moveTo = page
    .getByTestId("card-TASK-103")
    .getByRole("button", { name: "Move to… TASK-103" });
  await expect(moveTo).toBeEnabled();
  await request.get("/__mock/disconnect");
  await expect(page.getByRole("alert")).toHaveText(
    /Connection lost\. Status changes are unavailable\./,
  );
  await expect(moveTo).toBeDisabled();
  await request.get("/__mock/reconnect");
  await page.getByRole("alert").getByRole("button", { name: "Retry" }).click();
  await expect(page.getByRole("alert")).toHaveCount(0);
});

test("a new spike is created and selected", async ({ page }) => {
  await page.goto("/");
  await openNewOrchestrator(page);
  await page.getByRole("textbox", { name: "Name" }).fill("Offline sync");
  await page.getByRole("radio", { name: "Feature spike" }).click();
  await page.getByRole("button", { name: /orchestrator$/ }).click();
  await expect(page).toHaveURL(/item=SPIKE-\d+/);
});

test("creating an item confirms success", async ({ page }) => {
  await page.goto("/#/hierarchy");
  await page.getByRole("button", { name: "New item" }).click();
  await page.getByRole("menuitem", { name: "Story" }).click();
  const sheet = page.getByRole("dialog", { name: "New item" });
  await sheet.getByRole("combobox", { name: "Parent" }).click();
  await page.getByRole("option", { name: "EPIC-12 \u00b7 Authentication" }).click();
  await sheet.getByRole("textbox", { name: "Title" }).fill("Two-factor login");
  await sheet.getByRole("button", { name: "Create item" }).click();
  await expect(page.getByText(/Created STORY-\d+/)).toBeVisible();
});

test("toast uses the popover surface in the browser", async ({ page }) => {
  await page.goto("/#/hierarchy");
  await page.getByRole("button", { name: "New item" }).click();
  await page.getByRole("menuitem", { name: "Story" }).click();
  const sheet = page.getByRole("dialog", { name: "New item" });
  await sheet.getByRole("combobox", { name: "Parent" }).click();
  await page.getByRole("option", { name: "EPIC-12 \u00b7 Authentication" }).click();
  await sheet.getByRole("textbox", { name: "Title" }).fill("Toast surface check");
  await sheet.getByRole("button", { name: "Create item" }).click();
  const toast = page.locator("[data-sonner-toast]").last();
  await expect(toast).toBeVisible();
  expect(await toast.evaluate((el) => getComputedStyle(el).backgroundColor)).toBe(
    "rgb(23, 23, 29)",
  );
});

test("hierarchy rows fold status under the title and are 44px tall on phones", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout (below sm)");
  await page.goto("/#/hierarchy");
  await expect(page.getByTestId("view")).toBeVisible();
  await expect(page.getByText("WORK ITEM")).toBeHidden();
  const row = page.getByRole("treeitem", { name: /^TASK-102 / });
  const rowBox = await row.boundingBox();
  expect(rowBox!.height).toBeGreaterThanOrEqual(44);
  const key = await row.getByText("TASK-102", { exact: true }).boundingBox();
  const title = await row.locator("span.truncate").boundingBox();
  const status = await row.getByText("Blocked", { exact: true }).boundingBox();
  expect(status!.y).toBeGreaterThanOrEqual(title!.y + title!.height - 2);
  expect(key!.height).toBeLessThan(24);
  // The folded status pill lines up under the type icon, for leaves and for rows with a chevron.
  for (const k of ["TASK-102", "EPIC-12"]) {
    const r = page.getByRole("treeitem", { name: new RegExp(`^${k} `) });
    const icon = (await r
      .getByRole("img", { name: /^(Epic|Story|Task|Bug|Spike|Chore)$/ })
      .first()
      .boundingBox())!;
    const pill = (await r
      .getByText(/^(Blocked|In progress|Ready|Draft|Done|In review)$/)
      .first()
      .boundingBox())!;
    expect(Math.abs(pill.x - icon.x), k).toBeLessThanOrEqual(4);
  }
  // Rows with and without an Add child button reserve the same trailing slots.
  const slots = (k: string) =>
    page
      .getByRole("treeitem", { name: new RegExp(`^${k} `) })
      .locator(":scope > :last-child > *")
      .evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().x)));
  const epicSlots = await slots("EPIC-12");
  expect(epicSlots).toHaveLength(3);
  expect(await slots("TASK-102"), "TASK-102 slots line up with EPIC-12's").toEqual(epicSlots);
  await noHorizontalOverflow(page);
});

test("hierarchy rows are at least 44px tall between sm and md too", async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "touch layout");
  await page.setViewportSize({ width: 700, height: 900 });
  await page.goto("/#/hierarchy");
  await expect(page.getByTestId("view")).toBeVisible();
  const box = (await page.getByRole("treeitem", { name: /^TASK-102 / }).boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
});

test("dependencies opens on the graph, not Details, and the toolbar is one scroll row on phones", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout");
  await page.goto("/#/dependencies");
  const details = page.getByRole("dialog", { name: /^(EPIC|BUG|STORY|TASK)-\d+$/ });
  await expect(page.getByRole("button", { name: "Fit" })).toBeVisible();
  await page.waitForTimeout(600);
  await expect(details).toHaveCount(0);
  expect(page.url()).not.toContain("item=");
  const bar = page.getByRole("button", { name: "Fit" }).locator("xpath=..");
  const box = await bar.boundingBox();
  expect(box!.height).toBeLessThanOrEqual(64);
  expect(await bar.evaluate((el) => el.scrollWidth > el.clientWidth)).toBe(true);
  await noHorizontalOverflow(page);
});

test("Hierarchy icon controls have 32px hit areas within 30px rows", async ({ page }, testInfo) => {
  desktopOnly(testInfo, "32px hit areas are desktop-only");
  await page.goto("/#/hierarchy");
  const row = page.getByRole("treeitem", { name: /^EPIC-12 / });
  const expand = row.getByRole("button", { name: "Collapse EPIC-12" });
  const add = row.getByRole("button", { name: "Add child to EPIC-12" });
  for (const control of [expand, add]) {
    const box = await control.boundingBox();
    expect(box?.width).toBe(32);
    expect(box?.height).toBe(32);
  }
  expect((await row.boundingBox())?.height).toBe(30);
  await expand.focus();
  await expect(expand).toBeFocused();
});

test("narrow windows show a details sheet above the view", async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 800 });
  await page.goto("/#/hierarchy?item=TASK-101");
  await expect(page.getByRole("dialog", { name: "TASK-101" })).toBeVisible();
  await page
    .getByRole("dialog", { name: "TASK-101" })
    .getByRole("button", { name: "Close" })
    .click();
  await expect(page.getByTestId("view")).toBeVisible();
});

test("Progress and PR links fit a narrow Details sheet", async ({ page }) => {
  const label = "TASK-101 · Make the repository chooser work in a narrow mobile Details sheet";
  await page.route("**/api/items/EPIC-12", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.item.status = "in_review";
    body.todos = [{ id: "TASK-101", label, status: "in_progress", item_key: "TASK-101" }];
    body.merges = [
      {
        repo: "agent-swarm",
        kind: "pr",
        url: "https://github.com/o/agent-swarm/pull/412",
        number: 412,
        base: "main",
        head: "swarm/epic-12",
        auto_merge: true,
        state: "open",
        checks: "passing",
      },
      {
        repo: "docs",
        kind: "kept",
        base: "main",
        head: "swarm/epic-12",
        auto_merge: false,
        state: "merged",
        checks: "",
        note: `https://example.com/${"a".repeat(200)}`,
      },
    ];
    await route.fulfill({ response, json: body });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/hierarchy?item=EPIC-12");
  const details = page.getByRole("dialog", { name: "EPIC-12" });
  const task = details.getByRole("button", { name: label });
  const pr = details.getByRole("link", { name: "Open agent-swarm pull request #412" });
  await expect(task).toBeVisible();
  await expect(pr).toBeVisible();
  const sheetBox = await details.boundingBox();
  const taskBox = await task.boundingBox();
  const prBox = await pr.boundingBox();
  expect(taskBox && sheetBox && taskBox.x + taskBox.width).toBeLessThanOrEqual(
    (sheetBox?.x ?? 0) + (sheetBox?.width ?? 0),
  );
  expect(prBox?.width).toBeGreaterThanOrEqual(32);
  expect(prBox?.height).toBeGreaterThanOrEqual(32);
});

test("artifact wraps long text in a bounded scroller and keeps close keyboard focus", async ({
  page,
}) => {
  await page.route("**/api/artifacts/art_epic_spec**", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    const paragraphs = `Paragraph ${"x".repeat(500)}\n\n`.repeat(35);
    body.markdown = `${paragraphs}\n\`\`\`\n${"y".repeat(800)}\n\`\`\`\n\nEND OF ARTIFACT`;
    await route.fulfill({ response, json: body });
  });
  await page.goto("/#/hierarchy?item=EPIC-12");
  const trigger = page.getByRole("button", { name: /Spec · rev 3 · View/i });
  await trigger.click();
  const dialog = page.locator("dialog");
  await expect(dialog).toBeVisible();
  const close = dialog.getByRole("button", { name: "Close" });
  await expect(close).not.toBeFocused();
  expect(await dialog.evaluate((el) => el.getBoundingClientRect().bottom)).toBeLessThanOrEqual(
    page.viewportSize()!.height,
  );
  const scroller = dialog.locator("[data-artifact-content]");
  await expect(scroller).toBeVisible();
  // The scroller is visible while the body still loads; measure only once the last line is in the DOM.
  await expect(dialog.getByText("END OF ARTIFACT")).toBeAttached();
  const dimensions = await scroller.evaluate((el) => ({
    width: el.clientWidth,
    scrollWidth: el.scrollWidth,
    height: el.clientHeight,
    scrollHeight: el.scrollHeight,
  }));
  expect(dimensions.scrollWidth).toBeLessThanOrEqual(dimensions.width);
  expect(dimensions.scrollHeight).toBeGreaterThan(dimensions.height);
  await scroller.evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  await expect(dialog.getByText("END OF ARTIFACT")).toBeInViewport();
  await page.mouse.move(0, 0);
  await expect(scroller).toHaveCSS("scrollbar-width", "thin");
  await expect(scroller).toHaveCSS("scrollbar-color", "rgba(0, 0, 0, 0) rgba(0, 0, 0, 0)");
  await scroller.hover();
  await expect(scroller).toHaveCSS("scrollbar-color", "rgb(38, 38, 47) rgba(0, 0, 0, 0)");
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await scroller.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
  await scroller.evaluate((el) => {
    el.scrollTop = el.scrollHeight;
  });
  await expect(dialog.getByText("END OF ARTIFACT")).toBeInViewport();
  await page.keyboard.press("Tab");
  await expect(close).toBeFocused();
  expect(await close.evaluate((el) => getComputedStyle(el).boxShadow)).not.toBe("none");
  await page.screenshot({ path: "test-results/artifact-scroll.png" });
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(trigger).toBeFocused();
});

test("details close starts neutral and is visibly focused by keyboard", async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 800 });
  await page.goto("/#/hierarchy?item=TASK-101");
  const close = page.getByRole("dialog").getByRole("button", { name: "Close" });
  await expect(close).toBeVisible();
  expect(await close.evaluate((el) => getComputedStyle(el).boxShadow)).toBe("none");
  await page.keyboard.press("Tab");
  await close.focus();
  expect(await close.evaluate((el) => getComputedStyle(el).boxShadow)).not.toBe("none");
});

test("details tabs have no vertical overflow and remain reachable at narrow widths", async ({
  page,
}) => {
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/#/hierarchy?item=TASK-101");
    const tabs = page.getByTestId("details-panel").getByRole("tablist");
    await expect(tabs).toBeVisible();
    expect(await tabs.evaluate((el) => el.scrollHeight - el.clientHeight)).toBe(0);
    await tabs.getByRole("tab", { name: "Deps", exact: true }).click();
    await expect(tabs.getByRole("tab", { name: "Deps", exact: true })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await page.screenshot({ path: `test-results/details-tabs-${width}.png` });
  }
});

test("locked status choices show only labels and locks while valid moves still work", async ({
  page,
}) => {
  await page.goto("/#/hierarchy?item=TASK-101");
  await page
    .getByTestId("details-panel")
    .getByRole("button", { name: "In progress", exact: true })
    .click();
  const locked = page.getByRole("menuitem", { name: /^Ready/ });
  await expect(locked).toHaveAttribute("aria-disabled", "true");
  await expect(locked).toHaveText("Ready");
  await expect(locked.locator("svg")).toHaveCount(1);
  await expect(page.getByRole("menu")).not.toContainText("Couldn't update status");
  await page.getByRole("menuitem", { name: "Blocked", exact: true }).click();
  await expect(
    page.getByTestId("details-panel").getByRole("button", { name: "Blocked", exact: true }),
  ).toBeVisible();
});

for (const start of [false, true]) {
  for (const width of [1440, 390]) {
    test(`${start ? "start" : "new"} orchestrator fits long paths and expanded roles at ${width}px`, async ({
      page,
    }) => {
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.route(/\/api\/repos(?:\?|$)/, async (route) => {
        const response = await route.fetch();
        const body = await response.json();
        for (const repo of [
          ...body.all,
          ...body.recent,
          ...body.groups.flatMap((g: { repos: object[] }) => g.repos),
        ]) {
          repo.path = `/Users/alex/${"verylongfolder".repeat(40)}/repository`;
        }
        await route.fulfill({ response, json: body });
      });
      await page.route("**/api/settings", async (route) => {
        const response = await route.fetch();
        const body = await response.json();
        body.roles.mechanical.model = "sonnet";
        await route.fulfill({ response, json: body });
      });
      await page.route("**/api/items/EPIC-12", async (route) => {
        const response = await route.fetch();
        const body = await response.json();
        body.agents = [];
        await route.fulfill({ response, json: body });
      });
      await page.setViewportSize({ width, height: 844 });
      await page.goto(start ? "/#/hierarchy?item=EPIC-12" : "/");
      if (start)
        await page.getByRole("button", { name: "Start orchestrator", exact: true }).click();
      else await openNewOrchestrator(page);
      const sheet = page.getByRole("dialog", {
        name: start ? "Start orchestrator" : "New orchestrator",
        exact: true,
      });
      await expect(sheet).toBeVisible();
      await expect
        .poll(async () => Math.round((await sheet.boundingBox())!.x))
        .toBe(width === 1440 ? 540 : 0);
      const sheetBox = await sheet.boundingBox();
      expect(sheetBox?.width).toBeLessThanOrEqual(width);
      if (width === 1440) expect(sheetBox?.width).toBeGreaterThanOrEqual(850);
      const path = sheet.getByRole("option").first().locator(".key");
      await expect(path).toBeVisible();
      expect(await path.evaluate((el) => el.scrollWidth)).toBeGreaterThan(
        await path.evaluate((el) => el.clientWidth),
      );
      await expect(path).toHaveCSS("text-overflow", "ellipsis");
      await sheet.getByRole("button", { name: "Worker Roles" }).click();
      await sheet
        .getByRole("combobox", { name: "Coder Agent", exact: true })
        .scrollIntoViewIfNeeded();
      await page.screenshot({
        path: `test-results/orchestrator-roles-${start ? "start" : "new"}-${width}.png`,
      });
      for (const role of [
        "",
        "Coder",
        "Reviewer",
        "UI reviewer",
        "Designer",
        "Researcher",
        "Debugger",
        "Mechanical",
      ]) {
        const controls = ["Agent", "Model", "Effort"].map((label) =>
          sheet.getByRole("combobox", { name: role ? `${role} ${label}` : label, exact: true }),
        );
        for (const control of controls) {
          await control.scrollIntoViewIfNeeded();
          await expect(control).toBeInViewport();
          const box = await control.boundingBox();
          expect(box?.x).toBeGreaterThanOrEqual(sheetBox?.x ?? 0);
          expect(box && box.x + box.width).toBeLessThanOrEqual(width);
          expect(box?.width).toBeGreaterThanOrEqual(width === 390 ? 160 : 140);
        }
        if (width === 1440) {
          const boxes = await Promise.all(controls.map((control) => control.boundingBox()));
          expect(boxes[0]?.y).toBe(boxes[1]?.y);
          expect(boxes[0]?.y).toBe(boxes[2]?.y);
        }
        const icon = controls[0]!.locator("[role=img]");
        await expect(icon).toHaveCSS("background-color", "rgb(255, 255, 255)");
      }
      const body = sheet.locator(":scope > div.overflow-y-auto");
      expect(await body.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
      await sheet
        .getByRole("textbox", { name: start ? "Name" : "Request (optional)", exact: true })
        .scrollIntoViewIfNeeded();
      await expect(sheet.getByRole("button", { name: "Cancel", exact: true })).toBeInViewport();
      await page.screenshot({
        path: `test-results/orchestrator-${start ? "start" : "new"}-${width}.png`,
      });
      await sheet.getByRole("button", { name: "Cancel", exact: true }).click();
      await expect(sheet).toHaveCount(0);
    });
  }
}

for (const width of [1440, 390]) {
  test(`agent actions are icon buttons on the name line at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/#/hierarchy?item=EPIC-12");
    await page.getByRole("tab", { name: "Agents" }).click();
    const row = page.getByTestId("agent-auth-epic-orchestrator");
    const name = row.getByText("auth-epic-orchestrator · Orchestrator");
    const nameBox = await name.boundingBox();
    const rowBox = await row.boundingBox();
    for (const label of ["Terminal", "Pause group", "Cancel"]) {
      const button = row.getByRole("button", { name: label, exact: true });
      await expect(button).toBeVisible();
      await expect(button.locator("svg")).toBeVisible();
      expect((await button.textContent())?.trim()).toBe("");
      const box = await button.boundingBox();
      // One line, level with the name, inside the row.
      expect(
        Math.abs(
          (box?.y ?? 0) + (box?.height ?? 0) / 2 - ((nameBox?.y ?? 0) + (nameBox?.height ?? 0) / 2),
        ),
      ).toBeLessThan(12);
      expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(
        (rowBox?.x ?? 0) + (rowBox?.width ?? 0) + 1,
      );
    }
  });
}

for (const view of ["hierarchy", "kanban", "dependencies", "inbox"]) {
  test(`${view} view has no horizontal page overflow`, async ({ page }) => {
    await page.goto(`/#/${view}`);
    await expect(page.getByTestId("view")).toBeVisible();
    await expect(page.getByRole("heading", { name: "Swarm" })).toBeVisible();
    await page.waitForTimeout(500);
    await noHorizontalOverflow(page);
  });
}

for (const width of [375, 430, 768]) {
  for (const view of ["hierarchy", "kanban", "dependencies", "inbox"]) {
    test(`${view} view has no horizontal page overflow at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(`/#/${view}`);
      await expect(page.getByTestId("view")).toBeVisible();
      await page.waitForTimeout(400);
      await noHorizontalOverflow(page);
    });
  }
  for (const [name, hash] of [
    ["New item", "New item"],
    ["New orchestrator", "New orchestrator"],
  ] as const) {
    test(`${name} sheet has no horizontal overflow at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/");
      if (hash === "New orchestrator") await openNewOrchestrator(page);
      else {
        await page.getByRole("button", { name: "New item" }).click();
        await page.getByRole("menuitem", { name: "Task" }).click();
      }
      await expect(
        page.getByRole("dialog", { name: name === "New item" ? "New item" : "New orchestrator" }),
      ).toBeVisible();
      await noHorizontalOverflow(page);
    });
  }
}

for (const width of [375, 390, 430]) {
  test(`the phone header fits its tabs, search and Filters popover at ${width}px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/#/kanban");
    const header = page.getByRole("banner");
    await expect(header.getByRole("button", { name: "Filters" })).toBeVisible();
    expect((await header.boundingBox())?.height).toBeLessThanOrEqual(140);
    const list = (await header.getByRole("tablist").boundingBox())!;
    const needsYou = (await header.getByRole("button", { name: /^Needs you/ }).boundingBox())!;
    const tabs = header.getByRole("tab");
    for (let i = 0; i < (await tabs.count()); i++) {
      const box = (await tabs.nth(i).boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(list.x - 0.5);
      expect(box.x + box.width).toBeLessThanOrEqual(list.x + list.width + 0.5);
      expect(box.x + box.width).toBeLessThanOrEqual(needsYou.x);
    }
    const search = header.getByRole("searchbox");
    expect((await search.boundingBox())!.width).toBeGreaterThanOrEqual(150);
    // the placeholder must fit the field whole, focused or not: a focused input drops the ellipsis and hard-cuts a glyph
    const overflow = () =>
      search.evaluate((el: HTMLInputElement) => {
        const cs = getComputedStyle(el);
        const probe = document.createElement("span");
        probe.style.cssText = `position:absolute;visibility:hidden;white-space:pre;font:${cs.font}`;
        probe.textContent = el.placeholder;
        document.body.append(probe);
        const textWidth = probe.getBoundingClientRect().width;
        probe.remove();
        const room =
          el.clientWidth - Number.parseFloat(cs.paddingLeft) - Number.parseFloat(cs.paddingRight);
        return textWidth - room;
      });
    expect(await overflow()).toBeLessThanOrEqual(0);
    await search.focus();
    expect(await overflow()).toBeLessThanOrEqual(0);
    await search.blur();
    await header.getByRole("button", { name: "Filters" }).click();
    const panel = (await page.getByRole("dialog", { name: "Filters" }).boundingBox())!;
    expect(panel.x).toBeGreaterThanOrEqual(16);
    expect(panel.x + panel.width).toBeLessThanOrEqual(width - 16);
    await noHorizontalOverflow(page);
  });
}

// At 200% root text (rem units double) the header must wrap or collapse: every control stays on screen and
// reachable, none sits on top of another, and the page never scrolls sideways.
for (const width of [390, 768, 1280]) {
  test(`every header control stays on screen at 200% text at ${width}px`, async ({
    page,
  }, testInfo) => {
    desktopOnly(testInfo, "viewport is set explicitly, one project is enough");
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/#/kanban");
    const header = page.getByRole("banner");
    await expect(header.getByRole("button", { name: "Account" })).toBeVisible();
    await page.evaluate(() => {
      document.documentElement.style.fontSize = "200%";
    });
    const controls = header.locator("button, [role=tab], input, [role=combobox], a[href]");
    await expect(controls.first()).toBeVisible();
    const boxes: { name: string; x: number; y: number; right: number; bottom: number }[] = [];
    for (const handle of await controls.all()) {
      const box = await handle.boundingBox();
      if (!box) continue; // display:none (a control hidden at this width) is not a control on screen
      const name =
        (await handle.getAttribute("aria-label")) ??
        ((await handle.textContent())?.trim() || "unnamed");
      boxes.push({
        name,
        x: box.x,
        y: box.y,
        right: box.x + box.width,
        bottom: box.y + box.height,
      });
    }
    expect(boxes.length).toBeGreaterThan(5);
    for (const b of boxes) {
      expect(b.x, `${b.name} left edge`).toBeGreaterThanOrEqual(0);
      expect(b.right, `${b.name} right edge vs ${width}px viewport`).toBeLessThanOrEqual(width);
    }
    for (const [i, a] of boxes.entries()) {
      for (const b of boxes.slice(i + 1)) {
        const overlaps =
          a.x < b.right - 1 && b.x < a.right - 1 && a.y < b.bottom - 1 && b.y < a.bottom - 1;
        expect(overlaps, `${a.name} overlaps ${b.name}`).toBe(false);
      }
    }
    for (const name of ["Account", "New item"]) {
      await expect(header.getByRole("button", { name })).toBeInViewport({ ratio: 1 });
    }
    await noHorizontalOverflow(page);
  });
}

// At 200% and 390px the wrapped header puts Filters low on the page, so the popover opens upward. Its
// fields must still be reachable: on screen, or scrollable into view inside the popover.
test("every Filters field is reachable at 200% text at 390px", async ({ page }, testInfo) => {
  desktopOnly(testInfo, "viewport is set explicitly, one project is enough");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/kanban");
  await page.evaluate(() => {
    document.documentElement.style.fontSize = "200%";
  });
  await page.getByRole("banner").getByRole("button", { name: "Filters" }).click();
  const panel = page.getByRole("dialog", { name: "Filters" });
  await expect(panel).toBeVisible();
  const fields = panel.getByRole("combobox");
  expect(await fields.count()).toBeGreaterThan(2);
  for (const field of await fields.all()) {
    await field.scrollIntoViewIfNeeded();
    await expect(field).toBeInViewport({ ratio: 1 });
  }
});

// DS "Text scales in rem and survives 200% zoom": the title and the filter labels grow with the controls
// beside them instead of staying at a fixed pixel size.
test("header title and field labels double at 200% root text", async ({ page }, testInfo) => {
  desktopOnly(testInfo, "viewport is set explicitly, one project is enough");
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto("/#/kanban");
  const header = page.getByRole("banner");
  const title = header.getByRole("heading", { level: 1 });
  const label = header.locator("label").first();
  await expect(label).toBeVisible();
  const size = (loc: typeof title) =>
    loc.evaluate((el) => Number.parseFloat(getComputedStyle(el).fontSize));
  const [titleBefore, labelBefore] = [await size(title), await size(label)];
  await page.evaluate(() => {
    document.documentElement.style.fontSize = "200%";
  });
  expect(await size(title)).toBeCloseTo(titleBefore * 2, 1);
  expect(await size(label)).toBeCloseTo(labelBefore * 2, 1);
});

// Below md every touch control is at least 44x44 (DS "Mobile / touch"). The tablet project is 768 wide,
// which is md, so it is checked at 700 to stay below the breakpoint.
test("touch targets are at least 44x44 below md", async ({ page }, testInfo) => {
  test.skip(testInfo.project.name === "mock", "touch layout");
  if (testInfo.project.name === "tablet") await page.setViewportSize({ width: 700, height: 900 });
  const expect44 = async (locator: ReturnType<Page["locator"]>, what: string) => {
    // evaluateAll does not auto-wait, so wait for the first match: a slow runner has not rendered the list yet.
    await expect(locator.first()).toBeVisible();
    // Layout size, not getBoundingClientRect: menus and listboxes scale in while they open.
    const boxes = await locator.evaluateAll((els) =>
      els.map((e) => ({ w: (e as HTMLElement).offsetWidth, h: (e as HTMLElement).offsetHeight })),
    );
    expect(boxes.length, `${what} present`).toBeGreaterThan(0);
    for (const b of boxes) {
      expect(b.w, `${what} width`).toBeGreaterThanOrEqual(44);
      expect(b.h, `${what} height`).toBeGreaterThanOrEqual(44);
    }
  };

  await page.goto("/#/hierarchy");
  const row = page.getByRole("treeitem", { name: /^EPIC-12 / });
  await expect44(row.getByRole("button", { name: "3", exact: true }), "agents-count");
  await row.getByRole("button", { name: "Add child to EPIC-12" }).click();
  await expect44(page.getByRole("menuitem"), "menu item");
  await page.keyboard.press("Escape");

  await page.goto("/#/dependencies?item=TASK-104");
  const details = page.getByRole("dialog", { name: "TASK-104" });
  await expect(details).toBeVisible();
  await details.getByRole("button", { name: "Close" }).first().click();
  await expect44(page.getByRole("radio"), "segmented item");
  await expect44(page.getByRole("button", { name: /^[−+]$/ }), "zoom button");
  await page.getByRole("radio", { name: "Neighbourhood" }).click();
  await page.getByRole("combobox", { name: "Hops" }).click();
  await expect44(page.getByRole("option"), "select option");
});

// The RepoPicker option rows are touch targets below md (New orchestrator sheet, Confirm repositories).
test("RepoPicker option rows are at least 44px tall below md", async ({ page }, testInfo) => {
  test.skip(testInfo.project.name === "mock", "touch layout");
  if (testInfo.project.name === "tablet") await page.setViewportSize({ width: 700, height: 900 });
  await page.goto("/");
  await openNewOrchestrator(page);
  const sheet = page.getByRole("dialog", { name: "New orchestrator" });
  const options = sheet.getByRole("option");
  await expect(options.first()).toBeVisible();
  const heights = await options.evaluateAll((els) =>
    els.map((e) => (e as HTMLElement).offsetHeight),
  );
  expect(heights.length).toBeGreaterThan(0);
  for (const h of heights) expect(h).toBeGreaterThanOrEqual(44);
});

// A real 1x1 PNG: Chrome decodes it, so the sheet's prepareImage path runs unmocked.
const PNG_1X1 = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGOoyfkPAANPAehlu0LKAAAAAElFTkSuQmCC",
  "base64",
);
const shots = (n: number, from = 0) =>
  Array.from({ length: n }, (_, i) => ({
    name: `shot-${from + i + 1}.png`,
    mimeType: "image/png",
    buffer: PNG_1X1,
  }));

test("New orchestrator request images: 0, 3 and 10 images fit, targets are sized, Start works with only a request", async ({
  page,
}) => {
  await page.goto("/");
  await openNewOrchestrator(page);
  const sheet = page.getByRole("dialog", { name: "New orchestrator" });
  const width = page.viewportSize()?.width ?? 0;
  const phone = width < 768;
  const add = sheet.getByRole("button", { name: "Add files…" });
  const remove = sheet.getByRole("button", { name: /^Remove shot-/ });
  const input = sheet.locator('input[type="file"]');

  // Measure only once the sheet has finished sliding in.
  await expect(async () => {
    const box = await sheet.boundingBox();
    expect((box?.x ?? Number.POSITIVE_INFINITY) + (box?.width ?? 0)).toBeLessThanOrEqual(
      width + 0.5,
    );
  }).toPass();
  await expect(add).toBeEnabled();
  await expect(sheet.getByText(/ of 10$/)).toHaveCount(0);
  await expect(sheet.getByRole("button", { name: /^(Start|Queue) orchestrator$/ })).toBeDisabled();
  await noHorizontalOverflow(page);

  await input.setInputFiles(shots(3));
  await expect(sheet.getByText("3 of 10")).toBeVisible();
  await expect(remove).toHaveCount(3);
  await expect(add).toBeEnabled();
  await noHorizontalOverflow(page);

  await input.setInputFiles(shots(7, 3));
  await expect(sheet.getByText("10 of 10")).toBeVisible();
  await expect(remove).toHaveCount(10);
  await expect(add).toBeDisabled();
  await noHorizontalOverflow(page);

  const boxes = await remove.evaluateAll((els) =>
    els.map((e) => {
      const r = e.getBoundingClientRect();
      return { w: r.width, h: r.height, right: r.right };
    }),
  );
  const min = phone ? 44 : 24;
  for (const b of boxes) {
    expect(b.w, "remove target width").toBeGreaterThanOrEqual(min - 0.5);
    expect(b.h, "remove target height").toBeGreaterThanOrEqual(min - 0.5);
  }
  if (phone)
    for (const b of boxes)
      expect(b.right, "remove target inside the viewport").toBeLessThanOrEqual(width);
  const tiles = await sheet.locator("li:has(img)").evaluateAll((els) =>
    els.map((e) => {
      const r = e.getBoundingClientRect();
      return { y: Math.round(r.top), w: r.width, right: r.right };
    }),
  );
  expect(tiles).toHaveLength(10);
  expect(new Set(tiles.map((t) => t.y)).size, phone ? "two rows of five" : "one row").toBe(
    phone ? 2 : 1,
  );
  for (const t of tiles) expect(t.right).toBeLessThanOrEqual(width);

  await sheet
    .getByRole("textbox", { name: "Request (optional)" })
    .fill("Fix the login redirect loop");
  await sheet.getByRole("button", { name: /^(Start|Queue) orchestrator$/ }).click();
  await expect(page).toHaveURL(/item=CHORE-\d+/);
});

test("New orchestrator request attachments: a PDF sits in the strip beside images and can be removed", async ({
  page,
}) => {
  await page.goto("/");
  await openNewOrchestrator(page);
  const sheet = page.getByRole("dialog", { name: "New orchestrator" });
  const input = sheet.locator('input[type="file"]');
  const pdf = { name: "Spec.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.4") };
  await input.setInputFiles([...shots(2), pdf]);
  await expect(sheet.getByText("3 of 10")).toBeVisible();
  const tile = sheet.locator("li", { has: page.getByRole("img", { name: "Spec.pdf" }) });
  await expect(tile).toContainText("PDF");
  const [pdfBox, pngBox] = await Promise.all([
    tile.boundingBox(),
    sheet.locator("li:has(img)").first().boundingBox(),
  ]);
  expect(pdfBox?.width).toBeCloseTo(pngBox?.width ?? 0, 0);
  expect(pdfBox?.height).toBeCloseTo(pngBox?.height ?? 0, 0);
  // The file-type label sits in the lower half of its tile, clear of the remove button's corner.
  const label = (await tile.getByText("PDF").boundingBox())!;
  const removeBox = (await sheet
    .getByRole("button", { name: "Remove Spec.pdf" })
    .locator(":scope > *")
    .first()
    .boundingBox())!;
  expect(label.y, "label in the lower half").toBeGreaterThanOrEqual(pdfBox!.y + pdfBox!.height / 2);
  expect(label.y, "label below the remove disc").toBeGreaterThanOrEqual(
    removeBox.y + removeBox.height - 1,
  );
  await noHorizontalOverflow(page);
  await sheet.getByRole("button", { name: "Remove Spec.pdf" }).click();
  await expect(sheet.getByText("2 of 10")).toBeVisible();
  await expect(tile).toHaveCount(0);
});

for (const width of [375, 430, 768]) {
  test(`10 request images do not overflow the page at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    await openNewOrchestrator(page);
    const sheet = page.getByRole("dialog", { name: "New orchestrator" });
    await sheet.locator('input[type="file"]').setInputFiles(shots(10));
    await expect(sheet.getByText("10 of 10")).toBeVisible();
    await settled(sheet);
    await noHorizontalOverflow(page);
    const sheetBox = await sheet.boundingBox();
    expect(sheetBox?.width).toBeLessThanOrEqual(width);
    const sizes = await sheet.getByRole("button", { name: /^Remove shot-/ }).evaluateAll((els) =>
      els.map((e) => ({
        w: e.getBoundingClientRect().width,
        h: e.getBoundingClientRect().height,
      })),
    );
    for (const s of sizes)
      expect(Math.min(s.w, s.h)).toBeGreaterThanOrEqual((width < 768 ? 44 : 24) - 0.5);
  });
}

// EPIC-28 review: the counter must not wrap and the remove disc must not scale with the root text size.
for (const root of [16, 24]) {
  test(`10 request images: counter on one line and no tile clipped at ${root}px root text`, async ({
    page,
  }, testInfo) => {
    test.skip(testInfo.project.name === "mobile", "tablet and desktop strip");
    await page.goto("/");
    await page.evaluate((px) => {
      document.documentElement.style.fontSize = `${px}px`;
    }, root);
    await openNewOrchestrator(page);
    const sheet = page.getByRole("dialog", { name: "New orchestrator" });
    await sheet.locator('input[type="file"]').setInputFiles(shots(10));
    const counter = sheet.getByText("10 of 10");
    await expect(counter).toBeVisible();
    await expect(async () => {
      const box = await sheet.boundingBox();
      expect((box?.x ?? Number.POSITIVE_INFINITY) + (box?.width ?? 0)).toBeLessThanOrEqual(
        (page.viewportSize()?.width ?? 0) + 0.5,
      );
    }).toPass();
    const lines = await counter.evaluate((el) => {
      const r = document.createRange();
      r.selectNodeContents(el);
      return new Set(Array.from(r.getClientRects()).map((q) => Math.round(q.top))).size;
    });
    expect(lines, "counter line boxes").toBe(1);
    const edges = (extreme: "start" | "end") =>
      sheet.locator("ul").evaluate((ul, at) => {
        ul.scrollLeft = at === "end" ? ul.scrollWidth : 0;
        const u = ul.getBoundingClientRect();
        const tiles = Array.from(ul.children).map((c) => c.getBoundingClientRect());
        // the tile on the scroll extreme must be fully inside the strip, borders included
        const edge = (at === "end" ? tiles[tiles.length - 1] : tiles[0]) as DOMRect;
        return {
          fits: ul.scrollWidth <= ul.clientWidth,
          left: edge.left - u.left,
          right: u.right - edge.right,
        };
      }, extreme);
    const start = await edges("start");
    const end = await edges("end");
    if (root === 16) expect(start.fits, "strip does not overflow at default text").toBe(true);
    // at large text the strip scrolls; the first tile at the start and the last at the end must not be cut
    expect(start.left, "tile 1 left edge").toBeGreaterThanOrEqual(-0.5);
    expect(end.right, "tile 10 right edge").toBeGreaterThanOrEqual(-0.5);
    await noHorizontalOverflow(page);
  });
}

test("remove disc stays 24px in a 44px target at 24px root text on a phone", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name !== "mobile", "phone layout");
  await page.goto("/");
  await page.evaluate(() => {
    document.documentElement.style.fontSize = "24px";
  });
  await openNewOrchestrator(page);
  const sheet = page.getByRole("dialog", { name: "New orchestrator" });
  await sheet.locator('input[type="file"]').setInputFiles(shots(3));
  const remove = sheet.getByRole("button", { name: /^Remove shot-/ });
  await expect(remove).toHaveCount(3);
  const m = await remove.first().evaluate((b) => {
    const t = b.getBoundingClientRect();
    const d = (b.firstElementChild as HTMLElement).getBoundingClientRect();
    const tile = (b.closest("li") as HTMLElement).getBoundingClientRect();
    return {
      tw: t.width,
      th: t.height,
      dw: d.width,
      dh: d.height,
      inside: t.right <= tile.right + 0.5 && t.top >= tile.top - 0.5 && t.left >= tile.left - 0.5,
    };
  });
  expect(m.dw, "disc width").toBeLessThanOrEqual(24);
  expect(m.dh, "disc height").toBeLessThanOrEqual(24);
  expect(m.tw, "target width").toBeGreaterThanOrEqual(44 - 0.5);
  expect(m.tw, "target width").toBeLessThanOrEqual(48);
  expect(m.th, "target height").toBeGreaterThanOrEqual(44 - 0.5);
  expect(m.th, "target height").toBeLessThanOrEqual(48);
  expect(m.inside, "target inside the tile corner").toBe(true);
});

// Layout and visual claims that jsdom cannot measure. They set their own viewport, so the phone and
// tablet projects would only repeat them: the desktop project runs them.
const ownViewport = (testInfo: TestInfo) =>
  test.skip(testInfo.project.name !== "mock", "sets its own viewport");

type Json = Record<string, unknown>;

// Rewrites the item detail and the agents list so TASK-101's coder looks as `patch` says.
async function reshapeCoder(page: Page, patch: (agent: Json) => void) {
  const visit = (node: unknown): void => {
    if (!node || typeof node !== "object") return;
    const n = node as Json;
    if (n.item_key === "TASK-101" && n.session) patch(n);
    for (const v of Object.values(n)) visit(v);
  };
  for (const url of ["**/api/items/TASK-101", "**/api/agents*"])
    await page.route(url, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      visit(body);
      await route.fulfill({ response, json: body });
    });
}
const busyCoder = (agent: Json) =>
  Object.assign(agent.session as Json, {
    stale: false,
    waiting: false,
    busy_since: Date.now() - 12 * 60_000 - 5_000,
    messages_waiting: 2,
  });

test("a sheet header keeps its title clear of a 44px Close target", async ({ page }, testInfo) => {
  ownViewport(testInfo);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  await page.getByRole("button", { name: "New item" }).click();
  await page.getByRole("menuitem", { name: "Task" }).click();
  const sheet = page.getByRole("dialog", { name: "New item" });
  await settled(sheet);
  const title = (await sheet.getByRole("heading", { name: "New item" }).boundingBox())!;
  const close = (await sheet.getByRole("button", { name: "Close" }).boundingBox())!;
  expect(title.x + title.width, "title right edge vs Close").toBeLessThanOrEqual(close.x);
  expect(close.width, "Close width").toBeGreaterThanOrEqual(44);
  expect(close.height, "Close height").toBeGreaterThanOrEqual(44);
});

test("reduced motion stops the sheet slide-in, the overlay fade and the loading skeleton pulse", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.route("**/api/items/TASK-103", async (route) => {
    await new Promise((r) => setTimeout(r, 1500));
    await route.continue();
  });
  await page.goto("/#/hierarchy?item=TASK-103");
  const skeleton = page.getByLabel("Item details");
  await expect(skeleton).toBeVisible();
  for (const row of await skeleton.locator(":scope > *").all())
    await expect(row, "skeleton row").toHaveCSS("animation-name", "none");
  await expect(page.getByRole("dialog", { name: "TASK-103" }), "Details sheet").toHaveCSS(
    "animation-name",
    "none",
  );
  await page.goto("/");
  await page.getByRole("button", { name: "New item" }).click();
  await page.getByRole("menuitem", { name: "Task" }).click();
  await expect(page.getByRole("dialog", { name: "New item" }), "form sheet").toHaveCSS(
    "animation-name",
    "none",
  );
  await expect(page.locator("[data-slot=sheet-overlay]"), "overlay").toHaveCSS(
    "animation-name",
    "none",
  );
});

test("a narrow Details sheet starts its content under the top edge and a long brief wraps and grows", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await page.route("**/api/items/TASK-102", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.item.brief =
      'Fix internal/workflow/templates.go:20 `"debug": reviewed("fix", "debugger")`\nsecond line';
    await route.fulfill({ response, json: body });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/hierarchy?item=TASK-102");
  const sheet = page.getByRole("dialog", { name: "TASK-102" });
  const brief = sheet.getByRole("button", { name: "Brief" });
  await expect(brief).toBeVisible();
  await settled(sheet);
  const sheetBox = (await sheet.boundingBox())!;
  const content = (await sheet.getByTestId("details").boundingBox())!;
  expect(content.y - sheetBox.y, "gap between the sheet's top edge and its content").toBeLessThan(
    28,
  );
  const box = (await brief.boundingBox())!;
  expect(box.height, "a two-line brief grows past one 44px row").toBeGreaterThan(44);
  const { scrollWidth, clientWidth } = await brief.evaluate((e) => ({
    scrollWidth: e.scrollWidth,
    clientWidth: e.clientWidth,
  }));
  expect(scrollWidth, "brief text stays inside its box").toBeLessThanOrEqual(clientWidth);
});

test("a busy worker's label wraps without squeezing its name, and the state dot stays round", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await reshapeCoder(page, busyCoder);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/hierarchy?item=TASK-101");
  const sheet = page.getByRole("dialog", { name: "TASK-101" });
  const agents = sheet.getByRole("region", { name: "Agents" });
  const label = agents.getByText("Busy 12 min · 2 waiting");
  await expect(label).toBeVisible();
  await settled(sheet);
  const name = agents.getByText("login-form-coder", { exact: true });
  expect(
    await name.evaluate((e) => e.scrollWidth <= e.clientWidth),
    "the name is not ellipsised",
  ).toBe(true);
  const sheetBox = (await sheet.boundingBox())!;
  const labelBox = (await label.boundingBox())!;
  expect(labelBox.x + labelBox.width, "label inside the sheet").toBeLessThanOrEqual(
    sheetBox.x + sheetBox.width,
  );

  await sheet.getByRole("tab", { name: "Agents" }).click();
  const dot = page
    .getByTestId("agent-login-form-coder")
    .getByText(/^Busy/)
    .locator("xpath=preceding-sibling::span[1]");
  await expect(dot).toBeVisible();
  const d = (await dot.boundingBox())!;
  expect(d.width, "dot width").toBeCloseTo(d.height, 0);
  expect(d.width, "dot is not squeezed").toBeGreaterThanOrEqual(7);
  const radius = await dot.evaluate((e) =>
    Number.parseFloat(getComputedStyle(e).borderTopLeftRadius),
  );
  expect(radius, "dot is round, not a square").toBeGreaterThanOrEqual(d.width / 2);
});

test("a kanban card puts a busy worker's state on its own line and keeps the name whole", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await reshapeCoder(page, busyCoder);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/kanban");
  const card = page.getByTestId("card-TASK-101");
  await card.scrollIntoViewIfNeeded();
  const name = card.getByText("login-form-coder", { exact: true });
  const line = card.getByText("12 min · 2 waiting");
  await expect(line).toBeVisible();
  const [n, l] = [(await name.boundingBox())!, (await line.boundingBox())!];
  expect(l.y, "busy line sits below the name line").toBeGreaterThanOrEqual(n.y + n.height - 1);
  expect(await name.evaluate((e) => e.scrollWidth <= e.clientWidth), "name not ellipsised").toBe(
    true,
  );
});

for (const [state, patch] of [
  ["queued", (a: Json) => Object.assign(a, { state: "queued" })],
  ["spawning", (a: Json) => Object.assign(a.session as Json, { state: "spawning" })],
  [
    "capacity-paused",
    (a: Json) => Object.assign(a, { replacement: { reason: "capacity", phase: "waiting" } }),
  ],
] as const)
  test(`the ${state} state dot stays visible on the dark palette and stills for reduced motion`, async ({
    page,
  }, testInfo) => {
    ownViewport(testInfo);
    await reshapeCoder(page, patch);
    await page.goto("/#/hierarchy?item=TASK-101");
    await page
      .getByRole("dialog", { name: "TASK-101" })
      .getByRole("tab", { name: "Agents" })
      .click();
    const dot = page.getByTestId("agent-login-form-coder").locator("span.rounded-full").first();
    await expect(dot).toBeVisible();
    const paint = await dot.evaluate((e) => {
      const s = getComputedStyle(e);
      return {
        bg: s.backgroundColor,
        border: Number.parseFloat(s.borderTopWidth) > 0 ? s.borderTopColor : "transparent",
      };
    });
    const visible = (c: string) => !/^(rgba\(0, 0, 0, 0\)|transparent)$/.test(c);
    expect(
      visible(paint.bg) || visible(paint.border),
      `dot paints a fill or a border: ${JSON.stringify(paint)}`,
    ).toBe(true);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await expect(dot).toHaveCSS("animation-name", "none");
  });

test("the in-progress pill keeps a visible border on the dark palette", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await page.goto("/#/hierarchy");
  const pill = page
    .getByRole("treeitem", { name: /^TASK-101 / })
    .getByText("In progress", { exact: true });
  await expect(pill).toBeVisible();
  const border = await pill.evaluate((e) => {
    const s = getComputedStyle(e);
    return { width: Number.parseFloat(s.borderTopWidth), color: s.borderTopColor };
  });
  expect(border.width, "border width").toBeGreaterThan(0);
  expect(border.color, "border colour is not transparent").not.toMatch(
    /^(rgba\(0, 0, 0, 0\)|transparent)$/,
  );
});

test("a workflow header wraps in a narrow sheet and its chevron turns when opened", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await page.route("**/api/items/TASK-101", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.item.workflow = {
      template: "tdd-reviewed",
      steps: [{ id: "build", run: "coder" }],
      max_rounds: 3,
    };
    body.workflow_state = { state: "running", round: 2, runs: [] };
    await route.fulfill({ response, json: body });
  });
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto("/#/hierarchy?item=TASK-101");
  const sheet = page.getByRole("dialog", { name: "TASK-101" });
  const trigger = sheet.getByRole("button", {
    name: "Workflow · tdd-reviewed · Running · Round 2 of 3",
  });
  await expect(trigger).toBeVisible();
  await settled(sheet);
  const [t, sheetBox] = [(await trigger.boundingBox())!, (await sheet.boundingBox())!];
  expect(t.x + t.width, "header inside the sheet").toBeLessThanOrEqual(sheetBox.x + sheetBox.width);
  expect(await trigger.evaluate((e) => e.scrollWidth <= e.clientWidth), "header text fits").toBe(
    true,
  );
  const chevron = trigger.locator("svg").first();
  const turn = () => chevron.evaluate((e) => getComputedStyle(e).rotate);
  expect(await turn(), "closed").toBe("none");
  await trigger.click();
  await expect(trigger).toHaveAttribute("aria-expanded", "true");
  await expect.poll(turn, "open").toBe("90deg");
});

test("hierarchy dims rows that only give context for a search match", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await page.goto("/#/hierarchy");
  await page.getByRole("searchbox", { name: "Search name or key…" }).fill("session");
  await expect(page.getByText("1 matches")).toBeVisible();
  await expect(page.getByRole("treeitem", { name: /^EPIC-12 / })).toHaveAttribute(
    "data-context",
    "true",
  );
  await expect(page.getByRole("treeitem", { name: /^EPIC-12 / })).toHaveCSS("opacity", "0.5");
  await expect(page.getByRole("treeitem", { name: /^TASK-102 / })).toHaveCSS("opacity", "1");
});

test("a wrapped repo reason keeps normal line spacing", async ({ page }, testInfo) => {
  ownViewport(testInfo);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/inbox?req=req_repos");
  const reason = page.getByText("Reason: the sync queue lives in the app's data layer.");
  await expect(reason).toBeVisible();
  const { lineHeight, fontSize, height } = await reason.evaluate((e) => {
    const s = getComputedStyle(e);
    return {
      lineHeight: Number.parseFloat(s.lineHeight),
      fontSize: Number.parseFloat(s.fontSize),
      height: e.getBoundingClientRect().height,
    };
  });
  expect(height, "the reason wraps onto two lines").toBeGreaterThan(lineHeight * 1.5);
  expect(lineHeight / fontSize, "line height relative to font size").toBeGreaterThanOrEqual(1.2);
});

const LONG_TASK = "TASK-101 · Make the repository chooser work in a narrow mobile Details sheet";

// EPIC-12 with a long Progress label and a kept repo whose note is one 200-character unbroken token.
async function longEpicDetails(page: Page) {
  await page.route("**/api/items/EPIC-12", async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    body.todos = [
      { id: "TASK-101", label: LONG_TASK, status: "in_progress", item_key: "TASK-101" },
    ];
    body.merges = [
      {
        repo: "docs",
        kind: "kept",
        base: "main",
        head: "swarm/epic-12",
        auto_merge: false,
        state: "merged",
        checks: "",
        note: `https://example.com/${"a".repeat(200)}`,
      },
    ];
    await route.fulfill({ response, json: body });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/#/hierarchy?item=EPIC-12");
}

test("a long Progress label wraps inside its button in a narrow Details sheet", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await longEpicDetails(page);
  const task = page
    .getByRole("dialog", { name: "EPIC-12" })
    .getByRole("button", { name: LONG_TASK });
  await expect(task).toBeVisible();
  expect(
    await task.evaluate((e) => e.scrollWidth <= e.clientWidth),
    "label wraps instead of overflowing its button",
  ).toBe(true);
});

test("a kept repo's long unbroken note wraps inside a narrow Details sheet", async ({
  page,
}, testInfo) => {
  ownViewport(testInfo);
  await longEpicDetails(page);
  const sheet = page.getByRole("dialog", { name: "EPIC-12" });
  const note = sheet.getByText(/^Kept · /);
  await expect(note).toBeVisible();
  await settled(sheet);
  const [n, s] = [(await note.boundingBox())!, (await sheet.boundingBox())!];
  expect(n.x + n.width, "note inside the sheet").toBeLessThanOrEqual(s.x + s.width);
});

// A focus ring is a box-shadow layer with a spread and a visible colour. A bare regex on the computed value
// also matches a transparent shadow ("rgba(0, 0, 0, 0) 0px 0px 0px 0px"), so read the layers. The ring
// transitions in, so poll until it shows.
const shadowOf = (el: Locator) => el.evaluate((e) => getComputedStyle(e).boxShadow);
function drawsRing(shadow: string) {
  return shadow
    .split(/,(?![^(]*\))/)
    .filter((layer) => /\dpx/.test(layer))
    .some((layer) => {
      const spread = Number.parseFloat((layer.match(/-?[\d.]+px/g) ?? [])[3] ?? "0");
      const alpha = /\/\s*([\d.]+)(%?)/.exec(layer) ?? /rgba\((?:[^,]+,){3}\s*([\d.]+)/.exec(layer);
      const a = alpha ? Number.parseFloat(alpha[1]!) / (alpha[2] === "%" ? 100 : 1) : 1;
      return spread > 0 && a > 0;
    });
}
async function expectFocusRing(el: Locator, what: string) {
  const before = await shadowOf(el);
  expect(drawsRing(before), `${what} has no ring before focus`).toBe(false);
  await el.focus();
  await expect(el).toBeFocused();
  await expect
    .poll(async () => drawsRing(await shadowOf(el)), {
      message: `${what} draws a ring when focused`,
    })
    .toBe(true);
}

test("Hierarchy keyboard focus draws a ring on its controls and on the tree", async ({
  page,
}, testInfo) => {
  desktopOnly(testInfo, "desktop hierarchy rows");
  await page.goto("/#/hierarchy");
  const expand = page
    .getByRole("treeitem", { name: /^EPIC-12 / })
    .getByRole("button", { name: "Collapse EPIC-12" });
  await expectFocusRing(expand, "expand control");
  await expectFocusRing(page.getByRole("tree"), "tree");
});

test("a top-level hierarchy row is semibold while its mono key stays regular", async ({
  page,
}, testInfo) => {
  desktopOnly(testInfo, "desktop hierarchy rows");
  await page.goto("/#/hierarchy");
  const row = page.getByRole("treeitem", { name: /^EPIC-12 / });
  await expect(row).toHaveCSS("font-weight", "600");
  await expect(row.getByText("EPIC-12", { exact: true })).toHaveCSS("font-weight", "400");
});

test("kanban column and lane controls draw a keyboard focus ring and lane keys stay regular", async ({
  page,
}, testInfo) => {
  desktopOnly(testInfo, "desktop kanban");
  await page.goto("/#/kanban");
  await expectFocusRing(page.getByTestId("col-ready"), "column header");
  const toggle = page.getByTestId("lane-EPIC-12").getByRole("button", { name: /EPIC-12/ });
  await expectFocusRing(toggle, "lane toggle");
  await expect(toggle.getByText("EPIC-12", { exact: true })).toHaveCSS("font-weight", "400");
  await expect(toggle.getByText(/^(?!EPIC-12$)\S/).first()).toHaveCSS("font-weight", "600");
});

test("a kanban card keeps its key whole on one line when the card is narrow", async ({
  page,
}, testInfo) => {
  desktopOnly(testInfo, "sets its own card width");
  await page.goto("/#/kanban");
  const card = page.getByTestId("card-TASK-104");
  const key = card.getByText("TASK-104", { exact: true });
  await expect(key).toBeVisible();
  // Squeeze the card to a width where an unprotected key would break at its hyphen.
  await card.evaluate((e) => {
    e.style.width = "40px";
  });
  const lineHeight = await key.evaluate((e) => Number.parseFloat(getComputedStyle(e).lineHeight));
  const box = (await key.boundingBox())!;
  expect(box.height, "key is a single line").toBeLessThanOrEqual(lineHeight + 1);
});

for (const [motion, expected] of [
  ["no-preference", "pulse"],
  ["reduce", "none"],
] as const) {
  test(`a pending request-file tile has animation ${expected} under ${motion} motion`, async ({
    page,
  }, testInfo) => {
    ownViewport(testInfo);
    await page.emulateMedia({ reducedMotion: motion });
    // Hold the image decode open so the placeholder tile stays on screen long enough to measure.
    await page.addInitScript(() => {
      const decode = window.createImageBitmap.bind(window);
      const gate = new Promise<void>((release) => {
        (window as unknown as { releaseDecode: () => void }).releaseDecode = release;
      });
      window.createImageBitmap = (async (...a: Parameters<typeof decode>) => {
        await gate;
        return decode(...a);
      }) as typeof window.createImageBitmap;
    });
    await page.goto("/");
    await openNewOrchestrator(page);
    const sheet = page.getByRole("dialog", { name: "New orchestrator" });
    await settled(sheet);
    await sheet.locator('input[type="file"]').setInputFiles(shots(1));
    const tile = sheet.locator('li[aria-hidden="true"]');
    await expect(tile, "pending tile").toHaveCount(1);
    await expect(tile, "pending tile animation").toHaveCSS("animation-name", expected);
    await page.evaluate(() => (window as unknown as { releaseDecode: () => void }).releaseDecode());
    await expect(tile, "pending tile goes away once decoded").toHaveCount(0);
  });
}

// The Connected assistants sheet fits its content: it is as tall as its rows, grows when rows are added,
// and stops at the window (the body then scrolls). Measured on the real boxes; jsdom has no layout.
async function grantsOf(page: Page, n: number) {
  const count = { n };
  const created = Date.now() - 86_400_000; // one time for every row: the sheet lists the newest first
  await page.route("**/api/auth/grants", (route) =>
    route.fulfill({
      json: {
        grants: Array.from({ length: count.n }, (_, i) => ({
          id: `grt_${i}`,
          name: `Assistant ${i}`,
          kind: "oauth",
          client_name: `Assistant ${i}`,
          scopes: ["read", "write"],
          created_at: created,
          last_used_at: null,
          expires_at: null,
          last_redirect_host: "claude.ai",
        })),
      },
    }),
  );
  return (next: number) => {
    count.n = next;
  };
}

async function openAssistants(page: Page) {
  await page.goto("/");
  await page.getByRole("button", { name: "Account" }).click();
  await page.getByRole("menuitem", { name: "Connected assistants" }).click();
  const sheet = page.getByRole("dialog", { name: "Connected assistants" });
  await expect(sheet).toBeVisible();
  await settled(sheet);
  return sheet;
}

test("the Connected assistants sheet is as tall as its rows and grows with them", async ({
  page,
}) => {
  const setGrants = await grantsOf(page, 1);
  const one = (await (await openAssistants(page)).boundingBox())!;
  setGrants(2);
  await page.reload();
  const sheet = await openAssistants(page);
  const two = (await sheet.boundingBox())!;
  const viewport = page.viewportSize()!;
  expect(two.height, "two rows are taller than one").toBeGreaterThan(one.height + 20);
  expect(two.height, "a few rows leave the board visible").toBeLessThan(viewport.height * 0.8);
  // Header + body fill the sheet exactly: no stretched empty space under the last row.
  const children = await sheet.evaluate((el) =>
    [...el.children]
      .filter(
        (c) => c.getBoundingClientRect().height > 0 && getComputedStyle(c).position !== "absolute",
      )
      .reduce((sum, c) => sum + c.getBoundingClientRect().height, 0),
  );
  expect(Math.abs(two.height - children), "sheet height vs its content").toBeLessThanOrEqual(3);
});

test("the Connected assistants sheet stops at the window and scrolls its body", async ({
  page,
}) => {
  await grantsOf(page, 80);
  const sheet = await openAssistants(page);
  const box = (await sheet.boundingBox())!;
  const viewport = page.viewportSize()!;
  expect(box.height, "capped at the window").toBeLessThanOrEqual(viewport.height);
  expect(box.height, "uses the window when rows overflow").toBeGreaterThan(viewport.height - 24);
  const body = sheet.locator("[data-sheet-body]");
  expect(await body.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
});

test("the Connected assistants sheet is a bottom sheet on a phone and a top-right panel above sm", async ({
  page,
}) => {
  await grantsOf(page, 2);
  const sheet = await openAssistants(page);
  const box = (await sheet.boundingBox())!;
  const viewport = page.viewportSize()!;
  if (viewport.width < 640) {
    expect(Math.round(box.width), "full width").toBe(viewport.width);
    expect(Math.round(box.y + box.height), "sits on the bottom edge").toBe(viewport.height);
  } else {
    expect(box.y, "anchored at the top").toBeLessThan(16);
    expect(Math.round(box.x + box.width), "at the right edge, 8px in").toBe(viewport.width - 8);
    expect(box.height, "not full height").toBeLessThan(viewport.height - 100);
  }
});

// At 200% root text a grant row keeps its name readable and its buttons inside it, at any window width
// (the name used to collapse to nothing beside the buttons on a wide window).
test("a grant row keeps its name and buttons inside it at 200% root text", async ({ page }) => {
  await grantsOf(page, 2);
  const sheet = await openAssistants(page);
  await page.evaluate(() => {
    document.documentElement.style.fontSize = "32px";
  });
  await settled(sheet);
  const row = sheet.getByRole("listitem").first();
  const rowBox = (await row.boundingBox())!;
  const name = (await row.getByText("Assistant 0", { exact: true }).boundingBox())!;
  expect(name.width, "the name has room to read").toBeGreaterThan(60);
  for (const label of ["Change permissions for Assistant 0", "Revoke Assistant 0"]) {
    const b = (await row.getByRole("button", { name: label }).boundingBox())!;
    expect(b.x, `${label} starts inside the row`).toBeGreaterThanOrEqual(rowBox.x - 0.5);
    expect(b.x + b.width, `${label} ends inside the row`).toBeLessThanOrEqual(
      rowBox.x + rowBox.width + 0.5,
    );
  }
});

// Renders for review: `SWARM_SHOTS=<dir> pnpm exec playwright test mock --project=mock -g "assistant renders"`.
// Every Connected assistants state at phone (390) and desktop (1280) width, 2x like the design renders.
const SHOTS = process.env.SWARM_SHOTS;
const DAYMS = 86_400_000;
const never = () => new Promise<void>(() => {});

const ASSISTANT_STATES: Record<string, (page: Page, sheet: Locator) => Promise<void>> = {
  assistants: async () => {},
  "assistants-edit": async (page, sheet) => {
    await sheet.getByRole("button", { name: "Change permissions for Claude" }).click();
    await page.getByRole("group", { name: "What Claude can do" }).waitFor();
  },
  "assistants-edited-toast": async (page, sheet) => {
    await sheet.getByRole("button", { name: "Change permissions for Claude" }).click();
    await page.getByRole("checkbox", { name: /Approve/ }).click();
    await page.getByRole("button", { name: "Save" }).click();
    await page.getByText("Claude's permissions changed").waitFor();
  },
  "assistants-expired": async () => {},
  "revoke-confirm": async (page, sheet) => {
    await sheet.getByRole("button", { name: "Revoke Claude" }).click();
    await page.getByRole("alertdialog", { name: "Revoke Claude?" }).waitFor();
  },
  "revoke-pat": async (page, sheet) => {
    await sheet.getByRole("button", { name: "Revoke ci-readonly" }).click();
    await page.getByRole("alertdialog", { name: "Revoke ci-readonly?" }).waitFor();
  },
  "revoke-pending": async (page, sheet) => {
    await page.route("**/api/auth/grants/grt_claude", (r) =>
      r.request().method() === "DELETE" ? never() : r.fallback(),
    );
    await sheet.getByRole("button", { name: "Revoke Claude" }).click();
    await page
      .getByRole("alertdialog", { name: "Revoke Claude?" })
      .getByRole("button", { name: "Revoke", exact: true })
      .click();
    await page.getByText("Revoking…").first().waitFor();
  },
  "revoked-toast": async (page, sheet) => {
    await sheet.getByRole("button", { name: "Revoke Claude" }).click();
    await page
      .getByRole("alertdialog", { name: "Revoke Claude?" })
      .getByRole("button", { name: "Revoke", exact: true })
      .click();
    await page.getByText("Claude revoked").waitFor();
  },
};

test.describe("assistant renders", () => {
  test.skip(!SHOTS, "set SWARM_SHOTS=<dir> to capture renders");
  for (const [name, steps] of Object.entries(ASSISTANT_STATES)) {
    test(`capture ${name}`, async ({ browser, baseURL, request }) => {
      for (const [label, width, height] of [
        ["phone", 390, 1100],
        ["desktop", 1280, 1000],
      ] as const) {
        await request.get("/__mock/reset");
        const ctx = await browser.newContext({
          baseURL,
          viewport: { width, height },
          deviceScaleFactor: 2,
        });
        const page = await ctx.newPage();
        if (name === "assistants-expired")
          await page.route("**/api/auth/grants", async (r) => {
            const res = await r.fetch();
            const body = (await res.json()) as {
              grants: { id: string; expires_at: number | null }[];
            };
            for (const g of body.grants)
              if (g.id === "grt_pat") g.expires_at = Date.now() - 35 * DAYMS;
            await r.fulfill({ response: res, json: body });
          });
        const sheet = await openAssistants(page);
        await steps(page, sheet);
        await page.screenshot({
          path: `${SHOTS}/${name}-${label}.png`,
          animations: "disabled",
        });
        await ctx.close();
      }
    });
  }
});

test.describe("activity renders", () => {
  test.skip(!SHOTS, "set SWARM_SHOTS=<dir> to capture renders");
  test("capture detail-activity", async ({ browser, baseURL, request }) => {
    for (const [label, width, height] of [
      ["phone", 390, 1100],
      ["desktop", 1280, 1000],
    ] as const) {
      await request.get("/__mock/reset");
      const ctx = await browser.newContext({
        baseURL,
        viewport: { width, height },
        deviceScaleFactor: 2,
      });
      const page = await ctx.newPage();
      const at = Date.now();
      await page.route("**/api/items/TASK-102", async (r) => {
        const res = await r.fetch();
        const body = await res.json();
        body.activity = [
          {
            seq: 5,
            kind: "request.resolved",
            at: at - 60_000,
            via: "assistant",
            client_name: "Muse",
            grant_id: "g1",
            request_kind: "approve_plan",
            state: "approved",
          },
          { seq: 4, kind: "item.changed", at: at - 180_000, actor: "user" },
          {
            seq: 3,
            kind: "item.changed",
            at: at - 240_000,
            actor: "agent",
            actor_name: "epic-orchestrator",
          },
          { seq: 2, kind: "item.changed", at: at - 300_000 },
          {
            seq: 1,
            kind: "item.changed",
            at: at - 540_000,
            via: "assistant",
            client_name: "Claude",
            grant_id: "g2",
          },
        ];
        await r.fulfill({ response: res, json: body });
      });
      await page.goto("/#/hierarchy?item=TASK-102");
      const dialog = page.getByRole("dialog", { name: "TASK-102" });
      await settled(dialog);
      await page.getByRole("heading", { name: "Activity" }).scrollIntoViewIfNeeded();
      await page.screenshot({
        path: `${SHOTS}/detail-activity-${label}.png`,
        animations: "disabled",
      });
      await ctx.close();
    }
  });
});
