import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import Root from "../App";
import { createApi } from "../api";
import { A } from "../copy";
import {
  ALLOWED,
  AUTHORIZE_QUERY,
  CLAUDE,
  DENIED,
  type FakeInfo,
  fakeOAuth,
  oauthError,
} from "../test/oauthFake";
import { Authorize } from "./Authorize";

function setup(o: Parameters<typeof fakeOAuth>[0] = {}, search = `?${AUTHORIZE_QUERY}`) {
  const server = fakeOAuth(o);
  const navigate = vi.fn();
  const api = createApi({ fetchFn: server.fetchFn });
  render(<Authorize api={api} search={search} navigate={navigate} />);
  return { server, navigate };
}

describe("Authorize: loading the request", () => {
  it("asks the daemon about the request in the URL, without the state value", async () => {
    const { server } = setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    const [info] = server.calls("GET", "/oauth/authorize/info");
    expect(Object.fromEntries(info?.query ?? [])).toEqual({
      client_id: "client-1",
      redirect_uri: "https://claude.ai/api/mcp/auth_callback",
      response_type: "code",
      code_challenge: "challenge-abc",
      code_challenge_method: "S256",
      resource: "https://board.example/assistant/mcp",
    });
  });

  it("names the asking assistant on the consent card when signed in", async () => {
    setup({ info: { ...CLAUDE, client_name: "Muse" } satisfies FakeInfo });
    expect(await screen.findByRole("heading", { name: A.connectTitle("Muse") })).toBeVisible();
  });

  it.each([
    ["an unknown client", oauthError(400, "invalid_client"), A.badClientBody],
    ["a missing PKCE challenge", oauthError(400, "invalid_request"), A.badClientBody],
    ["a redirect that isn't registered", oauthError(400, "invalid_redirect"), A.badRedirectBody],
  ])(
    "shows the link-can't-be-used card for %s and sends the user nowhere",
    async (_, info, body) => {
      const { server, navigate } = setup({ info });
      expect(await screen.findByRole("heading", { name: A.unusableTitle })).toBeVisible();
      expect(screen.getByText(body)).toBeVisible();
      expect(screen.getByRole("link", { name: A.openBoard })).toHaveAttribute("href", "/");
      expect(navigate).not.toHaveBeenCalled();
      expect(server.calls("POST", "/oauth/authorize/decision")).toHaveLength(0);
    },
  );

  it("says the Mac is offline, not that the assistant is unknown, when the daemon can't be reached", async () => {
    const api = createApi({
      fetchFn: (() => Promise.reject(new TypeError("Failed to fetch"))) as typeof fetch,
    });
    render(<Authorize api={api} search={`?${AUTHORIZE_QUERY}`} navigate={vi.fn()} />);
    expect(await screen.findByText(A.offline)).toBeVisible();
    expect(screen.queryByText(A.badClientBody)).toBeNull();
  });

  it.each([
    ["offline relay", oauthError(503, "offline")],
    ["server error", oauthError(500, "internal")],
  ])("says the Mac is offline for a %s on the info request", async (_, info) => {
    setup({ info });
    expect(await screen.findByText(A.offline)).toBeVisible();
    expect(screen.queryByText(A.badClientBody)).toBeNull();
    expect(screen.queryByText(A.badRedirectBody)).toBeNull();
    // The link is fine, so the card must not blame it.
    expect(screen.queryByRole("heading", { name: A.unusableTitle })).toBeNull();
    expect(screen.queryByText(A.badClientHint)).toBeNull();
    expect(screen.getByRole("heading", { name: A.offlineTitle })).toBeVisible();
  });

  it("rejects a bad request before asking for a sign-in", async () => {
    setup({ signedIn: false, info: oauthError(400, "invalid_client") });
    expect(await screen.findByRole("heading", { name: A.unusableTitle })).toBeVisible();
    expect(screen.queryByLabelText("Password")).toBeNull();
  });
});

describe("Authorize: focus and sessions", () => {
  it("moves focus to the consent card's heading once it loads", async () => {
    setup();
    expect(await screen.findByRole("heading", { name: A.connectTitle("Claude") })).toHaveFocus();
  });

  it("moves focus to the heading of an end card, too", async () => {
    setup({ info: oauthError(400, "invalid_client") });
    const heading = await screen.findByRole("heading", { name: A.unusableTitle });
    await waitFor(() => expect(heading).toHaveFocus()); // the effect runs after the unbatched state update commits
  });

  it("moves focus to the heading after Deny shows the closing card", async () => {
    setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(screen.getByRole("button", { name: A.deny }));
    expect(await screen.findByRole("heading", { name: A.deniedTitle("Claude") })).toHaveFocus();
  });

  it("asks for a sign-in on this Mac, where /api/auth/me says authenticated without a cookie", async () => {
    setup({ origin: "local", signedIn: false });
    expect(await screen.findByLabelText("Password")).toBeVisible();
    expect(screen.queryByRole("heading", { name: A.connectTitle("Claude") })).toBeNull();
  });
});

