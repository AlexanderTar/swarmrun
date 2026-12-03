import { TriangleAlert } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { type AuthorizeInfo, authorizeParams, type createApi, OAuthError } from "../api";
import { A } from "../copy";

type Api = ReturnType<typeof createApi>;

type Screen =
  | { kind: "loading" }
  | { kind: "unusable"; reason: "redirect" | "client" }
  | { kind: "consent"; info: AuthorizeInfo };

export const Page = ({ children }: { children: ReactNode }) => (
  <main className="flex min-h-dvh items-center justify-center p-4">{children}</main>
);

/** A small card for the ends of the flow: link unusable, denied, connected. */
export function EndCard({
  icon,
  title,
  description,
  hint,
  actions,
}: {
  icon?: ReactNode;
  title: string;
  description: string;
  hint?: string;
  actions: ReactNode;
}) {
  return (
    <Page>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            {icon}
            <h1>{title}</h1>
          </CardTitle>
          <CardDescription>{description}</CardDescription>
        </CardHeader>
        {hint && (
          <CardContent>
            <p className="text-muted-foreground">{hint}</p>
          </CardContent>
        )}
        <CardFooter className="flex-col-reverse items-stretch gap-2 sm:flex-row sm:items-center sm:justify-end">
          {actions}
        </CardFooter>
      </Card>
    </Page>
  );
}

export const OpenBoard = () => (
  <Button asChild variant="secondary" className="sm:w-auto">
    <a href="/">{A.openBoard}</a>
  </Button>
);

/** /oauth/authorize: an assistant sent the user here to connect to their board. */
export function Authorize({
  api,
  search,
}: {
  api: Api;
  search: string;
  navigate: (url: string) => void;
}) {
  const [screen, setScreen] = useState<Screen>({ kind: "loading" });
  useEffect(() => {
    let live = true;
    api.authorizeInfo(authorizeParams(search)).then(
      (info) => live && setScreen({ kind: "consent", info }),
      (e: unknown) =>
        live &&
        setScreen({
          kind: "unusable",
          reason: e instanceof OAuthError && e.code === "invalid_redirect" ? "redirect" : "client",
        }),
    );
    return () => {
      live = false;
    };
  }, [api, search]);

  switch (screen.kind) {
    case "loading":
      return (
        <Page>
          <p className="text-muted-foreground">{A.loading}</p>
        </Page>
      );
    case "unusable":
      return (
        <EndCard
          icon={<TriangleAlert className="size-4 text-destructive" aria-hidden />}
          title={A.unusableTitle}
          description={screen.reason === "redirect" ? A.badRedirectBody : A.badClientBody}
          hint={screen.reason === "redirect" ? A.badRedirectHint : A.badClientHint}
          actions={<OpenBoard />}
        />
      );
    case "consent":
      return (
        <Page>
          <Card className="w-full max-w-md">
            <CardHeader>
              <CardTitle>
                <h1>{A.connectTitle(screen.info.client_name)}</h1>
              </CardTitle>
            </CardHeader>
          </Card>
        </Page>
      );
  }
}
