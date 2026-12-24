import { Suspense, useEffect, useState } from "react";
import { TopBar } from "./components/TopBar";
import { useKeptFocus } from "./focus";
import { Button, Icon, Notice, RenderBoundary, Skeleton } from "./iris/react";
import { later, readAhead } from "./later";
import { visibleTabs } from "./prefs";
import { ConduitProvider, useConduit } from "./store";
import { PAGES, TAB_META } from "./tabs";

const AccountPanel = later(() => import("./panel/AccountPanel"));
const ModelPanel = later(() => import("./panel/ModelPanel"));
const RequestPanel = later(() => import("./panel/RequestPanel"));
const ConnectPanel = later(() => import("./panel/ConnectPanel"));
const SettingsPage = later(() => import("./settings/SettingsPage"));
const Palette = later(() => import("./components/Palette"));

/**
 * The whole dashboard:
 *   TopBar      the pages, search, how fresh the readings are, the theme, Settings
 *   main        one page at a time (tabs/index.ts), or Settings (settings/index.ts)
 *   panel       one account, model, request or sign-in, beside the page
 * Where the reader is lives in the address (place.ts), so any of it can be linked.
 */
export function App() {
  return (
    <ConduitProvider loading={<Loading />} failed={(message, retry) => <Unreachable message={message} retry={retry} />}>
      <Shell />
    </ConduitProvider>
  );
}

function Shell() {
  const { layout, tab, settings, accountId, modelId, requestId, connect, paletteOpen, setPaletteOpen } = useConduit();
  const shown = visibleTabs(layout, TAB_META.map((item) => item.id));
  const first = shown.includes(layout.defaultTab) ? layout.defaultTab : shown[0]!;
  // A link to a page works even when the header leaves that page out.
  const active = tab && tab in PAGES ? tab : first;
  const Page = PAGES[active]!;
  const name = settings ? "Settings" : active === first ? "" : TAB_META.find((item) => item.id === active)!.label;
  // Once opened, search stays mounted, so closing it can hand focus back.
  const [searched, setSearched] = useState(paletteOpen);
  if (paletteOpen && !searched) setSearched(true);
  useEffect(readAhead, []);
  useKeptFocus();
  useEffect(() => { document.title = name ? `${name} · ${layout.title}` : layout.title; }, [name, layout.title]);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== "k" || !(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return;
      event.preventDefault();
      setPaletteOpen(!paletteOpen);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [paletteOpen, setPaletteOpen]);
  return (
    <>
      <a className="cd-skip" href="#cd-main">Skip to the page</a>
      <TopBar active={settings ? null : active} />
      <main id="cd-main" className="cd-page" tabIndex={-1}>
        <RenderBoundary resetKey={settings ?? active} fallback={() => <Broken what="This page" />}>
          <Suspense fallback={<div aria-busy="true"><Skeleton width="260px" height="30px" /><Skeleton lines={5} height="22px" /></div>}>
            {settings ? <SettingsPage /> : <Page />}
          </Suspense>
        </RenderBoundary>
      </main>
      <RenderBoundary resetKey={[accountId, modelId, requestId, connect, paletteOpen].join()} fallback={() => <div className="cd-broken"><Broken what="That" /></div>}>
        <Suspense fallback={null}>
          {accountId ? <AccountPanel id={accountId} />
            : modelId ? <ModelPanel id={modelId} />
            : requestId ? <RequestPanel id={requestId} />
            : connect ? <ConnectPanel /> : null}
          {searched ? <Palette /> : null}
        </Suspense>
      </RenderBoundary>
    </>
  );
}

/** A part of the page could not load or draw. Only a fresh page can fetch it again. */
function Broken({ what }: { what: string }) {
  return (
    <Notice tone="danger" role="alert" action={<Button size="sm" variant="outline" onClick={() => location.reload()}>Reload the page</Button>}>
      {what} could not be shown. Conduit may have stopped, or a new version is running.
    </Notice>
  );
}

/** First load: the page's shape, without pretending to have numbers. */
function Loading() {
  return (
    <main className="cd-page cd-loading" aria-busy="true" aria-label="Loading Conduit">
      <Skeleton width="min(420px, 70%)" height="38px" />
      <Skeleton width="min(560px, 90%)" height="16px" />
      <Skeleton lines={4} height="44px" />
    </main>
  );
}

function Unreachable({ message, retry }: { message: string; retry: () => void }) {
  return (
    <main className="cd-page cd-center">
      <div className="cd-empty">
        <Icon name="triangle-alert" size={24} />
        <h1>Conduit is not answering</h1>
        <p>{/[.!?]$/.test(message) ? message : `${message}.`} Start it with <code className="cd-code">conduit serve</code>, or run <code className="cd-code">conduit doctor</code> to see what is wrong.</p>
        <Button variant="primary" onClick={retry}>Try again</Button>
      </div>
    </main>
  );
}
