import { useEffect, useRef, useState, type CSSProperties } from "react";
import { Icon } from "../iris/react";
import { accentClash, ACCENTS, isHexColor } from "../prefs";

/**
 * Chooses the accent color: a preset, or any color from the system picker.
 * Presets are listed in ACCENTS (prefs.ts). The value is "plum", "cobalt" or #rrggbb.
 */
export function AccentPicker({ value, onChange }: { value: string; onChange: (accent: string) => void }) {
  const preset = ACCENTS.some((item) => item.value.toLowerCase() === value.toLowerCase());
  const custom = !preset && isHexColor(value) ? value : null;
  const [draft, setDraft] = useState(custom ?? "#006387");
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => {
    if (custom) setDraft(custom);
  }, [custom]);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  // The system picker reports every movement of the pointer; save once it settles.
  const pick = (color: string) => {
    setDraft(color);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => onChange(color.toLowerCase()), 160);
  };

  const clash = custom ? accentClash(custom) : null;
  return (
    <>
    <div className="cd-swatches" role="radiogroup" aria-label="Accent color">
      {ACCENTS.map((item) => (
        <label key={item.value} className="cd-swatch" title={item.label}>
          <input
            type="radio"
            name="cd-accent"
            value={item.value}
            aria-label={item.label}
            checked={value.toLowerCase() === item.value.toLowerCase()}
            onChange={() => onChange(item.value)}
          />
          <span className="cd-swatch-dot" style={{ "--cd-swatch": item.color } as CSSProperties}>
            <Icon name="check" size={16} />
          </span>
        </label>
      ))}
      <label className="cd-swatch cd-swatch-custom" title="Custom color" data-selected={custom ? true : undefined}>
        <input
          type="color"
          aria-label="Custom accent color"
          value={custom ?? draft}
          onChange={(event) => pick(event.target.value)}
        />
        {custom ? (
          // The chosen color as it is actually drawn, with ink that is readable on it.
          <span
            className="cd-swatch-dot"
            style={{ "--cd-swatch": "var(--iris-ui-accent)", color: "var(--iris-ui-on-accent)" } as CSSProperties}
          >
            <Icon name="check" size={16} />
          </span>
        ) : (
          <span className="cd-swatch-dot" data-empty="">
            <Icon name="pencil-line" size={15} />
          </span>
        )}
      </label>
    </div>
    <p className="cd-own cd-tone" data-tone="warn" role="status">{clash ? `This is close to ${clash}, so the drawings are harder to read.` : ""}</p>
    </>
  );
}
