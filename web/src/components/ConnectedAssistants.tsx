import { Bot } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { errorText } from "../api";
import { C, G } from "../copy";
import { useMutation, useQuery } from "../data/hooks";
import { qk } from "../data/queries";
import type { Grant } from "../types";
import { GrantRow } from "./GrantRow";
import { Sheet } from "./Sheet";
import { useToast } from "./Toast";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "./ui/alert-dialog";
import { Button } from "./ui/button";

const newestFirst = (a: Grant, b: Grant) => b.created_at - a.created_at;

/** The connected assistants and access tokens, opened from the Account menu. */
export function ConnectedAssistants({ onClose }: { onClose(): void }) {
  const grants = useQuery(qk.grants, (api) => api.grants());
  const toast = useToast();
  const patch = useMutation(
    (api, id: string, scopes: string[]) => api.patchGrant(id, scopes),
    [qk.grants],
  );
  const revoke = useMutation((api, id: string) => api.revokeGrant(id), [qk.grants]);
  const [editing, setEditing] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<Grant | null>(null);
  const [revoking, setRevoking] = useState<string | null>(null);
  // After a revoke, focus moves to the next row's Revoke button, or to this sheet's Close button when none is left (a visible control, so a keyboard user sees where they are).
  const focusNext = useRef<string | "close" | null>(null);
  const sheetRef = useRef<HTMLDivElement>(null);
  // The Account menu already holds a list; opening the sheet reads it again so it is never stale.
  const heldOnOpen = useRef(grants.data !== undefined);
  // biome-ignore lint/correctness/useExhaustiveDependencies: once per open
  useEffect(() => {
    if (heldOnOpen.current) grants.reload();
  }, []);

  const all = [...(grants.data ?? [])].sort(newestFirst);
  const assistants = all.filter((g) => g.kind === "oauth");
  const tokens = all.filter((g) => g.kind === "pat");
  const ordered = [...assistants, ...tokens];

  useEffect(() => {
    const target = focusNext.current;
    if (!target || !grants.data) return;
    focusNext.current = null;
    const el =
      target === "close"
        ? sheetRef.current?.querySelector<HTMLElement>("[data-sheet-close]")
        : sheetRef.current?.querySelector<HTMLElement>(`[data-revoke-id="${target}"]`);
    el?.focus();
  }, [grants.data]);

  const doRevoke = async (g: Grant) => {
    const i = ordered.findIndex((x) => x.id === g.id);
    const next = ordered[i + 1] ?? ordered[i - 1];
    setRevoking(g.id);
    try {
      await revoke.run(g.id);
      focusNext.current = next?.id ?? "close";
      toast.success(G.revoked(g.name));
    } catch (e) {
      toast.error(errorText(e));
    } finally {
      setRevoking(null);
    }
  };

  const save = async (g: Grant, scopes: string[]) => {
    await patch.run(g.id, scopes);
    setEditing(null);
    toast.success(G.saved(g.name));
  };

  const section = (title: string, list: Grant[], after?: React.ReactNode) => (
    <section className="space-y-2">
      <h3 className="text-[0.9375rem] font-semibold">{title}</h3>
      <ul className="space-y-2">
        {list.map((g) => (
          <GrantRow
            key={g.id}
            grant={g}
            pending={revoking === g.id}
            editing={editing === g.id}
            onEdit={(open) => setEditing(open ? g.id : null)}
            onSave={(scopes) => save(g, scopes)}
            onRevoke={() => setConfirming(g)}
          />
        ))}
      </ul>
      {after}
    </section>
  );

  let body: React.ReactNode;
  if (grants.error && !grants.data) {
    body = (
      <p className="text-destructive">
        {G.loadFailed(errorText(grants.error))}{" "}
        <Button
          type="button"
          variant="link"
          className="h-auto p-0 max-md:h-auto"
          onClick={grants.reload}
        >
          {G.tryAgain}
        </Button>
      </p>
    );
  } else if (!grants.data) {
    body = <p className="text-muted-foreground">{G.loading}</p>;
  } else if (ordered.length === 0) {
    body = (
      <div className="flex flex-col items-center gap-2 rounded-lg border border-dashed border-border px-4 py-6 text-center">
        <Bot className="size-5 text-muted-foreground" aria-hidden />
        <p className="text-sm font-medium">{G.emptyTitle}</p>
        <p className="text-muted-foreground">{G.emptyBody}</p>
      </div>
    );
  } else {
    body = (
      <>
        {assistants.length > 0 && section(G.assistants, assistants)}
        {tokens.length > 0 &&
          section(
            G.tokens,
            tokens,
            <p className="text-muted-foreground">
              {G.tokensHint} <span className="key text-foreground">{G.tokensCommand}</span>.
            </p>,
          )}
      </>
    );
  }

  return (
    <Sheet
      fit
      contentRef={sheetRef}
      width={480}
      title={C.connectedAssistants}
      subtitle={C.connectedAssistantsHint}
      onClose={onClose}
      onEscape={(e) => {
        if (editing) {
          e.preventDefault();
          setEditing(null);
        }
      }}
    >
      {body}
      <AlertDialog open={confirming !== null} onOpenChange={(open) => !open && setConfirming(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{confirming && G.revokeTitle(confirming.name)}</AlertDialogTitle>
            <AlertDialogDescription>
              {confirming &&
                (confirming.kind === "pat"
                  ? G.revokeTokenBody
                  : G.revokeAssistantBody(confirming.name))}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel variant="outline">{G.cancel}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                const g = confirming;
                setConfirming(null);
                if (g) void doRevoke(g);
              }}
            >
              {G.revoke}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Sheet>
  );
}
