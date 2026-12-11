import { Suspense, lazy, useEffect, useState } from "react";
import { useConduit } from "../store";

const LazyPaletteDialog = lazy(() => import("./PaletteDialog").then((m) => ({ default: m.PaletteDialog })));

/** Command-K: jump to any tab, settings section, provider, account or model. */
export function Palette() {
  const { paletteOpen, setPaletteOpen } = useConduit();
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

  if (!loaded) return null;
  return (
    <Suspense fallback={null}>
      <LazyPaletteDialog />
    </Suspense>
  );
}
