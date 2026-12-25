import { useState } from "react";
import { G } from "../copy";
import { formatTime } from "../logic/format";
import type { ActivityRow } from "../types";
import { Button } from "./ui/button";

const PAGE = 20;

const actedBy = (r: ActivityRow) =>
  r.kind === "request.resolved"
    ? G.didRequest(r.request_kind ?? "", r.state ?? "")
    : r.kind === "agent.changed"
      ? G.didAgent(r.agent ?? "")
      : G.didItemChanged;

// A row the daemon didn't attribute to anyone reads without a subject, never as "You".
const neutral = (r: ActivityRow) =>
  r.kind === "request.resolved"
    ? G.requestResolved(r.state ?? "")
    : r.kind === "agent.changed"
      ? G.agentChanged(r.agent ?? "")
      : G.itemChanged;

/** What happened on an item, newest first. An assistant's rows carry its name and an Assistant chip. */
export function ActivityList({ rows }: { rows: ActivityRow[] }) {
  const [shown, setShown] = useState(PAGE);
  if (rows.length === 0) return null;
  return (
    <section className="space-y-1 border-t border-border pt-3">
      <h3 className="font-semibold">{G.activity}</h3>
      <ul aria-label={G.activity} className="space-y-1">
        {rows.slice(0, shown).map((r) => (
          <li
            key={r.seq}
            className="flex flex-wrap items-baseline gap-x-1 gap-y-0.5 rounded border border-border px-2 py-1.5 max-sm:flex-col max-sm:items-start max-sm:gap-0.5"
          >
            <span className="text-muted-foreground">{formatTime(r.at)}</span>
            {r.via === "assistant" ? (
              <>
                <span>{r.client_name ?? G.assistantChip}</span>
                <span className="rounded bg-muted px-1 text-[12px]">{G.assistantChip}</span>
                <span>{actedBy(r)}</span>
              </>
            ) : r.actor ? (
              <>
                <span>{r.actor === "user" ? G.you : (r.actor_name ?? G.agentActor)}</span>
                <span>{actedBy(r)}</span>
              </>
            ) : (
              <span>{neutral(r)}</span>
            )}
          </li>
        ))}
      </ul>
      {rows.length > shown && (
        <Button
          type="button"
          variant="link"
          className="h-auto p-0"
          onClick={() => setShown(shown + PAGE)}
        >
          {G.showMore}
        </Button>
      )}
    </section>
  );
}
