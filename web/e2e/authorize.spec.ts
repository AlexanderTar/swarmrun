import { mkdirSync } from "node:fs";
import { expect, type Page, type Route, test } from "@playwright/test";
import { noHorizontalOverflow } from "./helpers";

// /oauth/authorize is answered by the daemon, not the mock board, so each test plays the daemon's
// /api/auth/* and /oauth/authorize/* routes itself. The hand-off redirect uses a custom scheme, as
// Cursor's does: the browser stays on the page, like the card the user sees when an app opens.
const QUERY = new URLSearchParams({
  client_id: "client-1",
  redirect_uri: "https://claude.ai/api/mcp/auth_callback",
  response_type: "code",
  code_challenge: "challenge-abc",
  code_challenge_method: "S256",
  resource: "https://board.example/assistant/mcp",
  state: "state-xyz",
}).toString();
const CLAUDE = {
  client_name: "Claude",
  redirect_host: "claude.ai",
  redirect_host_note: "",
  scopes: ["read", "write", "control"],
};
const BACK = "swarm-mock://callback";

interface Daemon {
  signedIn?: boolean;
  info?: object;
  /** The daemon refuses the request with this OAuth error code (a 400). */
  infoError?: string;
  /** The Mac can't be reached: the relay answers the info request with a 503. */
  infoOffline?: boolean;
  decision?: (route: Route, signedIn: () => boolean) => Promise<void> | void;
  loginFails?: boolean;
}

async function daemon(page: Page, o: Daemon = {}) {
  let signedIn = o.signedIn ?? true;
  const json = (route: Route, body: object, status = 200) =>
    route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route("**/api/auth/me", (r) =>
    json(r, {
      origin: "tunnel",
      authenticated: signedIn,
      ...(signedIn && { email: "me@example.com" }),
    }),
  );
  await page.route("**/api/auth/login", (r) => {
    if (o.loginFails)
      return json(r, { error: { code: "unauthorized", message: "Wrong email or password." } }, 401);
    signedIn = true;
    return r.fulfill({ status: 204 });
  });
  await page.route("**/oauth/authorize/info*", (r) =>
    o.infoOffline
      ? json(r, { error: "offline", error_description: "Swarm is offline" }, 503)
      : o.infoError
        ? json(r, { error: o.infoError, error_description: "x" }, 400)
        : json(r, o.info ?? CLAUDE),
  );
  await page.route("**/oauth/authorize/decision", async (r) => {
    if (o.decision) return o.decision(r, () => signedIn);
    const { allow } = r.request().postDataJSON() as { allow: boolean };
    return json(r, { redirect: `${BACK}?${allow ? "code=swc_1" : "error=access_denied"}` });
  });
}

const open = (page: Page) => page.goto(`/oauth/authorize?${QUERY}`);

test("a signed-out user signs in and lands on the consent card", async ({ page }) => {
  await daemon(page, { signedIn: false });
  await open(page);
  await expect(page.getByText("wants to connect to Swarm", { exact: false })).toBeVisible();
  await page.getByLabel("Email").fill("me@example.com");
  await page.getByLabel("Password").fill("correct-horse-battery");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Connect Claude to Swarm" })).toBeVisible();
});

test("the consent card fits the screen and Allow connects", async ({ page }) => {
  await daemon(page);
  await open(page);
  await expect(page.getByRole("heading", { name: "Connect Claude to Swarm" })).toBeVisible();
  await noHorizontalOverflow(page);
  const allow = (await page.getByRole("button", { name: "Allow" }).boundingBox())!;
  const deny = (await page.getByRole("button", { name: "Deny" }).boundingBox())!;
  if ((page.viewportSize()?.width ?? 0) < 640) {
    // Stacked full width with Allow on top, like the AlertDialog footer.
    expect(allow.y + allow.height).toBeLessThanOrEqual(deny.y);
    expect(Math.round(allow.width)).toBe(Math.round(deny.width));
  } else {
    // A right-aligned row with Deny first.
    expect(deny.x + deny.width).toBeLessThanOrEqual(allow.x);
    expect(Math.round(allow.y)).toBe(Math.round(deny.y));
  }
  await page.getByRole("button", { name: "Allow" }).click();
  await expect(page.getByRole("heading", { name: "Claude is connected" })).toBeVisible();
  await noHorizontalOverflow(page);
});

test("an unregistered redirect shows the link-can't-be-used card", async ({ page }) => {
  await daemon(page, { infoError: "invalid_redirect" });
  await open(page);
  await expect(page.getByRole("heading", { name: "This link can't be used" })).toBeVisible();
  await noHorizontalOverflow(page);
});

