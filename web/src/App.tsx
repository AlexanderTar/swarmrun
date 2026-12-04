import { useCallback, useEffect, useMemo, useState } from "react";
import { createApi, errorText } from "./api";
import { ConnectionBanner, ItemsErrorBanner, OutsideViewBanner } from "./components/Banners";
import { ConnectedAssistants } from "./components/ConnectedAssistants";
import { Header } from "./components/Header";
import { Sheet } from "./components/Sheet";
import { ToastProvider } from "./components/Toast";
import { DataProvider, useConnection, useQuery } from "./data/hooks";
import { qk, useAgents, useBoardItems, useRequests } from "./data/queries";
import { needsYou } from "./logic/inbox";
import { isFilterActive, outsideView } from "./logic/tree";
import { Authorize } from "./panels/Authorize";
import { Details } from "./panels/Details";
import { Login } from "./panels/Login";
import { NeedsYou } from "./panels/NeedsYou";
import { NewItemSheet } from "./panels/NewItemSheet";
import { NewSpikeSheet } from "./panels/NewSpikeSheet";
import { Review } from "./panels/Review";
import { SpawnSheet } from "./panels/SpawnSheet";
import { SessionProvider } from "./state/session";
import { filterOf, useBoardUrl } from "./state/url";
import type { Item, ItemType } from "./types";
import { Dependencies } from "./views/Dependencies";
import { Hierarchy } from "./views/Hierarchy";
import { Kanban } from "./views/Kanban";
import type { SheetState, ViewProps } from "./views/props";

// F21: a fresh `[]` every render (before items load) would make the `useMemo` below never cache
// anything, since its own dependency changes identity on every call. One stable empty array fixes it.
const EMPTY_ITEMS: Item[] = [];

