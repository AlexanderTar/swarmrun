import { Loader2, TriangleAlert } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { PermissionList, type Picks } from "../components/PermissionList";
import { A } from "../copy";
import { Heading, Page } from "./authorizeParts";

/** Where the user goes back to: the bare host, never a path, query or port. */
export function ReturnHost({ host, note }: { host: string; note: string }) {
  return (
    <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
      <span className="text-muted-foreground">{A.returnTo}</span>
      <span className="key text-foreground">{host}</span>
      {note === "this-computer" && (
        <span className="text-muted-foreground">{A.hostThisComputer}</span>
      )}
      {note === "your-device" && <span className="text-muted-foreground">{A.hostYourDevice}</span>}
    </div>
  );
}

export function Consent({
  client,
  host,
  hostNote,
  email,
  picks,
  onPicks,
  pending,
  error,
  onDecision,
}: {
  client: string;
  host: string;
  hostNote: string;
  email?: string;
  picks: Picks;
  onPicks: (p: Picks) => void;
  pending: boolean;
  error: string;
  onDecision: (allow: boolean) => void;
}) {
  return (
    <Page>
      <Card className="w-full max-w-md">
        <CardHeader>
          <CardTitle>
            <Heading>{A.connectTitle(client)}</Heading>
          </CardTitle>
          <CardDescription>{A.connectBody(client)}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <ReturnHost host={host} note={hostNote} />
          <PermissionList client={client} value={picks} onChange={onPicks} disabled={pending} />
          <p className="text-muted-foreground">{A.footnote(client)}</p>
          {error && (
            <Alert variant="destructive">
              <TriangleAlert />
              <AlertTitle>{A.couldntConnect(client)}</AlertTitle>
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          {email && <p className="text-muted-foreground">{A.signedInAs(email)}</p>}
        </CardContent>
        <CardFooter className="flex-col-reverse items-stretch gap-2 sm:flex-row sm:items-center sm:justify-end">
          <Button variant="outline" disabled={pending} onClick={() => onDecision(false)}>
            {A.deny}
          </Button>
          <Button disabled={pending} onClick={() => onDecision(true)}>
            {pending ? (
              <>
                <Loader2 className="animate-spin" aria-hidden />
                {A.connecting}
              </>
            ) : (
              A.allow
            )}
          </Button>
        </CardFooter>
      </Card>
    </Page>
  );
}
