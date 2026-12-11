import { type HTMLAttributes, Fragment, type ReactNode } from "react";
import { classes } from "../../internal/shared.js";

export function KeyboardKey(props: HTMLAttributes<HTMLElement>) {
  return <kbd {...props} className="iris-kbd" />;
}

/** How a shortcut's keys combine: alternatives, keys held together, or keys pressed in turn. */
export type ShortcutJoin = "/" | "+" | "then";

const spokenJoins: Record<ShortcutJoin, string> = { "/": "or", "+": "plus", then: "then" };

/** One shortcut's keys, joined visibly and in words for assistive technology. */
export function KeyboardShortcut({
  keys,
  join = "+",
  className,
}: {
  keys: readonly string[];
  /** `/` separates alternatives, `+` keys held together and `then` keys pressed in turn. */
  join?: ShortcutJoin;
  className?: string;
}) {
  return (
    <span className={classes("iris-shortcut", className)}>
      {keys.map((key, index) => (
        <Fragment key={index}>
          {index ? (
            <span className="iris-shortcut-join">
              {join === "then" ? (
                "then"
              ) : (
                <>
                  <span aria-hidden="true">{join}</span>
                  <span className="iris-sr-only">{spokenJoins[join]}</span>
                </>
              )}
            </span>
          ) : null}
          <kbd className="iris-kbd">{key}</kbd>
        </Fragment>
      ))}
    </span>
  );
}

export type ShortcutListItem = { keys: readonly string[]; join?: ShortcutJoin; action: ReactNode };

/** Shortcuts beside what they do, for a keyboard shortcuts page. Narrow lists stack each pair. */
export function ShortcutList({
  items,
  className,
}: {
  items: readonly ShortcutListItem[];
  className?: string;
}) {
  return (
    <dl className={classes("iris-shortcut-list", className)}>
      {items.map((item, index) => (
        <div key={index}>
          <dt>
            <KeyboardShortcut keys={item.keys} join={item.join} />
          </dt>
          <dd>{item.action}</dd>
        </div>
      ))}
    </dl>
  );
}
