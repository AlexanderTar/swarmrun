import { Bot } from "lucide-react";
import { G } from "../copy";
import { ageAgo } from "../logic/format";

/** "Created by Muse" under a card title, or "Created by Muse (assistant) · 1 h ago" on the detail. */
export function ByAssistant(p: { client: string; at?: number; long?: boolean }) {
  return (
    <p className="flex items-center gap-1 text-muted-foreground">
      <Bot className="size-3.5 shrink-0" aria-hidden />
      <span className="truncate">
        {p.long && p.at !== undefined
          ? G.createdByLong(p.client, ageAgo(p.at))
          : G.createdBy(p.client)}
      </span>
    </p>
  );
}