describe("Root at /oauth/authorize", () => {
  it("shows the authorize screen instead of loading the board", async () => {
    const server = fakeOAuth();
    vi.stubGlobal("fetch", server.fetchFn);
    window.history.replaceState(null, "", `/oauth/authorize?${AUTHORIZE_QUERY}`);
    render(<Root />);
    expect(await screen.findByRole("heading", { name: A.connectTitle("Claude") })).toBeVisible();
    await waitFor(() => expect(server.calls("GET", "/oauth/authorize/info")).toHaveLength(1));
    expect(server.state.calls.some((c) => c.path.startsWith("/api/items"))).toBe(false);
  });
});

const tick = (name: string) => screen.getByRole("checkbox", { name });
const decision = (server: ReturnType<typeof fakeOAuth>) =>
  server.calls("POST", "/oauth/authorize/decision").at(-1)?.body as Record<string, unknown>;
const offline = () =>
  new Response(JSON.stringify({ error: "offline", message: "Swarm is offline" }), {
    status: 503,
    headers: { "Content-Type": "application/json" },
  });

describe("Authorize: the consent card", () => {
  it("starts with Read locked on, Write and Control on, Approve and Admin off, with the warnings showing", async () => {
    setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    expect(tick(A.scopes.read.name)).toBeChecked();
    expect(tick(A.scopes.read.name)).toBeDisabled();
    expect(tick(A.scopes.write.name)).toBeChecked();
    expect(tick(A.scopes.control.name)).toBeChecked();
    expect(tick(A.scopes.approve.name)).not.toBeChecked();
    expect(tick(A.scopes.admin.name)).not.toBeChecked();
    expect(screen.getByText(A.scopes.approve.warning)).toBeVisible();
    expect(screen.getByText(A.scopes.admin.warning)).toBeVisible();
    expect(tick(A.scopes.approve.name)).toHaveAccessibleDescription(
      expect.stringContaining(A.scopes.approve.warning),
    );
  });

  it("says which account is granting, where the user goes back to, and what Write and Control imply", async () => {
    setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    expect(screen.getByText(A.signedInAs("me@example.com"))).toBeVisible();
    expect(screen.getByText("claude.ai")).toBeVisible();
    expect(screen.getByText(A.footnote("Claude"))).toBeVisible();
  });

  it.each([
    ["localhost", "this-computer", A.hostThisComputer],
    ["cursor://", "your-device", A.hostYourDevice],
  ] as const)("marks a %s return as %s", async (host, note, label) => {
    setup({ info: { ...CLAUDE, redirect_host: host, redirect_host_note: note } });
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    expect(screen.getByText(host)).toBeVisible();
    expect(screen.getByText(label)).toBeVisible();
  });

  it("Allow posts the request, the state and the ticked scopes, Read included", async () => {
    const { server, navigate } = setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(tick(A.scopes.approve.name));
    await user.click(tick(A.scopes.write.name));
    await user.click(screen.getByRole("button", { name: A.allow }));
    await screen.findByRole("heading", { name: A.connectedTitle("Claude") });
    expect(decision(server)).toEqual({
      client_id: "client-1",
      redirect_uri: "https://claude.ai/api/mcp/auth_callback",
      response_type: "code",
      code_challenge: "challenge-abc",
      code_challenge_method: "S256",
      resource: "https://board.example/assistant/mcp",
      state: "state-xyz",
      allow: true,
      scopes: ["read", "control", "approve"],
    });
    expect(navigate).toHaveBeenCalledExactlyOnceWith(ALLOWED);
  });

  it("Allow with every extra permission off still grants Read", async () => {
    const { server } = setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(tick(A.scopes.write.name));
    await user.click(tick(A.scopes.control.name));
    await user.click(screen.getByRole("button", { name: A.allow }));
    await screen.findByRole("heading", { name: A.connectedTitle("Claude") });
    expect(decision(server).scopes).toEqual(["read"]);
  });

  it("clicking a permission's text ticks it, but Read can't be unticked", async () => {
    setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(screen.getByText(A.scopes.admin.line));
    expect(tick(A.scopes.admin.name)).toBeChecked();
    await user.click(screen.getByText(A.scopes.read.line));
    expect(tick(A.scopes.read.name)).toBeChecked();
  });

  it("Deny posts no scopes, follows the access_denied redirect and says so", async () => {
    const { server, navigate } = setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(screen.getByRole("button", { name: A.deny }));
    expect(await screen.findByRole("heading", { name: A.deniedTitle("Claude") })).toBeVisible();
    expect(decision(server)).toMatchObject({ allow: false, scopes: [] });
    expect(navigate).toHaveBeenCalledExactlyOnceWith(DENIED);
    await user.click(screen.getByRole("link", { name: A.openBoard }));
    await user.click(screen.getByRole("button", { name: A.backTo("Claude") }));
    expect(navigate).toHaveBeenLastCalledWith(DENIED);
  });

  it("after Allow, 'Back to' repeats the same redirect and the board link stays", async () => {
    const { navigate } = setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(screen.getByRole("button", { name: A.allow }));
    await screen.findByRole("heading", { name: A.connectedTitle("Claude") });
    expect(screen.getByText(A.connectedBody("Claude"))).toBeVisible();
    expect(screen.getByRole("link", { name: A.openBoard })).toHaveAttribute("href", "/");
    await user.click(screen.getByRole("button", { name: A.backTo("Claude") }));
    expect(navigate).toHaveBeenCalledTimes(2);
    expect(navigate).toHaveBeenLastCalledWith(ALLOWED);
  });

  it("disables both buttons and goes nowhere until the daemon answers", async () => {
    let answer: (r: Response) => void = () => {};
    const { navigate } = setup({
      decision: () => new Promise<Response>((r) => (answer = r)),
    });
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(screen.getByRole("button", { name: A.allow }));
    expect(await screen.findByRole("button", { name: A.connecting })).toBeDisabled();
    expect(screen.getByRole("button", { name: A.deny })).toBeDisabled();
    expect(navigate).not.toHaveBeenCalled();
    answer(new Response(JSON.stringify({ redirect: ALLOWED }), { status: 200 }));
    await screen.findByRole("heading", { name: A.connectedTitle("Claude") });
  });

  it("keeps the card and the picks when the Mac is offline, and a retry works", async () => {
    let up = false;
    const { server, navigate } = setup({
      decision: () =>
        up ? new Response(JSON.stringify({ redirect: ALLOWED }), { status: 200 }) : offline(),
    });
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(tick(A.scopes.admin.name));
    await user.click(screen.getByRole("button", { name: A.allow }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(A.couldntConnect("Claude"));
    expect(alert).toHaveTextContent(A.offline);
    expect(navigate).not.toHaveBeenCalled();
    expect(tick(A.scopes.admin.name)).toBeChecked();
    expect(screen.getByRole("button", { name: A.allow })).toBeEnabled();
    up = true;
    await user.click(screen.getByRole("button", { name: A.allow }));
    await screen.findByRole("heading", { name: A.connectedTitle("Claude") });
    expect(decision(server).scopes).toEqual(["read", "write", "control", "admin"]);
  });

  it("shows the daemon's own reason when the decision is refused", async () => {
    setup({
      decision: () =>
        new Response(
          JSON.stringify({ error: "invalid_scope", error_description: "Unknown permission." }),
          { status: 400 },
        ),
    });
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(screen.getByRole("button", { name: A.allow }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Unknown permission.");
  });
});

describe("Authorize: signing in", () => {
  const signIn = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.clear(screen.getByLabelText("Email"));
    await user.type(screen.getByLabelText("Email"), "me@example.com");
    await user.type(screen.getByLabelText("Password"), "correct-horse-battery");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
  };

  it("asks a signed-out user to sign in, naming the assistant, then shows the consent card", async () => {
    const { server } = setup({ signedIn: false });
    const user = userEvent.setup();
    expect(await screen.findByLabelText("Password")).toBeVisible();
    expect(screen.getByText("Claude")).toBeVisible();
    expect(screen.queryByRole("heading", { name: A.connectTitle("Claude") })).toBeNull();
    await signIn(user);
    expect(await screen.findByRole("heading", { name: A.connectTitle("Claude") })).toBeVisible();
    expect(screen.getByText(A.signedInAs("me@example.com"))).toBeVisible();
    expect(server.calls("POST", "/oauth/authorize/decision")).toHaveLength(0);
  });

  it("returns to sign-in with a notice when the session ran out, and keeps the picks", async () => {
    const { server, navigate } = setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(tick(A.scopes.approve.name));
    await user.click(tick(A.scopes.control.name));
    server.expire();
    await user.click(screen.getByRole("button", { name: A.allow }));
    expect(await screen.findByRole("status")).toHaveTextContent(A.ranOutTitle);
    expect(screen.getByRole("status")).toHaveTextContent(A.ranOutBody("Claude"));
    expect(screen.getByLabelText("Email")).toHaveValue("me@example.com");
    expect(navigate).not.toHaveBeenCalled();

    await signIn(user);
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(tick(A.scopes.approve.name)).toBeChecked();
    expect(tick(A.scopes.control.name)).not.toBeChecked();

    await user.click(screen.getByRole("button", { name: A.allow }));
    await screen.findByRole("heading", { name: A.connectedTitle("Claude") });
    expect(decision(server).scopes).toEqual(["read", "write", "approve"]);
    expect(navigate).toHaveBeenCalledExactlyOnceWith(ALLOWED);
  });

  it("keeps the picks when Deny is pressed after the session ran out", async () => {
    const { server } = setup();
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    await user.click(tick(A.scopes.admin.name));
    server.expire();
    await user.click(screen.getByRole("button", { name: A.deny }));
    await screen.findByRole("status");
    await signIn(user);
    await screen.findByRole("heading", { name: A.connectTitle("Claude") });
    expect(tick(A.scopes.admin.name)).toBeChecked();
  });
});
