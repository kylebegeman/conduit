import { useEffect, useMemo, useRef, useState } from "react";
import type { DashboardPayload } from "../types";
import { accountTitle, providerLabel } from "../format";

export interface PaletteItem {
  id: string;
  group: string;
  label: string;
  hint?: string;
  run: () => void;
}

interface CommandPaletteProps {
  open: boolean;
  onClose: () => void;
  data: DashboardPayload | null;
  views: Array<{ id: string; label: string; description: string }>;
  onNavigate: (viewId: string) => void;
  onRefresh: () => void;
  onCheckNow: () => void;
  onToggleTheme: () => void;
}

export function CommandPalette({
  open,
  onClose,
  data,
  views,
  onNavigate,
  onRefresh,
  onCheckNow,
  onToggleTheme,
}: CommandPaletteProps) {
  const [query, setQuery] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      requestAnimationFrame(() => inputRef.current?.focus());
    }
  }, [open]);

  const items = useMemo<PaletteItem[]>(() => {
    const out: PaletteItem[] = [];
    for (const v of views) {
      out.push({
        id: `view:${v.id}`,
        group: "Views",
        label: v.label,
        hint: v.description,
        run: () => onNavigate(v.id),
      });
    }
    out.push(
      { id: "act:refresh", group: "Actions", label: "Refresh cached data", hint: "No upstream poll", run: onRefresh },
      { id: "act:check", group: "Actions", label: "Check subscription allowance now", hint: "Coordinated refresh", run: onCheckNow },
      { id: "act:theme", group: "Actions", label: "Cycle appearance (system / light / dark)", run: onToggleTheme },
    );
    for (const a of data?.pool.accounts ?? []) {
      out.push({
        id: `acct:${a.name}`,
        group: "Subscriptions",
        label: accountTitle(a),
        hint: `${providerLabel(a.provider)} · ${a.state} · P${a.priority}`,
        run: () => onNavigate("limits"),
      });
    }
    for (const m of data?.availability ?? []) {
      out.push({
        id: `model:${m.id}`,
        group: "Models",
        label: m.id,
        hint: `${providerLabel(m.provider)} · ${m.state}`,
        run: () => onNavigate("models"),
      });
    }
    return out;
  }, [data, views, onNavigate, onRefresh, onCheckNow, onToggleTheme]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items.slice(0, 14);
    return items
      .filter((it) => `${it.group} ${it.label} ${it.hint ?? ""}`.toLowerCase().includes(q))
      .slice(0, 14);
  }, [items, query]);

  if (!open) return null;

  return (
    <div className="cd-overlay" onClick={onClose}>
      <div className="cd-modal" onClick={(e) => e.stopPropagation()} role="dialog" aria-label="Command palette">
        <input
          ref={inputRef}
          className="cd-input"
          placeholder="Jump to view, subscription account, model, or action..."
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") onClose();
            if (e.key === "Enter" && filtered[0]) {
              filtered[0].run();
              onClose();
            }
          }}
        />
        <div className="cd-stack" style={{ gap: 2 }}>
          {filtered.length === 0 && <div className="cd-muted" style={{ padding: 8 }}>No matches.</div>}
          {filtered.map((item) => (
            <button
              key={item.id}
              type="button"
              className="cd-nav-btn"
              onClick={() => {
                item.run();
                onClose();
              }}
            >
              <span>
                <span className="cd-muted" style={{ marginRight: 8, fontSize: 11 }}>{item.group}</span>
                {item.label}
              </span>
              {item.hint && <span className="cd-muted" style={{ fontSize: 11.5 }}>{item.hint}</span>}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}
