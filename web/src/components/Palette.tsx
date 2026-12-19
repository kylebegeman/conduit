import { Suspense, lazy, useEffect, useState } from "react";
import { useConduitData, useConduitNav } from "../store";

const LazyPaletteDialog = lazy(() => import("./PaletteDialog").then((m) => ({ default: m.PaletteDialog })));

/** Command-K: jump to any tab, settings section, provider, account or model. */
export function Palette() {
  const { setPaletteOpen } = useConduitData();
  const { paletteOpen } = useConduitNav();
  const [loaded, setLoaded] = useState(paletteOpen);

  if (paletteOpen && !loaded) setLoaded(true);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setPaletteOpen(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [setPaletteOpen]);

  return (
    <Suspense fallback={null}>
      {loaded ? <LazyPaletteDialog /> : null}
    </Suspense>
  );
}
