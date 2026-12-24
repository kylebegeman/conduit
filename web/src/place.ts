// Where the reader is, kept in the address so every view can be linked and Back works.
import type { Provider } from "./types";

export interface Place {
  /** The page, by its id in tabs/meta.ts. Null opens the reader's own first page. */
  tab: string | null;
  /** Which of its lists a page shows, where it has several. Null is the first of them. */
  show: string | null;
  /** The provider every page is narrowed to, or null for all of them. */
  scope: Provider | null;
  /** One of these is open beside the page at a time. */
  accountId: string | null;
  modelId: string | null;
  requestId: string | null;
  /** A provider to sign in to, or "new" to choose one. */
  connect: string | null;
  /** The open settings section, or null while a page is shown. */
  settings: string | null;
}

const PARAMS: Record<keyof Place, string> = {
  tab: "tab", show: "show", scope: "provider", accountId: "account", modelId: "model", requestId: "request", connect: "connect", settings: "settings",
};
const KEYS = Object.keys(PARAMS) as (keyof Place)[];

/** What closes together: only one of them can be open. */
export const NOTHING_OPEN = { accountId: null, modelId: null, requestId: null, connect: null } as const;

export function readPlace(search = location.search): Place {
  const params = new URLSearchParams(search);
  return Object.fromEntries(KEYS.map((key) => [key, params.get(PARAMS[key]) || null])) as unknown as Place;
}

/** The address for a place. Anything else in the address, such as a demo scenario, stays. */
export function placeUrl(place: Place, extra: Record<string, string | undefined> = {}): string {
  const url = new URL(location.href);
  for (const key of KEYS) {
    const value = place[key];
    if (value) url.searchParams.set(PARAMS[key], value);
    else url.searchParams.delete(PARAMS[key]);
  }
  for (const [name, value] of Object.entries(extra)) {
    if (value) url.searchParams.set(name, value);
    else url.searchParams.delete(name);
  }
  return url.pathname + url.search;
}

export const samePlace = (a: Place, b: Place) => KEYS.every((key) => a[key] === b[key]);
