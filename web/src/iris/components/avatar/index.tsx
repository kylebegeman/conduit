import { classes } from "../../internal/shared.js";
import { Icon } from "../../icons.js";
import { type CSSProperties, type MouseEvent as ReactMouseEvent, useState, useRef, useEffect } from "react";

/** Turns an avatar into its item's selection checkbox. The host owns which items are checked. */
export type AvatarCheck = {
  checked: boolean;
  /** Called with the next state. The event carries Shift and the other modifiers for range selection. */
  onCheckedChange: (checked: boolean, event: ReactMouseEvent<HTMLButtonElement>) => void;
  /** The checkbox's accessible name, naming the item: "Select Weekend plans from Ana Lima". */
  label: string;
  disabled?: boolean;
  /** -1 leaves the check out of the tab order, for a list whose rows check from the keyboard. */
  tabIndex?: number;
};

let graphemes: Intl.Segmenter | undefined;
function firstInitial(word: string): string {
  if (typeof Intl.Segmenter === "function") {
    graphemes ??= new Intl.Segmenter(undefined, { granularity: "grapheme" });
    return graphemes.segment(word).containing(0)!.segment.toUpperCase();
  }
  // Older engines still retain complete code points and following accents.
  return (word.match(/^.\p{M}*/u)?.[0] ?? "").toUpperCase();
}

/** Initials or a host-authorized photo. Decorative beside a visible name by default. */
export function Avatar({name, initials, src, alt, background, color, size,
  variant = "solid", decorative = true, check, className,
}: {
  name: string;
  initials?: string;
  /** Host-authorized image URL. Initials remain visible while loading or after failure. */
  src?: string;
  /** Accessible description when this avatar is not decorative; defaults to name. */
  alt?: string;
  background?: string;
  color?: string;
  size?: "sm" | "lg";
  /** `tint` washes the disc with the hue in light and lets the initials carry it in dark. */
  variant?: "solid" | "soft" | "tint";
  decorative?: boolean;
  /**
   * Makes the avatar its item's checkbox. Pointing at it, or a check, swaps the face for a check
   * circle at once, so checking never shifts text. A click keeps focus where it was.
   */
  check?: AvatarCheck;
  className?: string;
}) {
  const letters = initials ?? name.split(/\s+/).filter(Boolean)
    .slice(0, 2).map(firstInitial).join("");
  const looks = classes("iris-avatar", size && `iris-${size}`, variant === "soft" && "iris-soft", variant === "tint" && "iris-tint");
  const style = { ...(background ? { "--iris-hue": background } : {}), ...(color ? { color } : {}) } as CSSProperties;
  if (check) {
    return (
      <button
        type="button"
        role="checkbox"
        aria-checked={check.checked}
        aria-label={check.label}
        className={classes("iris-avatar-check", className)}
        data-size={size}
        disabled={check.disabled}
        tabIndex={check.tabIndex}
        // A pointer checks the item without taking focus, so focus stays where the keyboard left it.
        onMouseDown={(event) => event.preventDefault()}
        onClick={(event) => check.onCheckedChange(!check.checked, event)}
      >
        <span className={looks} style={style} aria-hidden="true">
          {letters || "?"}
          {src ? <AvatarPhoto key={src} src={src}/> : null}
        </span>
        <span className="iris-avatar-check-mark" aria-hidden="true">
          <Icon name="check" size={size === "lg" ? 14 : 12} />
        </span>
      </button>
    );
  }
  return (
    <span
      className={classes(looks, className)}
      style={style}
      role={decorative ? undefined : "img"}
      aria-label={decorative ? undefined : alt?.trim() || name}
      aria-hidden={decorative ? true : undefined}
    >
      {letters || "?"}
      {src ? <AvatarPhoto key={src} src={src}/> : null}
    </span>
  );
}

// A source-keyed child keeps late load/error events from changing a replacement photo.
function AvatarPhoto({src}: {src: string}) {
  const [ready, setReady] = useState(false), [failed, setFailed] = useState(false);
  const photo = useRef<HTMLImageElement>(null);
  useEffect(() => {
    // Cached images may finish before hydration installs React's event handlers.
    if (photo.current?.complete) {
      if (photo.current.naturalWidth > 0) setReady(true);
      else setFailed(true);
    }
  }, []);
  return failed ? null : <img ref={photo} className="iris-avatar-photo" src={src} alt="" aria-hidden="true"
    data-ready={ready || undefined} onLoad={()=>setReady(true)} onError={()=>setFailed(true)}/>;
}
