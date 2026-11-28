import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act, render, screen, waitFor } from "@testing-library/react";
import { toast as sonner } from "sonner";
import { describe, expect, it, vi } from "vitest";
import { App } from "../App";
import { renderWithDaemon } from "../test/render";
import { Sheet } from "./Sheet";
import { Toaster } from "./Toast";
import { Select, SelectTrigger, SelectValue } from "./ui/select";

// Below md every control is 44 px; classes at md and up stay as they were (DS "Mobile / touch").
describe("touch primitives (max-md 44 px)", () => {
  it("SelectTrigger is 44 px below md for both sizes", () => {
    render(
      <Select>
        <SelectTrigger aria-label="t">
          <SelectValue />
        </SelectTrigger>
      </Select>,
    );
    const cls = screen.getByRole("combobox", { name: "t" }).className;
    expect(cls).toContain("data-[size=default]:h-8");
    expect(cls).toContain("max-md:data-[size=default]:h-11");
    expect(cls).toContain("max-md:data-[size=sm]:h-11");
  });
});

describe("responsive shell", () => {
  it("uses the dynamic viewport height and covers the notch", () => {
    const { container } = renderWithDaemon(<App />, { events: false });
    expect(container.firstElementChild).toHaveClass("h-dvh");
    expect(container.firstElementChild).not.toHaveClass("h-screen");
    expect(readFileSync(join(process.cwd(), "index.html"), "utf8")).toContain("viewport-fit=cover");
  });

  it("pads the header by the safe-area insets", () => {
    renderWithDaemon(<App />, { events: false });
    const cls = screen.getByRole("banner").className;
    expect(cls).toContain("pt-[max(0.5rem,env(safe-area-inset-top))]");
    expect(cls).toContain("pl-[max(1rem,env(safe-area-inset-left))]");
    expect(cls).toContain("pr-[max(1rem,env(safe-area-inset-right))]");
  });

  it("pads the sheet footer by the bottom inset", () => {
    render(
      <Sheet title="T" onClose={() => {}} footer={<span>f</span>}>
        body
      </Sheet>,
    );
    expect(document.querySelector("[data-slot=sheet-footer]")!.className).toContain(
      "pb-[max(0.75rem,env(safe-area-inset-bottom))]",
    );
  });

  it("places toasts top-center below sm and bottom-left above", async () => {
    const mq = (matches: boolean) =>
      vi.spyOn(window, "matchMedia").mockImplementation(((query: string) => ({
        matches,
        media: query,
        addEventListener() {},
        removeEventListener() {},
      })) as unknown as typeof window.matchMedia);
    const toaster = () => document.querySelector("[data-sonner-toaster]");
    mq(true);
    const narrow = render(<Toaster />);
    act(() => {
      sonner.error("narrow");
    });
    await waitFor(() => expect(toaster()).toBeInTheDocument());
    expect(toaster()).toHaveAttribute("data-x-position", "center");
    expect(toaster()).toHaveAttribute("data-y-position", "top");
    narrow.unmount();
    sonner.dismiss();
    mq(false);
    render(<Toaster />);
    act(() => {
      sonner.error("wide");
    });
    await waitFor(() => expect(toaster()).toBeInTheDocument());
    expect(toaster()).toHaveAttribute("data-x-position", "left");
    expect(toaster()).toHaveAttribute("data-y-position", "bottom");
    vi.restoreAllMocks();
  });

  it("keeps Sonner's default desktop offset (24px) and applies the safe-area insets to phone toasts", async () => {
    vi.spyOn(window, "matchMedia").mockImplementation(((query: string) => ({
      matches: false,
      media: query,
      addEventListener() {},
      removeEventListener() {},
    })) as unknown as typeof window.matchMedia);
    render(<Toaster />);
    act(() => {
      sonner.error("offsets");
    });
    await waitFor(() =>
      expect(document.querySelector("[data-sonner-toaster]")).toBeInTheDocument(),
    );
    const style = (document.querySelector("[data-sonner-toaster]") as HTMLElement).style;
    expect(style.getPropertyValue("--offset-left")).toBe("max(24px, env(safe-area-inset-left))");
    expect(style.getPropertyValue("--offset-bottom")).toBe(
      "max(24px, env(safe-area-inset-bottom))",
    );
    expect(style.getPropertyValue("--mobile-offset-top")).toBe(
      "max(16px, env(safe-area-inset-top))",
    );
    expect(style.getPropertyValue("--mobile-offset-left")).toBe(
      "max(16px, env(safe-area-inset-left))",
    );
    expect(style.getPropertyValue("--mobile-offset-right")).toBe(
      "max(16px, env(safe-area-inset-right))",
    );
    vi.restoreAllMocks();
  });
});

// iPhone landscape puts the notch beside the content, so every view body and the Details sheet pad
// left and right by max(<pad>, inset). jsdom can't resolve env(), so the class strings are asserted.
describe("view bodies and the Details sheet respect the left and right safe-area insets", () => {
  const inset = (el: Element | null | undefined, pad: string) => {
    expect(el, "container").toBeTruthy();
    expect(el!.className).toContain(`pl-[max(${pad},env(safe-area-inset-left))]`);
    expect(el!.className).toContain(`pr-[max(${pad},env(safe-area-inset-right))]`);
  };

  it("Hierarchy", async () => {
    renderWithDaemon(<App />, { hash: "#/hierarchy" });
    inset((await screen.findByRole("tree")).parentElement, "0.5rem");
  });

  it("Kanban scroller", async () => {
    renderWithDaemon(<App />, { hash: "#/kanban" });
    inset((await screen.findByTestId("col-draft")).closest(".overflow-auto"), "0px");
  });

  it("NeedsYou list", async () => {
    renderWithDaemon(<App />, { hash: "#/inbox" });
    inset((await screen.findByRole("list", { name: "Needs you" })).parentElement, "0.75rem");
  });

  it("Dependencies toolbar", async () => {
    renderWithDaemon(<App />, { hash: "#/dependencies" });
    inset((await screen.findByRole("button", { name: "Fit" })).parentElement, "0.75rem");
  });

  it("Details sheet header, body and footer", () => {
    render(
      <Sheet title="T" onClose={() => {}} footer={<span>f</span>}>
        body
      </Sheet>,
    );
    const header = document.querySelector("[data-slot=sheet-header]")!;
    expect(header.className).toContain("pl-[max(1.25rem,env(safe-area-inset-left))]");
    expect(header.className).toContain("env(safe-area-inset-right)");
    inset(header.nextElementSibling, "1.25rem");
    inset(document.querySelector("[data-slot=sheet-footer]"), "1.25rem");
  });
});
