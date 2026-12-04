import { screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";
import { useQuery } from "../data/hooks";
import { qk } from "../data/queries";
import { createMockDaemon } from "../mock/daemon";
import { renderWithDaemon } from "../test/render";
import { ConnectedAssistants } from "./ConnectedAssistants";
import { Sheet } from "./Sheet";

const DAY = 86_400_000;

const open = (daemon = createMockDaemon()) => {
  const r = renderWithDaemon(<ConnectedAssistants onClose={() => {}} />, { daemon });
  return { ...r, daemon };
};

const row = async (name: string) =>
  (await screen.findByRole("button", { name: `Revoke ${name}` })).closest("li") as HTMLElement;

const calls = (daemon: ReturnType<typeof createMockDaemon>, method: string, path: string) =>
  daemon.calls.filter((c) => c.method === method && c.path === path);

// The app keeps the grants list for the Account menu count; this stands in for it.
function Host() {
  const [shown, setShown] = useState(false);
  const grants = useQuery(qk.grants, (api) => api.grants());
  return (
    <>
      <p>{grants.data ? `${grants.data.length} held` : "loading"}</p>
      <button type="button" onClick={() => setShown(true)}>
        Open assistants
      </button>
      {shown && <ConnectedAssistants onClose={() => setShown(false)} />}
    </>
  );
}

describe("Connected assistants list", () => {
  it("lists assistants and access tokens from the daemon, each with its permission badges", async () => {
    const daemon = createMockDaemon();
    daemon.db.grants.find((g) => g.id === "grt_pat")!.expires_at = Date.now() + 82 * DAY + 60_000;
    open(daemon);
    const muse = await row("Muse");
    expect(within(muse).getByText("muse.example")).toBeInTheDocument();
    expect(
      within(muse)
        .getAllByText(/^(Read|Write|Control|Approve|Admin)$/)
        .map((b) => b.textContent),
    ).toEqual(["Read", "Write", "Control", "Approve"]);
    const token = await row("ci-readonly");
    expect(within(token).getByText(/Expires in 82 d/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Access tokens" })).toBeInTheDocument();
  });

  it("says Never used for a grant that was never used, and marks an expired token", async () => {
    const daemon = createMockDaemon();
    daemon.db.grants.find((g) => g.id === "grt_pat")!.expires_at = Date.now() - 35 * DAY;
    open(daemon);
    expect(within(await row("Grok")).getByText(/Never used/)).toBeInTheDocument();
    expect(within(await row("ci-readonly")).getByText(/Expired 35 d ago/)).toBeInTheDocument();
  });

  it("hides the Access tokens section when there are no tokens", async () => {
    const daemon = createMockDaemon();
    daemon.db.grants = daemon.db.grants.filter((g) => g.kind === "oauth");
    open(daemon);
    await row("Claude");
    expect(screen.queryByRole("heading", { name: "Access tokens" })).not.toBeInTheDocument();
  });

  it("shows an empty state when nothing is connected", async () => {
    const daemon = createMockDaemon();
    daemon.db.grants = [];
    open(daemon);
    expect(await screen.findByText("No assistants connected")).toBeInTheDocument();
  });

  it("shows the reason and a way to try again when the list can't load, then loads it", async () => {
    const daemon = createMockDaemon();
    daemon.override("GET /api/auth/grants", {
      status: 503,
      body: { error: { code: "unavailable", message: "Swarm is offline." } },
    });
    const { user } = open(daemon);
    expect(
      await screen.findByText(/Couldn't load connected assistants: Swarm is offline\./),
    ).toBeInTheDocument();
    daemon.override("GET /api/auth/grants", () => ({ status: 200, body: { grants: [] } }));
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("No assistants connected")).toBeInTheDocument();
  });
});

describe("Fresh grants", () => {
  it("loads the grants again when the sheet opens, even when the account menu already holds a list", async () => {
    const daemon = createMockDaemon();
    const { user } = renderWithDaemon(<Host />, { daemon });
    await screen.findByText(`${daemon.db.grants.length} held`);
    const added = { ...daemon.db.grants[0]!, id: "grt_new", name: "Zed", created_at: Date.now() };
    daemon.db.grants.push(added);
    await user.click(screen.getByRole("button", { name: "Open assistants" }));
    expect(await screen.findByRole("button", { name: "Revoke Zed" })).toBeInTheDocument();
  });
});

describe("Changing permissions", () => {
  it("saves the new permissions with a PATCH, updates the badges and confirms with a toast", async () => {
    const { user, daemon } = open();
    const muse = await row("Muse");
    await user.click(within(muse).getByRole("button", { name: "Change permissions for Muse" }));
    const panel = await screen.findByRole("group", { name: "What Muse can do" });
    const save = screen.getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();
    await user.click(within(panel).getByRole("checkbox", { name: "Admin" }));
    expect(save).toBeEnabled();
    await user.click(save);
    expect(await screen.findByText("Muse's permissions changed")).toBeInTheDocument();
    expect(calls(daemon, "PATCH", "/api/auth/grants/grt_muse")[0]?.body).toEqual({
      scopes: ["read", "write", "control", "approve", "admin"],
    });
    const after = await row("Muse");
    expect(within(after).getByText("Admin")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "What Muse can do" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change permissions for Muse" })).toHaveFocus();
  });

  it("cancels without calling the API", async () => {
    const { user, daemon } = open();
    const claude = await row("Claude");
    await user.click(within(claude).getByRole("button", { name: "Change permissions for Claude" }));
    await user.click(
      within(await screen.findByRole("group", { name: "What Claude can do" })).getByRole(
        "checkbox",
        { name: "Approve" },
      ),
    );
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("group", { name: "What Claude can do" })).not.toBeInTheDocument();
    expect(calls(daemon, "PATCH", "/api/auth/grants/grt_claude")).toHaveLength(0);
    expect(within(await row("Claude")).queryByText("Approve")).not.toBeInTheDocument();
  });

  it("keeps the panel open and says why when saving fails", async () => {
    const daemon = createMockDaemon();
    daemon.override("PATCH /api/auth/grants/grt_muse", {
      status: 503,
      body: { error: { code: "unavailable", message: "Swarm is offline." } },
    });
    const { user } = open(daemon);
    await user.click(
      within(await row("Muse")).getByRole("button", { name: "Change permissions for Muse" }),
    );
    await user.click(
      within(await screen.findByRole("group", { name: "What Muse can do" })).getByRole("checkbox", {
        name: "Admin",
      }),
    );
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/Couldn't save: Swarm is offline\./)).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "What Muse can do" })).toBeInTheDocument();
  });

  it("closes the Change panel on Escape and leaves the sheet open", async () => {
    const { user } = open();
    await user.click(
      within(await row("Muse")).getByRole("button", { name: "Change permissions for Muse" }),
    );
    await screen.findByRole("group", { name: "What Muse can do" });
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("group", { name: "What Muse can do" })).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "Connected assistants" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change permissions for Muse" })).toHaveFocus();
  });

  it("keeps unsaved ticks when the grants reload while the panel is open", async () => {
    const { user } = open();
    await user.click(
      within(await row("Muse")).getByRole("button", { name: "Change permissions for Muse" }),
    );
    const panel = await screen.findByRole("group", { name: "What Muse can do" });
    await user.click(within(panel).getByRole("checkbox", { name: "Admin" }));
    // Revoking another row reloads the grants list under the open panel.
    await user.click(within(await row("Claude")).getByRole("button", { name: "Revoke Claude" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Revoke" }),
    );
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Revoke Claude" })).not.toBeInTheDocument(),
    );
    expect(
      within(screen.getByRole("group", { name: "What Muse can do" })).getByRole("checkbox", {
        name: "Admin",
      }),
    ).toBeChecked();
  });

  it("moves keyboard focus into the panel when Change opens it", async () => {
    const { user } = open();
    const change = within(await row("Muse")).getByRole("button", {
      name: "Change permissions for Muse",
    });
    change.focus();
    await user.keyboard("{Enter}");
    const panel = await screen.findByRole("group", { name: "What Muse can do" });
    await waitFor(() => expect(panel).toContainElement(document.activeElement as HTMLElement));
  });

  it("moves focus into the newly opened panel when Change is pressed on a row above the open one", async () => {
    const { user } = open();
    const claude = await row("Claude");
    const muse = await row("Muse");
    // the case needs the row that closes below the row that opens
    expect(claude.compareDocumentPosition(muse) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await user.click(within(muse).getByRole("button", { name: "Change permissions for Muse" }));
    await screen.findByRole("group", { name: "What Muse can do" });
    await user.click(within(claude).getByRole("button", { name: "Change permissions for Claude" }));
    const panel = await screen.findByRole("group", { name: "What Claude can do" });
    expect(screen.queryByRole("group", { name: "What Muse can do" })).not.toBeInTheDocument();
    await waitFor(() => expect(panel).toContainElement(document.activeElement as HTMLElement));
  });

  it("never points aria-controls at an element that isn't there", async () => {
    open();
    const change = within(await row("Muse")).getByRole("button", {
      name: "Change permissions for Muse",
    });
    const id = change.getAttribute("aria-controls");
    expect(id === null || document.getElementById(id) !== null).toBe(true);
  });

  it("has one Change panel open at a time", async () => {
    const { user } = open();
    await user.click(
      within(await row("Muse")).getByRole("button", { name: "Change permissions for Muse" }),
    );
    await user.click(
      within(await row("Claude")).getByRole("button", { name: "Change permissions for Claude" }),
    );
    expect(screen.queryByRole("group", { name: "What Muse can do" })).not.toBeInTheDocument();
    expect(await screen.findByRole("group", { name: "What Claude can do" })).toBeInTheDocument();
  });
});

describe("Revoking", () => {
  it("asks first, then deletes the grant, removes the row and confirms with a toast", async () => {
    const { user, daemon } = open();
    await user.click(within(await row("Claude")).getByRole("button", { name: "Revoke Claude" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Revoke Claude?" });
    expect(calls(daemon, "DELETE", "/api/auth/grants/grt_claude")).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Revoke" }));
    expect(await screen.findByText("Claude revoked")).toBeInTheDocument();
    expect(calls(daemon, "DELETE", "/api/auth/grants/grt_claude")).toHaveLength(1);
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Revoke Claude" })).not.toBeInTheDocument(),
    );
    expect(screen.getByRole("button", { name: "Revoke Muse" })).toBeInTheDocument();
  });

  it("moves focus to the next row's Revoke after a revoke, and to this sheet's Close button when none is left", async () => {
    const daemon = createMockDaemon();
    daemon.db.grants = daemon.db.grants.filter((g) => g.id === "grt_claude" || g.id === "grt_muse");
    // Another sheet is open behind this one: focus must not land on it.
    const { user } = renderWithDaemon(
      <>
        <Sheet modal={false} title="Item detail" onClose={() => {}}>
          <p>Behind</p>
        </Sheet>
        <ConnectedAssistants onClose={() => {}} />
      </>,
      { daemon },
    );
    const confirm = async (name: string) => {
      await user.click(within(await row(name)).getByRole("button", { name: `Revoke ${name}` }));
      await user.click(
        within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Revoke" }),
      );
    };
    await confirm("Claude");
    await waitFor(() => expect(screen.getByRole("button", { name: "Revoke Muse" })).toHaveFocus());
    await confirm("Muse");
    // A visible control inside this sheet (not the one behind it), so a keyboard user sees where they are.
    await waitFor(() =>
      expect(
        within(screen.getByRole("dialog", { name: "Connected assistants" })).getByRole("button", {
          name: "Close",
        }),
      ).toHaveFocus(),
    );
  });

  it("does nothing when the confirmation is cancelled", async () => {
    const { user, daemon } = open();
    await user.click(within(await row("Muse")).getByRole("button", { name: "Revoke Muse" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }),
    );
    expect(calls(daemon, "DELETE", "/api/auth/grants/grt_muse")).toHaveLength(0);
    expect(screen.getByRole("button", { name: "Revoke Muse" })).toBeInTheDocument();
  });

  it("keeps the row and shows the reason in a toast when revoking fails", async () => {
    const daemon = createMockDaemon();
    daemon.override("DELETE /api/auth/grants/grt_muse", {
      status: 503,
      body: { error: { code: "unavailable", message: "Swarm is offline." } },
    });
    const { user } = open(daemon);
    await user.click(within(await row("Muse")).getByRole("button", { name: "Revoke Muse" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Revoke" }),
    );
    expect(await screen.findByText("Swarm is offline.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Revoke Muse" })).toBeInTheDocument();
  });

  it("words the confirmation for a token differently from an assistant", async () => {
    const { user } = open();
    await user.click(
      within(await row("ci-readonly")).getByRole("button", { name: "Revoke ci-readonly" }),
    );
    const dialog = await screen.findByRole("alertdialog", { name: "Revoke ci-readonly?" });
    expect(dialog).toHaveAccessibleDescription(/Anything using this token stops working/);
  });
});
