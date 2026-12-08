import { act, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { toast as sonner } from "sonner";
import { describe, expect, it, vi } from "vitest";
import { useConnection } from "../data/hooks";
import { createMockDaemon } from "../mock/daemon";
import { SessionProvider } from "../state/session";
import { renderWithDaemon } from "../test/render";
import type { InboxFilter, Request } from "../types";
import { NeedsYou } from "./NeedsYou";
import { Review } from "./Review";

function Host(p: { initial?: string; connected?: boolean; onViewItem?: (k: string) => void }) {
  const [filter, setFilter] = useState<InboxFilter>("all");
  const [sel, setSel] = useState(p.initial ?? "");
  return (
    <NeedsYou
      filter={filter}
      selected={sel}
      connected={p.connected ?? true}
      onFilter={setFilter}
      onSelectRequest={setSel}
      onViewItem={p.onViewItem ?? vi.fn()}
      renderReview={(r) => <p>{`review:${r.id}`}</p>}
    />
  );
}

function ConnectedHost() {
  const { connected, retry } = useConnection();
  return (
    <>
      <Host connected={connected} />
      <button type="button" onClick={retry}>
        Reconnect stream
      </button>
    </>
  );
}

describe("NeedsYou inbox (§16.11)", () => {
  it("opening a request offers Back, and Back clears it", async () => {
    const { user } = renderWithDaemon(<Host />, { events: false });
    const list = await screen.findByRole("list", { name: "Needs you" });
    expect(screen.queryByRole("button", { name: "← Back" })).not.toBeInTheDocument();

    await user.click(within(list).getAllByRole("button", { name: /Waiting for your input/ })[0]!);
    const back = screen.getByRole("button", { name: "← Back" });
    await user.click(back);
    expect(screen.queryByRole("button", { name: "← Back" })).not.toBeInTheDocument();
  });

  it("pads the left inset on the list and the right inset on the detail pane at md and wider", async () => {
    renderWithDaemon(<Host />, { events: false });
    const listPane = (await screen.findByRole("list", { name: "Needs you" })).parentElement!;
    const reviewPane = screen.getByText("review:req_accept").parentElement!.parentElement!;
    // The 280px list column's right edge is interior at md+, so only the left inset applies there.
    expect(listPane).toHaveClass("pl-[max(0.75rem,env(safe-area-inset-left))]", "md:pr-3");
    // The column grows by the left inset so the 224px Segmented still fits (underscores: lightningcss drops calc() without spaces).
    expect(listPane).toHaveClass("md:w-[calc(280px_+_env(safe-area-inset-left))]");
    // The detail pane touches the right screen edge at md+ and the list on its left.
    expect(reviewPane).toHaveClass("pr-[max(1rem,env(safe-area-inset-right))]", "md:pl-4");
  });

  it("lists requests oldest first and shows the first one", async () => {
    const { user } = renderWithDaemon(<Host />, { events: false });
    const list = await screen.findByRole("list", { name: "Needs you" });
    // "all" now includes every open request, not just the HITL ones (2.2.5): 9 rows, none showing
    // a prompt — the row is the generic item/agent/"Waiting for your input" text (2.2.2).
    const rows = within(list).getAllByRole("button", { name: /Waiting for your input/ });
    expect(rows).toHaveLength(9);
    expect(rows[0]).toHaveTextContent("EPIC-12 · Authentication");
    expect(rows[0]).toHaveAttribute("aria-current", "true");
    expect(screen.queryByText("Which sync strategy?")).not.toBeInTheDocument();
    expect(screen.getByText("review:req_accept")).toBeInTheDocument();

    await user.click(screen.getByRole("radio", { name: "Approvals" }));
    const appRows = within(screen.getByRole("list", { name: "Needs you" })).getAllByRole("button", {
      name: /Waiting for your input/,
    });
    // accept_epic/accept_fix are approvals too (2026-09-26 epic-approval-lane)
    expect(appRows).toHaveLength(7);
    expect(appRows[0]).toHaveTextContent("EPIC-12 · Authentication");
  });

  it("filters questions and approvals and selects a row", async () => {
    const { user } = renderWithDaemon(<Host />, { events: false });
    await screen.findByRole("list", { name: "Needs you" });
    await user.click(screen.getByRole("radio", { name: "Questions" }));
    expect(
      within(screen.getByRole("list", { name: "Needs you" })).getAllByRole("button", {
        name: /Waiting for your input/,
      }),
    ).toHaveLength(2);
    await user.click(screen.getByRole("button", { name: /TASK-104/ }));
    expect(screen.getByText("review:req_q2")).toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: "Approvals" }));
    expect(
      within(screen.getByRole("list", { name: "Needs you" })).getAllByRole("button", {
        name: /Waiting for your input/,
      }),
    ).toHaveLength(7);
  });

  it("has a terminal button that opens the terminal; selecting a row alone never does", async () => {
    const d = createMockDaemon();
    const { user } = renderWithDaemon(<Host />, { daemon: d, events: false });
    await user.click(await screen.findByRole("radio", { name: "Questions" }));
    const questionsList = screen.getByRole("list", { name: "Needs you" });
    const icons = within(questionsList).getAllByRole("button", { name: "Open agent terminal" });
    // both questions have a live terminal_agent
    expect(icons).toHaveLength(2);
    await user.click(icons[0]!); // req_question, the oldest
    await waitFor(() =>
      expect(
        d.calls.some((c) => c.path === "/api/agents/offline-spike-orchestrator/terminal"),
      ).toBe(true),
    );
    expect(
      await screen.findByText("Opening terminal for offline-spike-orchestrator"),
    ).toBeInTheDocument();

    const before = d.calls.length;
    await user.click(screen.getByRole("radio", { name: "Approvals" }));
    const approvalsList = screen.getByRole("list", { name: "Needs you" });
    // Approvals with no terminal_agent (req_accept, oldest, before an
    // orchestrator binds it) show no icon at all (2.2.2).
    expect(
      within(approvalsList).queryAllByRole("button", { name: "Open agent terminal" }),
    ).toHaveLength(0);
    await user.click(
      within(approvalsList).getAllByRole("button", { name: /Waiting for your input/ })[0]!,
    );
    expect(screen.getByText("review:req_accept")).toBeInTheDocument();
    expect(d.calls.slice(before).some((c) => c.path.endsWith("/terminal"))).toBe(false);
  });

  it("keeps terminal actions and toasts inactive while disconnected", async () => {
    const d = createMockDaemon();
    const { user } = renderWithDaemon(<Host connected={false} />, { daemon: d, events: false });
    await user.click(await screen.findByRole("radio", { name: "Questions" }));
    const terminal = within(screen.getByRole("list", { name: "Needs you" })).getAllByRole(
      "button",
      { name: "Open agent terminal" },
    )[0]!;
    expect(terminal).toBeDisabled();
    await user.click(terminal);
    expect(d.calls.some((c) => c.path.endsWith("/terminal"))).toBe(false);
    expect(document.querySelector("[data-sonner-toast]")).toBeNull();
  });

  it.each([
    { failed: false, reconnect: false },
    { failed: true, reconnect: false },
    { failed: false, reconnect: true },
    { failed: true, reconnect: true },
  ])(
    "suppresses terminal completion after disconnect (failed: $failed, reconnect: $reconnect)",
    async ({ failed, reconnect }) => {
      const d = createMockDaemon();
      const route = "POST /api/agents/offline-spike-orchestrator/terminal";
      if (failed)
        d.override(route, {
          status: 409,
          body: { error: { code: "conflict", message: "Terminal unavailable." } },
        });
      const release = d.hold(route);
      const success = vi.spyOn(sonner, "success");
      const error = vi.spyOn(sonner, "error");
      const { user } = renderWithDaemon(<ConnectedHost />, { daemon: d });
      await user.click(await screen.findByRole("radio", { name: "Questions" }));
      await user.click(
        within(screen.getByRole("list", { name: "Needs you" })).getAllByRole("button", {
          name: "Open agent terminal",
        })[0]!,
      );
      act(() => d.disconnect());
      await waitFor(() =>
        expect(
          within(screen.getByRole("list", { name: "Needs you" })).getAllByRole("button", {
            name: "Open agent terminal",
          })[0],
        ).toBeDisabled(),
      );
      if (reconnect) {
        d.reconnect();
        await user.click(screen.getByRole("button", { name: "Reconnect stream" }));
        await waitFor(() =>
          expect(
            within(screen.getByRole("list", { name: "Needs you" })).getAllByRole("button", {
              name: "Open agent terminal",
            })[0],
          ).toBeEnabled(),
        );
      }
      await act(async () => {
        release();
      });
      await waitFor(() =>
        expect(
          d.calls.some((c) => c.path === "/api/agents/offline-spike-orchestrator/terminal"),
        ).toBe(true),
      );
      expect(success).not.toHaveBeenCalled();
      expect(error).not.toHaveBeenCalled();
      success.mockRestore();
      error.mockRestore();
    },
  );

  it("shows Already resolved for a request that closed", async () => {
    const d = createMockDaemon();
    const onViewItem = vi.fn();
    const { user } = renderWithDaemon(<Host initial="req_plan" onViewItem={onViewItem} />, {
      daemon: d,
    });
    expect(await screen.findByText("review:req_plan")).toBeInTheDocument();
    d.handle({
      method: "POST",
      url: "/api/requests/req_plan/approve",
      headers: { authorization: "Bearer mock-token" },
      body: {},
    });
    expect(await screen.findByText("Already resolved.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "View item" }));
    expect(onViewItem).toHaveBeenCalledWith("SPIKE-3");
  });

  it("shows the empty state", async () => {
    const d = createMockDaemon();
    d.db.requests = [];
    renderWithDaemon(<Host />, { daemon: d, events: false });
    await waitFor(() =>
      expect(screen.getAllByText("Nothing needs your attention.").length).toBeGreaterThan(0),
    );
  });
});

