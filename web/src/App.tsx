import { Suspense, lazy, useEffect, useRef, useState } from "react";
import { Palette } from "./components/Palette";
import { Hero } from "./components/Hero";
import { TopBar } from "./components/TopBar";
import { providerLabel } from "./format";
import { Button, EmptyState, Icon, Notice, RenderBoundary, Skeleton, Tabs } from "./iris/react";
import { isBlocked } from "./model";
import { visibleTabs } from "./prefs";
import { ConduitProvider, useConduit, useConduitNav } from "./store";
import { TABS } from "./tabs";

const AccountDialog = lazy(() => import("./dialogs/AccountDialog").then((m) => ({ default: m.AccountDialog })));
const ModelDialog = lazy(() => import("./dialogs/ModelDialog").then((m) => ({ default: m.ModelDialog })));
const SettingsDialog = lazy(() => import("./settings/SettingsDialog").then((m) => ({ default: m.SettingsDialog })));

/**
 * The whole dashboard is this one page:
 *   TopBar      name, freshness, search, theme, Check usage, Settings
 *   Hero        the band read in one look: verdict, headline figures, and the allowance
 *               drawn as dials, bars, cells or a timeline (see components/Allowance.tsx)
 *   Tabs        one data view at a time (see tabs/index.ts)
 * Everything else lives in the Settings window (see settings/index.ts).
 */
export function App() {
  return (
    <ConduitProvider loading={<Loading />} failed={(message, retry) => <Unreachable message={message} retry={retry} />}>
      <TopBar />
      <Hero />
      <main className="cd-page">
        <DataTabs />
      </main>
      <LazyDialogs />
      <Palette />
    </ConduitProvider>
  );
}

function LazyDialogs() {
  const { accountId, modelId, settings } = useConduitNav();
  const [seenAccount, setSeenAccount] = useState(() => accountId !== null);
  const [seenModel, setSeenModel] = useState(() => modelId !== null);
  const [seenSettings, setSeenSettings] = useState(() => settings !== null);
  if (accountId !== null && !seenAccount) setSeenAccount(true);
  if (modelId !== null && !seenModel) setSeenModel(true);
  if (settings !== null && !seenSettings) setSeenSettings(true);
  return (
    <Suspense fallback={null}>
      {seenAccount ? <AccountDialog /> : null}
      {seenModel ? <ModelDialog /> : null}
      {seenSettings ? <SettingsDialog /> : null}
    </Suspense>
  );
}

function DataTabs() {
  const { data, layout, tab, setTab, scope, setScope, resetsExpiring } = useTabState();
  const shown = visibleTabs(layout, TABS.map((item) => item.id));
  const active = tab && shown.includes(tab) ? tab : shown.includes(layout.defaultTab) ? layout.defaultTab : shown[0]!;
  const attention = data.pool.accounts.filter(isBlocked).length;
  const strip = useRef<HTMLElement>(null);

  return (
    <section className="cd-data" aria-label="Details" ref={strip}>
      {scope ? (
        <p className="cd-scope">
          <span>Showing {providerLabel(scope, data.pool.providerNames)} only</span>
          <Button size="sm" variant="outline" onClick={() => setScope(null)}>
            Show every provider
          </Button>
        </p>
      ) : null}
      {/* Keeping Suspense outside Tabs preserves the boundary across tab switches
          so startTransition loads lazy tab chunks without triggering a fallback flash. */}
      <Suspense
        fallback={
          <div className="cd-panel" aria-busy="true">
            <Skeleton lines={5} height="20px" />
          </div>
        }
      >
        <DataTabsContent
          strip={strip}
          shown={shown}
          active={active}
          setTab={setTab}
          resetsExpiring={resetsExpiring}
          attention={attention}
        />
      </Suspense>
    </section>
  );
}

function DataTabsContent({
  strip,
  shown,
  active,
  setTab,
  resetsExpiring,
  attention,
}: {
  strip: { current: HTMLElement | null };
  shown: readonly string[];
  active: string;
  setTab: (tab: string) => void;
  resetsExpiring: number;
  attention: number;
}) {
  // Whatever the tabs, their order or their badges, a row too wide for the screen scrolls,
  // and fades at the edge where more tabs continue. See [data-fade] in styles/app.css.
  const updateFadeRef = useRef<(() => void) | null>(null);
  const stripKey = `${shown.join()}|${resetsExpiring}|${attention}`;
  useEffect(() => {
    const list = strip.current?.querySelector<HTMLElement>(".iris-tab-list");
    if (!list) return;
    const update = () => {
      const before = list.scrollLeft > 2;
      const after = list.scrollLeft + list.clientWidth < list.scrollWidth - 2;
      list.dataset.fade = before && after ? "both" : after ? "end" : before ? "start" : "none";
    };
    updateFadeRef.current = update;
    update();
    list.addEventListener("scroll", update, { passive: true });
    const observer = new ResizeObserver(update);
    observer.observe(list);
    return () => {
      updateFadeRef.current = null;
      list.removeEventListener("scroll", update);
      observer.disconnect();
    };
  }, [strip]);
  useEffect(() => {
    updateFadeRef.current?.();
  }, [stripKey, active]);

  return (
    <Tabs
      label="Data"
      className="cd-tabs"
      value={active}
      onChange={setTab}
      tabs={shown.map((id) => TABS.find((item) => item.id === id)!).map((item) => ({
        value: item.id,
        label: item.label,
        count: item.id === "resets" ? resetsExpiring : item.id === "accounts" ? attention : undefined,
        countLabel:
          item.id === "resets" ? `${resetsExpiring} expiring soon` : item.id === "accounts" ? `${attention} need attention` : undefined,
      }))}
    >
      {(id) => {
        const View = TABS.find((item) => item.id === id)?.component;
        return View ? (
          <RenderBoundary
            resetKey={id}
            fallback={(retry) => (
              <Notice tone="danger" role="alert" action={<Button size="sm" variant="outline" onClick={retry}>Try again</Button>}>
                This view could not be shown.
              </Notice>
            )}
          >
            <View />
          </RenderBoundary>
        ) : null;
      }}
    </Tabs>
  );
}

function useTabState() {
  const conduit = useConduit();
  const resetsExpiring = conduit.data.resetWindows.filter(
    (notice) => !conduit.scope || notice.provider === conduit.scope,
  ).length;
  return { ...conduit, resetsExpiring };
}

/** First load: the page's shape, without pretending to have numbers. */
function Loading() {
  return (
    <main className="cd-page cd-page-loading" aria-busy="true" aria-label="Loading Conduit">
      <Skeleton width="min(420px, 70%)" height="34px" />
      <Skeleton width="min(620px, 90%)" height="16px" />
      <Skeleton lines={4} height="44px" />
      <Skeleton lines={5} height="20px" />
    </main>
  );
}

function Unreachable({ message, retry }: { message: string; retry: () => void }) {
  return (
    <main className="cd-page cd-page-center">
      <EmptyState
        icon={<Icon name="triangle-alert" size={22} />}
        title="Conduit is not answering"
        heading="h1"
        action={
          <Button variant="primary" onClick={retry}>
            Try again
          </Button>
        }
      >
        The dashboard could not read from the control address ({message}). Check that Conduit is running with
        <code className="cd-code"> conduit doctor</code>.
      </EmptyState>
    </main>
  );
}
