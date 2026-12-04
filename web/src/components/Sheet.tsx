import { type CSSProperties, type ReactNode, type Ref, useRef } from "react";
import {
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  Sheet as UiSheet,
} from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import { useMediaQuery } from "../state/media";

export function Sheet(p: {
  title: string;
  subtitle?: string;
  width?: number;
  modal?: boolean;
  header?: boolean;
  onClose(): void;
  children: ReactNode;
  footer?: ReactNode;
  /** Size to the content: a bottom sheet below sm, a top-right auto-height panel above, capped at the window. */
  fit?: boolean;
  /** Called on Escape before the sheet closes; preventDefault keeps it open. */
  onEscape?(e: KeyboardEvent): void;
  /** The sheet's own element, for moving focus to it. */
  contentRef?: Ref<HTMLDivElement>;
}) {
  const narrow = useMediaQuery("(max-width: 639px)");
  const modal = p.modal ?? true;
  const previousFocus = useRef(
    typeof document === "undefined" ? null : (document.activeElement as HTMLElement | null),
  );
  const keepOpen = modal ? undefined : (e: Event) => e.preventDefault();
  return (
    <UiSheet
      open
      modal={modal}
      onOpenChange={(open) => {
        if (!open) p.onClose();
      }}
    >
      <SheetContent
        ref={p.contentRef}
        side={p.fit && narrow ? "bottom" : "right"}
        tabIndex={-1}
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          (e.currentTarget as HTMLElement).focus();
        }}
        overlay={modal}
        aria-label={p.title}
        {...(p.subtitle ? {} : { "aria-describedby": undefined })}
        style={{ "--sheet-width": `${p.width ?? 420}px` } as CSSProperties}
        className={cn(
          // The sheet itself takes focus on open (and after the last revoke): no ring for that unless a keyboard put it there.
          "flex w-full max-w-full flex-col gap-0 bg-card p-0 outline-none focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring sm:max-w-full",
          modal ? "sm:w-[var(--sheet-width)]" : "min-[1100px]:w-[var(--sheet-width)]",
          p.fit &&
            (narrow
              ? "h-auto max-h-[calc(100dvh-max(0.5rem,env(safe-area-inset-top)))] rounded-t-lg border-t"
              : "inset-y-auto top-2 right-2 h-auto max-h-[calc(100dvh-1rem)] rounded-lg border"),
        )}
        onEscapeKeyDown={p.onEscape}
        onInteractOutside={keepOpen}
        onPointerDownOutside={keepOpen}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          previousFocus.current?.focus();
        }}
      >
        {p.header === false ? (
          <>
            <SheetTitle className="sr-only">{p.title}</SheetTitle>
            {p.subtitle && <SheetDescription className="sr-only">{p.subtitle}</SheetDescription>}
          </>
        ) : (
          <SheetHeader className="border-b border-border py-4 pl-[max(1.25rem,env(safe-area-inset-left))] pr-[max(4rem,calc(env(safe-area-inset-right)_+_3.5rem))]">
            <SheetTitle className="break-words text-[15px] font-semibold">{p.title}</SheetTitle>
            {p.subtitle && <SheetDescription>{p.subtitle}</SheetDescription>}
          </SheetHeader>
        )}
        <div
          data-sheet-body
          className={cn(
            "min-h-0 min-w-0 space-y-4 overflow-y-auto py-4 pl-[max(1.25rem,env(safe-area-inset-left))] pr-[max(1.25rem,env(safe-area-inset-right))]",
            p.fit ? "flex-[0_1_auto]" : "flex-1",
            p.fit && !p.footer && "pb-[max(1rem,env(safe-area-inset-bottom))]",
          )}
        >
          {p.children}
        </div>
        {p.footer && (
          <SheetFooter className="flex-row items-center justify-end gap-2 max-sm:flex-col-reverse max-sm:items-stretch border-t border-border py-3 pl-[max(1.25rem,env(safe-area-inset-left))] pr-[max(1.25rem,env(safe-area-inset-right))] pb-[max(0.75rem,env(safe-area-inset-bottom))]">
            {p.footer}
          </SheetFooter>
        )}
      </SheetContent>
    </UiSheet>
  );
}
