import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import Root from "../App";
import { createApi } from "../api";
import { A } from "../copy";
import { AUTHORIZE_QUERY, CLAUDE, type FakeInfo, fakeOAuth, oauthError } from "../test/oauthFake";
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

  it("shows the same card when the daemon can't be reached", async () => {
    const api = createApi({
      fetchFn: (() => Promise.reject(new TypeError("Failed to fetch"))) as typeof fetch,
    });
    render(<Authorize api={api} search={`?${AUTHORIZE_QUERY}`} navigate={vi.fn()} />);
    expect(await screen.findByRole("heading", { name: A.unusableTitle })).toBeVisible();
  });

  it("rejects a bad request before asking for a sign-in", async () => {
    setup({ signedIn: false, info: oauthError(400, "invalid_client") });
    expect(await screen.findByRole("heading", { name: A.unusableTitle })).toBeVisible();
    expect(screen.queryByLabelText("Password")).toBeNull();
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
