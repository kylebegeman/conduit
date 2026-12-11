import { useEffect, useId, useRef, useState, type ReactNode } from "react";

/** Display motion only; accessible values always describe the host's current measurement. */
function useAnimatedValue(value: number | null, element: React.RefObject<HTMLElement | null>) {
  const [shown, setShown] = useState(value);
  const current = useRef(value);
  useEffect(() => {
    const host = element.current;
    const view = host?.ownerDocument.defaultView;
    const motion = view?.matchMedia?.("(prefers-reduced-motion: reduce)");
    let frame = 0;
    const settle = () => {
      if (frame) view?.cancelAnimationFrame(frame);
      current.current = value;
      setShown(value);
    };
    if (!host || !view || !view.requestAnimationFrame || motion?.matches || host.ownerDocument.hidden || value === null || current.current === null || current.current === value) {
      settle();
      return;
    }
    const token = view.getComputedStyle(host).getPropertyValue("--iris-t-data").trim();
    const duration = token ? parseFloat(token) * (token.endsWith("ms") ? 1 : 1000) : 800;
    const from = current.current;
    let started: number | undefined;
    const step = (at: number) => {
      started ??= at;
      const progress = Math.min(1, (at - started) / (Number.isFinite(duration) && duration > 0 ? duration : 800));
      current.current = from + (value - from) * (1 - (1 - progress) ** 3);
      setShown(current.current);
      if (progress < 1) frame = view.requestAnimationFrame(step);
    };
    const visibility = () => { if (host.ownerDocument.hidden) settle(); };
    const preference = () => { if (motion?.matches) settle(); };
    frame = view.requestAnimationFrame(step);
    host.ownerDocument.addEventListener("visibilitychange", visibility);
    motion?.addEventListener("change", preference);
    return () => {
      view.cancelAnimationFrame(frame);
      host.ownerDocument.removeEventListener("visibilitychange", visibility);
      motion?.removeEventListener("change", preference);
    };
  }, [value, element]);
  // Unknown never interpolates from the previous reading, including before the effect runs.
  return value === null ? null : shown ?? value;
}

/** Smooth numeric updates with an immediate, non-animated accessible value. */
export function AnimatedNumber({ value, format = (n) => Math.round(n).toLocaleString(), className = "" }: {
  value: number;
  format?: (value: number) => string;
  className?: string;
}) {
  const ref = useRef<HTMLSpanElement>(null);
  const target = Number.isFinite(value) ? value : null;
  const shown = useAnimatedValue(target, ref);
  return <span ref={ref} className={`iris-animated-number ${className}`}>
    <span className="iris-sr-only">{target === null ? "Unknown" : format(target)}</span>
    <span aria-hidden="true">{shown === null ? "Unknown" : format(shown)}</span>
  </span>;
}

/** A bounded capacity instrument. Null is unavailable; the host supplies units and reset policy. */
export function CapacityDial({ label, value, max = 100, unit = "%", valueLabel, caption, description, tone = "accent", size = "md" }: {
  label: string;
  value: number | null;
  max?: number;
  unit?: string;
  valueLabel?: string;
  caption?: string;
  description?: ReactNode;
  tone?: "accent" | "secondary" | "ok" | "warn" | "danger";
  size?: "md" | "lg";
}) {
  const id = useId();
  const ref = useRef<HTMLDivElement>(null);
  const total = Number.isFinite(max) && max > 0 ? max : 100;
  const target = value !== null && Number.isFinite(value) ? Math.min(total, Math.max(0, value)) : null;
  const shown = useAnimatedValue(target, ref);
  const text = valueLabel ?? (target === null ? "Not reported" : `${Math.round(target)}${unit}`);
  const ratio = shown === null ? 0 : shown / total;
  return <div ref={ref} className="iris-capacity-dial" data-tone={tone} data-size={size} data-unknown={target === null || undefined}>
    <span id={`${id}-label`} className="iris-dial-label">{label}</span>
    {target !== null ? <meter className="iris-sr-only" min={0} max={total} value={target} aria-labelledby={`${id}-label`} aria-valuetext={text} aria-describedby={description ? `${id}-description` : undefined} /> : <span className="iris-sr-only">Not reported</span>}
    <div className="iris-dial-face" aria-hidden="true">
      <svg viewBox="0 0 120 108" focusable="false">
        <circle className="iris-dial-track" cx="60" cy="60" r="48" pathLength="100" strokeDasharray="75 100" transform="rotate(135 60 60)" />
        {target !== null ? <circle className="iris-dial-fill" cx="60" cy="60" r="48" pathLength="100" strokeDasharray={`${75 * ratio} 100`} transform="rotate(135 60 60)" style={{ opacity: ratio > 0 ? 1 : 0 }} /> : null}
        {[0, 0.25, 0.5, 0.75, 1].map((tick) => <line key={tick} className="iris-dial-tick" x1="60" y1="22" x2="60" y2="25" transform={`rotate(${-135 + tick * 270} 60 60)`} />)}
      </svg>
      <span className="iris-dial-reading">{shown === null ? <span className="iris-dial-unknown">Unknown</span> : <><strong>{Math.round(shown)}</strong><small>{unit}</small></>}</span>
      <span className="iris-dial-value-label">{caption ?? text}</span>
    </div>
    {description ? <span id={`${id}-description`} className="iris-dial-description">{description}</span> : null}
  </div>;
}
