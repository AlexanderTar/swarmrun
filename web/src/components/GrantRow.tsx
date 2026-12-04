import { Bot, KeyRound, Loader2 } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { errorText } from "../api";
import { G } from "../copy";
import { ageAgo, ageUntil } from "../logic/format";
import type { Grant } from "../types";
import { defaultPicks, PermissionList, type Picks, pickedScopes, SCOPES } from "./PermissionList";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./ui/collapsible";

const RISKY = new Set(["approve", "admin"]);

const sameScopes = (grant: Grant, picks: Picks) =>
  SCOPES.filter((s) => grant.scopes.includes(s)).join() === pickedScopes(picks).join();

function Meta({ grant, now }: { grant: Grant; now: number }) {
  const parts = [
    grant.kind === "pat"
      ? G.created(ageAgo(grant.created_at, now))
      : G.connected(ageAgo(grant.created_at, now)),
    grant.last_used_at ? G.lastUsed(ageAgo(grant.last_used_at, now)) : G.neverUsed,
  ];
  const expired = grant.expires_at !== null && grant.expires_at <= now;
  return (
    <p className="order-3 basis-full text-muted-foreground">
      {parts.join(" · ")}
      {grant.expires_at !== null && (
        <>
          {" · "}
          {expired ? (
            <span className="text-destructive">{G.expiredAgo(ageAgo(grant.expires_at, now))}</span>
          ) : (
            G.expiresIn(ageUntil(grant.expires_at, now))
          )}
        </>
      )}
    </p>
  );
}

/** One connected assistant or access token, with Change (inline permission panel) and Revoke. */
export function GrantRow(p: {
  grant: Grant;
  pending: boolean;
  editing: boolean;
  onEdit(open: boolean): void;
  onSave(scopes: string[]): Promise<void>;
  onRevoke(): void;
}) {
  const { grant } = p;
  const now = Date.now();
  const [picks, setPicks] = useState<Picks>(() => defaultPicks(grant.scopes));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const changeRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const rowRef = useRef<HTMLLIElement>(null);
  const wasEditing = useRef(false);
  // Focus follows the panel: into its first editable tick when it opens, back to Change when it closes.
  // A panel that closes because another row's opened must not take focus back: that row's effect runs first
  // when it sits above this one, so focus is already in the new panel. A closing panel's own focus is
  // gone with it (the document body), or still in this row.
  useEffect(() => {
    if (p.editing)
      panelRef.current?.querySelector<HTMLElement>("[role=checkbox]:not([disabled])")?.focus();
    else if (wasEditing.current) {
      const at = document.activeElement;
      if (!at || at === document.body || rowRef.current?.contains(at)) changeRef.current?.focus();
    }
    wasEditing.current = p.editing;
  }, [p.editing]);
  // Picks restart from the grant's scopes only when the panel opens, so a reload keeps unsaved ticks.
  const onOpenChange = (open: boolean) => {
    if (open) {
      setPicks(defaultPicks(grant.scopes));
      setError("");
    }
    p.onEdit(open);
  };

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      await p.onSave(pickedScopes(picks));
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };
  const Icon = grant.kind === "pat" ? KeyRound : Bot;
  // The row wraps (flex-wrap, not a grid): when the buttons don't fit beside the name (large text, a narrow
  // window) they drop to their own line instead of squeezing the name away. CSS can't see a wrap, so the row
  // is a container and the buttons go last below 21rem, a little over the width the name (9rem) and the
  // buttons (10rem at rest, more while revoking) need side by side; rem follows the text size.
  return (
    <Collapsible asChild open={p.editing} onOpenChange={onOpenChange}>
      <li
        ref={rowRef}
        className="@container flex flex-wrap gap-x-2 gap-y-1.5 rounded border border-border p-3"
      >
        <div className="order-1 flex min-w-0 flex-[1_1_9rem] items-center gap-2">
          <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="truncate text-sm font-medium">{grant.name}</span>
          {grant.kind === "oauth" && grant.last_redirect_host && (
            <span className="key truncate text-muted-foreground">{grant.last_redirect_host}</span>
          )}
        </div>
        {p.editing ? (
          <CollapsibleContent
            ref={panelRef}
            className="order-2 flex basis-full flex-col gap-3 border-t border-border pt-3"
          >
            <PermissionList
              client={grant.name}
              value={picks}
              onChange={setPicks}
              disabled={saving}
            />
            <p className="text-muted-foreground">{G.changesApply(grant.name)}</p>
            {error && <p className="text-destructive">{G.saveFailed(error)}</p>}
            <div className="flex justify-end gap-2 max-sm:flex-col-reverse max-sm:[&>*]:w-full">
              <Button
                type="button"
                variant="outline"
                disabled={saving}
                onClick={() => p.onEdit(false)}
              >
                {G.cancel}
              </Button>
              <Button
                type="button"
                disabled={saving || sameScopes(grant, picks)}
                onClick={() => void save()}
              >
                {saving && <Loader2 className="animate-spin" aria-hidden />}
                {saving ? G.saving : G.save}
              </Button>
            </div>
          </CollapsibleContent>
        ) : (
          <>
            <div className="order-3 flex basis-full flex-wrap gap-1.5">
              {SCOPES.filter((s) => grant.scopes.includes(s)).map((s) => (
                <Badge key={s} variant={RISKY.has(s) ? "warning" : "secondary"}>
                  {s[0]?.toUpperCase()}
                  {s.slice(1)}
                </Badge>
              ))}
            </div>
            <Meta grant={grant} now={now} />
            <div className="order-2 ml-auto flex max-w-full min-w-0 flex-wrap gap-2 max-sm:order-4 max-sm:basis-full max-sm:[&>*]:min-w-0 max-sm:[&>*]:flex-auto @max-[21rem]:order-4 @max-[21rem]:basis-full @max-[21rem]:[&>*]:min-w-0 @max-[21rem]:[&>*]:flex-auto">
              <CollapsibleTrigger asChild>
                <Button
                  ref={changeRef}
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={p.pending}
                  aria-label={G.changeFor(grant.name)}
                  // Radix would point this at the panel, which only exists while this button doesn't.
                  aria-controls={undefined}
                >
                  {G.change}
                </Button>
              </CollapsibleTrigger>
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-revoke-id={grant.id}
                disabled={p.pending}
                aria-label={G.revokeFor(grant.name)}
                onClick={p.onRevoke}
              >
                {p.pending ? G.revoking : G.revoke}
              </Button>
            </div>
          </>
        )}
      </li>
    </Collapsible>
  );
}
