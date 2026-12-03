import { TriangleAlert } from "lucide-react";
import { useId } from "react";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { A } from "../copy";

export const SCOPES = ["read", "write", "control", "approve", "admin"] as const;
export type Scope = (typeof SCOPES)[number];
export type Picks = Record<Scope, boolean>;

/** Read is always granted; the daemon's defaults say which of the others start ticked. */
export const defaultPicks = (defaults: readonly string[]): Picks =>
  Object.fromEntries(SCOPES.map((s) => [s, s === "read" || defaults.includes(s)])) as Picks;

export const pickedScopes = (p: Picks): Scope[] => SCOPES.filter((s) => s === "read" || p[s]);

/** What an assistant may do: one row per permission, with the risky ones carrying a warning. */
export function PermissionList({
  client,
  value,
  onChange,
  disabled,
}: {
  client: string;
  value: Picks;
  onChange: (v: Picks) => void;
  disabled?: boolean;
}) {
  const uid = useId();
  return (
    <fieldset className="min-w-0 border-0 p-0">
      <legend className="mb-2 p-0 font-semibold">{A.canDo(client)}</legend>
      {SCOPES.map((s) => {
        const copy: { name: string; line: string; warning?: string } = A.scopes[s];
        const id = `${uid}-${s}`;
        return (
          <Label
            key={s}
            className="cursor-pointer items-start gap-3 border-t border-border py-2 text-[13px] leading-normal font-normal first-of-type:border-t-0 max-md:min-h-11 max-md:py-3"
          >
            <Checkbox
              // Read is locked on, not unavailable: it keeps the full-strength tick the design shows.
              className={s === "read" ? "mt-px disabled:opacity-100" : "mt-px"}
              checked={value[s]}
              disabled={disabled || s === "read"}
              onCheckedChange={(on) => onChange({ ...value, [s]: on === true })}
              aria-labelledby={`${id}-name`}
              aria-describedby={`${id}-line${copy.warning ? ` ${id}-warning` : ""}`}
            />
            <span className="grid min-w-0 gap-0.5">
              <span id={`${id}-name`} className="text-sm leading-[18px] font-medium">
                {copy.name}
              </span>
              <span id={`${id}-line`} className="text-muted-foreground">
                {copy.line}
              </span>
              {copy.warning && (
                <span
                  id={`${id}-warning`}
                  className="flex items-start gap-1.5 text-[12px] text-warning"
                >
                  <TriangleAlert className="mt-0.5 size-3 shrink-0" aria-hidden />
                  <span>{copy.warning}</span>
                </span>
              )}
            </span>
          </Label>
        );
      })}
    </fieldset>
  );
}
