import { CircleCheck, TriangleAlert } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { type AuthorizeInfo, authorizeParams, type createApi, errorText, OAuthError } from "../api";
import { defaultPicks, type Picks, pickedScopes } from "../components/PermissionList";
import { A } from "../copy";
import { EndCard, Page } from "./authorizeParts";
import { Consent } from "./Consent";
import { Login } from "./Login";

type Api = ReturnType<typeof createApi>;

type Screen =
  | { kind: "loading" }
  | { kind: "unusable"; reason: "redirect" | "client" | "offline" }
  | { kind: "signin"; info: AuthorizeInfo; ranOut: boolean; email?: string }
  | { kind: "consent"; info: AuthorizeInfo; email?: string }
  | { kind: "done"; client: string; allowed: boolean; redirect: string };

const OpenBoard = () => (
  <Button asChild variant="secondary">
    <a href="/">{A.openBoard}</a>
  </Button>
);

/** Only the daemon's own 400s say the link is bad; a 5xx, an offline relay or a dropped connection means the Mac is unreachable. */
function unusableReason(e: unknown): "redirect" | "client" | "offline" {
  if (!(e instanceof OAuthError) || e.status !== 400) return "offline";
  return e.code === "invalid_redirect" ? "redirect" : "client";
}

function decisionError(e: unknown): string {
  if (e instanceof OAuthError && (e.code === "offline" || e.status === 503)) return A.offline;
  return errorText(e);
}

/** /oauth/authorize: an assistant sent the user here to connect to their board. */
export function Authorize({
  api,
  search,
  navigate,
}: {
  api: Api;
  search: string;
  navigate: (url: string) => void;
}) {
  const [screen, setScreen] = useState<Screen>({ kind: "loading" });
  const [picks, setPicks] = useState<Picks>(() => defaultPicks([]));
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const params = authorizeParams(search);

  useEffect(() => {
    let live = true;
    const p = authorizeParams(search);
    Promise.all([api.authorizeInfo(p), api.session().catch(() => undefined)]).then(
      ([info, me]) => {
        if (!live) return;
        setPicks(defaultPicks(info.scopes));
        setScreen(
          // This Mac reports authenticated without any cookie, so it can't vouch for the decision call.
          me && (!me.authenticated || me.origin === "local")
            ? { kind: "signin", info, ranOut: false }
            : { kind: "consent", info, email: me?.email },
        );
      },
      (e: unknown) =>
        live &&
        setScreen({
          kind: "unusable",
          reason: unusableReason(e),
        }),
    );
    return () => {
      live = false;
    };
  }, [api, search]);

  async function decide(info: AuthorizeInfo, allow: boolean, email?: string) {
    setPending(true);
    setError("");
    try {
      const { redirect } = await api.authorizeDecision(
        params,
        allow,
        allow ? pickedScopes(picks) : [],
      );
      setScreen({ kind: "done", client: info.client_name, allowed: allow, redirect });
      navigate(redirect);
    } catch (e) {
      // The picks stay in state, so they are there when the user comes back from signing in.
      if (e instanceof OAuthError && (e.status === 401 || e.code === "login_required"))
        setScreen({ kind: "signin", info, ranOut: true, email });
      else setError(decisionError(e));
    } finally {
      setPending(false);
    }
  }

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
          title={screen.reason === "offline" ? A.offlineTitle : A.unusableTitle}
          description={
            screen.reason === "redirect"
              ? A.badRedirectBody
              : screen.reason === "offline"
                ? A.offline
                : A.badClientBody
          }
          hint={
            screen.reason === "redirect"
              ? A.badRedirectHint
              : screen.reason === "offline"
                ? undefined
                : A.badClientHint
          }
          actions={<OpenBoard />}
        />
      );
    case "signin": {
      const { info, ranOut } = screen;
      const name = info.client_name;
      return (
        <Login
          login={api.login}
          client={name}
          email={screen.email}
          notice={ranOut ? { title: A.ranOutTitle, body: A.ranOutBody(name) } : undefined}
          onSignedIn={() =>
            void api.session().then(
              (me) => setScreen({ kind: "consent", info, email: me.email }),
              () => setScreen({ kind: "consent", info }),
            )
          }
        />
      );
    }
    case "consent": {
      const { info, email } = screen;
      return (
        <Consent
          client={info.client_name}
          host={info.redirect_host}
          hostNote={info.redirect_host_note}
          email={email}
          picks={picks}
          onPicks={setPicks}
          pending={pending}
          error={error}
          onDecision={(allow) => void decide(info, allow, email)}
        />
      );
    }
    case "done": {
      const { client, allowed, redirect } = screen;
      return (
        <EndCard
          icon={allowed ? <CircleCheck className="size-4 text-success" aria-hidden /> : undefined}
          title={allowed ? A.connectedTitle(client) : A.deniedTitle(client)}
          description={allowed ? A.connectedBody(client) : A.deniedBody(client)}
          hint={allowed ? A.connectedHint : undefined}
          actions={
            <>
              <OpenBoard />
              <Button onClick={() => navigate(redirect)}>{A.backTo(client)}</Button>
            </>
          }
        />
      );
    }
  }
}
