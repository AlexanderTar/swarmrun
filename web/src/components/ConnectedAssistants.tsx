import { C } from "../copy";
import { useQuery } from "../data/hooks";
import { qk } from "../data/queries";
import { Sheet } from "./Sheet";

/** The connected assistants and access tokens, opened from the Account menu. */
export function ConnectedAssistants({ onClose }: { onClose(): void }) {
  const grants = useQuery(qk.grants, (api) => api.grants());
  return (
    <Sheet
      fit
      width={480}
      title={C.connectedAssistants}
      subtitle={C.connectedAssistantsHint}
      onClose={onClose}
    >
      {grants.data ? (
        <ul>
          {grants.data.map((g) => (
            <li key={g.id}>{g.name}</li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">…</p>
      )}
    </Sheet>
  );
}