describe("NeedsYou in remote mode", () => {
  it("lists requests without the per-row terminal buttons", async () => {
    renderWithDaemon(
      <SessionProvider value={{ remote: true, signOut: () => {} }}>
        <Host />
      </SessionProvider>,
      { events: false },
    );
    expect(
      await within(await screen.findByRole("list", { name: "Needs you" })).findAllByRole(
        "listitem",
      ),
    ).not.toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Open agent terminal" })).not.toBeInTheDocument();
  });
});

describe("NeedsYou item-less requests (swarm_update, mcp_share)", () => {
  // The daemon sends item_key, item_title and root_key as "" for a request that belongs to no item.
  const itemless = (p: Pick<Request, "id" | "kind" | "prompt" | "created_at">): Request => ({
    is_hitl: false,
    agent_name: "swarm-updater",
    terminal_agent: null,
    item_key: "",
    item_title: "",
    root_key: "",
    artifact_id: null,
    artifact_revision: null,
    section_id: null,
    section_title: null,
    section_sha256: null,
    options: [],
    state: "open",
    confirmed: null,
    binding: null,
    response_text: null,
    responded_via: null,
    responded_at: null,
    native_pending: false,
    approval_evidence: null,
    ...p,
  });

  function setup() {
    const daemon = createMockDaemon();
    daemon.db.requests = [
      itemless({
        id: "req_update",
        kind: "swarm_update",
        prompt: "A newer Swarm is on main.",
        created_at: 1,
      }),
      itemless({
        id: "req_mcp",
        kind: "mcp_share",
        prompt: "Share the linear server with every agent.",
        created_at: 2,
      }),
    ];
    const ui = renderWithDaemon(
      <NeedsYou
        filter="all"
        selected=""
        connected
        onFilter={vi.fn()}
        onSelectRequest={vi.fn()}
        onViewItem={vi.fn()}
        renderReview={(r) => <Review request={r} connected />}
      />,
      { daemon, events: false },
    );
    return ui;
  }

  it("lists both kinds as distinct rows and offers Approve and Request changes on the open one", async () => {
    setup();
    const list = await screen.findByRole("list", { name: "Needs you" });
    const rows = within(list).getAllByRole("button", { name: /Waiting for your input/ });
    expect(rows).toHaveLength(2);
    // With no item to name, a row must not open with the empty "item · title" separator.
    for (const row of rows) expect(row.textContent).not.toMatch(/^\s*·/);
    expect(rows[0]!.textContent).not.toEqual(rows[1]!.textContent);

    const review = within(screen.getByRole("article"));
    expect(review.getByRole("button", { name: /^Approve/ })).toBeEnabled();
    expect(review.getByRole("button", { name: "Request changes" })).toBeEnabled();
    expect(review.getByText("A newer Swarm is on main.")).toBeInTheDocument();
  });

  it("approves an item-less request through the board's approve call", async () => {
    const { daemon, user } = setup();
    await user.click(
      within(await screen.findByRole("article")).getByRole("button", { name: /^Approve/ }),
    );
    await waitFor(() =>
      expect(daemon.calls.filter((c) => c.method === "POST").at(-1)).toMatchObject({
        path: "/api/requests/req_update/approve",
        body: { via: "board" },
      }),
    );
  });
});