export function App() {
  const [url, setUrl] = useBoardUrl();
  const filter = filterOf(url);
  // Paged board pages (view=board, 30 roots at a time): the filter goes to the server, a filter
  // change restarts from page 1, and the header count comes from the response `matches`.
  const board = useBoardItems({ q: filter.q, type: filter.type, status: filter.status });
  const agents = useAgents();
  const requests = useRequests();
  const conn = useConnection();
  const grants = useQuery(qk.grants, (a) => a.grants());
  const [focus, setFocus] = useState<"agents" | undefined>();
  const [sheet, setSheet] = useState<SheetState>(null);
  const all = board.loaded ? board.items : EMPTY_ITEMS;
  const active = isFilterActive(filter);
  const matches = active ? board.matches : null;

  const select = (key: string, f?: "agents") => {
    setFocus(f);
    setUrl({ item: key });
  };
  const closeSheet = () => setSheet(null);
  const created = (key: string) => {
    setSheet(null);
    select(key);
  };
  const clearFilters = () => setUrl({ q: "", type: "", status: "" });
  const newItem = (type: ItemType, parentKey?: string) =>
    setSheet(
      type === "chore"
        ? { kind: "spike", intent: "chore" }
        : type === "spike"
          ? { kind: "spike", intent: "feature" }
          : { kind: "item", type, parentKey },
    );
  const review = (req: string) => setUrl({ view: "inbox", req });
  const startOrchestrator = (item: Item) => setSheet({ kind: "spawn", itemKey: item.key });

  const viewProps: ViewProps = {
    items: all,
    loaded: board.loaded,
    filter,
    selected: url.item,
    onSelect: select,
    connected: conn.connected,
    paging: {
      loadMore: board.loadMore,
      hasMore: board.nextCursor !== "",
      loadingMore: board.loadingMore,
      appending: board.appending,
      rootsTotal: board.rootsTotal,
      rootCount: board.rootCount,
    },
  };
  const view =
    url.view === "hierarchy" ? (
      <Hierarchy
        {...viewProps}
        onAddChild={(parent, type) => newItem(type, parent)}
        onNewItem={() => newItem("epic")}
        onClearFilters={clearFilters}
      />
    ) : url.view === "kanban" ? (
      <Kanban
        {...viewProps}
        agents={agents.data ?? []}
        requests={requests.data ?? []}
        level={url.level}
        group={url.group}
        onLevel={(level) => setUrl({ level })}
        onReview={review}
        onClearFilters={clearFilters}
        onNewItem={() => newItem("epic")}
      />
    ) : url.view === "dependencies" ? (
      <Dependencies {...viewProps} />
    ) : (
      <NeedsYou
        filter={url.filter}
        selected={url.req}
        connected={conn.connected}
        onFilter={(f) => setUrl({ filter: f })}
        onSelectRequest={(id) => setUrl({ req: id })}
        onViewItem={(key) => setUrl({ view: "hierarchy", item: key, req: "" })}
        renderReview={(r) => <Review key={r.id} request={r} connected={conn.connected} />}
      />
    );

  const showDetails = url.item !== "" && url.view !== "inbox";
  const outside =
    showDetails && outsideView(url.item, all, filter, url.view, url.level, board.nextCursor !== "");

  return (
    <div className="flex h-dvh flex-col">
      {conn.state === "closed" && <ConnectionBanner onRetry={conn.retry} />}
      {board.error ? (
        <ItemsErrorBanner message={errorText(board.error)} onRetry={board.reload} />
      ) : null}
      <Header
        url={url}
        setUrl={setUrl}
        matches={matches}
        needsYou={needsYou(requests.data ?? []).length}
        onNewSpike={() => setSheet({ kind: "spike" })}
        onNewItem={(t) => newItem(t, url.item || undefined)}
        onConnectedAssistants={() => setSheet({ kind: "assistants" })}
        assistants={grants.data?.filter((g) => g.kind === "oauth").length}
      />
      <main className="flex min-h-0 flex-1">
        <section data-testid="view" data-board-scroll className="min-w-0 flex-1 overflow-auto">
          {view}
        </section>
        {showDetails && (
          <Sheet
            title={url.item}
            header={false}
            modal={false}
            width={560}
            onClose={() => setUrl({ item: "" })}
          >
            <div data-testid="details">
              {outside && (
                <OutsideViewBanner
                  onShowInHierarchy={() => setUrl({ view: "hierarchy" })}
                  onClearFilters={clearFilters}
                />
              )}
              <Details
                key={url.item}
                itemKey={url.item}
                focus={focus}
                connected={conn.connected}
                onClose={() => setUrl({ item: "" })}
                onSelect={(key) => select(key)}
                onReview={review}
                onStartOrchestrator={startOrchestrator}
              />
            </div>
          </Sheet>
        )}
      </main>
      {sheet?.kind === "spike" && (
        <NewSpikeSheet intent={sheet.intent} onClose={closeSheet} onCreated={created} />
      )}
      {sheet?.kind === "item" && (
        <NewItemSheet
          key={`${sheet.type}:${sheet.parentKey ?? ""}`}
          type={sheet.type}
          parentKey={sheet.parentKey}
          onClose={closeSheet}
          onCreated={created}
        />
      )}
      {sheet?.kind === "assistants" && <ConnectedAssistants onClose={closeSheet} />}
      {sheet?.kind === "spawn" && <SpawnSheet itemKey={sheet.itemKey} onClose={closeSheet} />}
    </div>
  );
}

function BoardRoot() {
  const [auth, setAuth] = useState<"loading" | "login" | "ready">("loading");
  const [who, setWho] = useState<{ remote: boolean; email?: string }>({ remote: false });
  const api = useMemo(() => createApi({ onUnauthenticated: () => setAuth("login") }), []);
  const load = useCallback(() => {
    // If /api/auth/me itself fails the board renders anyway and shows its own connection errors.
    api.session().then(
      (s) => {
        setWho({ remote: s.origin !== "local", email: s.email });
        setAuth(s.authenticated ? "ready" : "login");
      },
      () => setAuth("ready"),
    );
  }, [api]);
  useEffect(() => load(), [load]);
  if (auth === "loading") return null;
  if (auth === "login") return <Login login={api.login} onSignedIn={load} />;
  const signOut = () =>
    void api.logout().then(
      () => setAuth("login"),
      () => setAuth("login"),
    );
  return (
    <SessionProvider value={{ ...who, signOut }}>
      <DataProvider api={api}>
        <ToastProvider>
          <App />
        </ToastProvider>
      </DataProvider>
    </SessionProvider>
  );
}

export default function Root() {
  if (window.location.pathname === "/oauth/authorize") return <AuthorizePage />;
  return <BoardRoot />;
}

// The assistant sign-in screen has its own session handling: it never loads the board.
function AuthorizePage() {
  const api = useMemo(() => createApi(), []);
  return (
    <Authorize
      api={api}
      search={window.location.search}
      navigate={(url) => window.location.assign(url)}
    />
  );
}
