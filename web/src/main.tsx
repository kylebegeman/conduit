import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
// Order matters: Iris first, then Conduit's own layers. Runtime overrides from
// ~/.config/conduit/ui/ load after all of these (see index.html).
import "./iris/tokens.css";
import "./iris/base.css";
import "./iris/components.css";
import "./styles/fonts.css";
import "./styles/theme.css";
import "./styles/accent.css";
import "./styles/app.css";
import { App } from "./App";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