// Renders for review: `SWARM_SHOTS=<dir> pnpm exec playwright test authorize --project=mock`.
// Every state at phone (390) and desktop (1280) width, 2x like the design renders.
const SHOTS = process.env.SWARM_SHOTS;
const MUSE = {
  client_name: "Muse",
  redirect_host: "muse.example",
  redirect_host_note: "",
  scopes: ["read", "write", "control"],
};
const CODE = {
  ...CLAUDE,
  client_name: "Claude Code",
  redirect_host: "localhost",
  redirect_host_note: "this-computer",
};
const signedOut = (page: Page) => page.getByLabel("Password").waitFor();
const consent = (page: Page, name = "Claude") =>
  page.getByRole("heading", { name: `Connect ${name} to Swarm` }).waitFor();

const STATES: Record<string, { daemon: Daemon; steps: (page: Page) => Promise<void> }> = {
  signin: { daemon: { signedIn: false }, steps: signedOut },
  "signin-error": {
    daemon: { signedIn: false, loginFails: true },
    steps: async (page) => {
      await signedOut(page);
      await page.getByLabel("Email").fill("me@example.com");
      await page.getByLabel("Password").fill("wrong-password");
      await page.getByRole("button", { name: "Sign in" }).click();
      await page.getByRole("alert").waitFor();
    },
  },
  "signin-expired": {
    daemon: {
      decision: (r) =>
        r.fulfill({
          status: 401,
          contentType: "application/json",
          body: JSON.stringify({
            error: "login_required",
            error_description: "Sign in to Swarm first.",
          }),
        }),
    },
    steps: async (page) => {
      await consent(page);
      await page.getByRole("button", { name: "Allow" }).click();
      await page.getByRole("status").waitFor();
    },
  },
  consent: { daemon: {}, steps: (page) => consent(page) },
  "consent-approve": {
    daemon: { info: MUSE },
    steps: async (page) => {
      await consent(page, "Muse");
      await page.getByRole("checkbox", { name: "Approve" }).click();
    },
  },
  "consent-loopback": { daemon: { info: CODE }, steps: (page) => consent(page, "Claude Code") },
  "consent-pending": {
    daemon: { decision: () => new Promise<void>(() => {}) },
    steps: async (page) => {
      await consent(page);
      await page.getByRole("button", { name: "Allow" }).click();
      await page.getByRole("button", { name: "Connecting…" }).waitFor();
    },
  },
  "consent-error": {
    daemon: {
      decision: (r) =>
        r.fulfill({
          status: 503,
          contentType: "application/json",
          body: JSON.stringify({ error: "offline", message: "Swarm is offline" }),
        }),
    },
    steps: async (page) => {
      await consent(page);
      await page.getByRole("button", { name: "Allow" }).click();
      await page.getByRole("alert").waitFor();
    },
  },
  "invalid-redirect": {
    daemon: { infoError: "invalid_redirect" },
    steps: (page) => page.getByRole("heading", { name: "This link can't be used" }).waitFor(),
  },
  "invalid-client": {
    daemon: { infoError: "invalid_client" },
    steps: (page) => page.getByRole("heading", { name: "This link can't be used" }).waitFor(),
  },
  unreachable: {
    daemon: { infoOffline: true },
    steps: (page) => page.getByRole("heading", { name: "Can't reach Swarm" }).waitFor(),
  },
  denied: {
    daemon: {},
    steps: async (page) => {
      await consent(page);
      await page.getByRole("button", { name: "Deny" }).click();
      await page.getByRole("heading", { name: "Claude wasn't connected" }).waitFor();
    },
  },
  success: {
    daemon: {},
    steps: async (page) => {
      await consent(page);
      await page.getByRole("button", { name: "Allow" }).click();
      await page.getByRole("heading", { name: "Claude is connected" }).waitFor();
    },
  },
};

test.describe("renders", () => {
  test.skip(!SHOTS, "set SWARM_SHOTS=<dir> to capture renders");
  for (const [name, s] of Object.entries(STATES)) {
    test(`capture ${name}`, async ({ browser, baseURL }) => {
      mkdirSync(SHOTS as string, { recursive: true });
      for (const [label, width, height] of [
        ["phone", 390, 844],
        ["desktop", 1280, 800],
      ] as const) {
        const ctx = await browser.newContext({
          baseURL,
          viewport: { width, height },
          deviceScaleFactor: 2,
        });
        const page = await ctx.newPage();
        await daemon(page, s.daemon);
        await open(page);
        await s.steps(page);
        await page.screenshot({
          path: `${SHOTS}/${name}-${label}.png`,
          animations: "disabled",
          fullPage: true,
        });
        await ctx.close();
      }
    });
  }
});
