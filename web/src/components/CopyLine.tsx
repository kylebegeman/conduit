import { useEffect, useRef, useState } from "react";
import { Icon } from "../iris/react";
import { useConduitData } from "../store";

/** Something to paste elsewhere, shown whole. Long lines wrap, so nothing hides off to the side. */
export function CopyLine({ label, value, title }: { label: string; value: string; title?: string }) {
  const { copy } = useConduitData();
  const [copied, setCopied] = useState(false);
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  return (
    <div className="cd-copy">
      {title ? <span>{title}</span> : null}
      <pre tabIndex={0} aria-label={title ?? label}>{value}</pre>
      <button
        type="button" aria-label={`Copy ${label}`} title={`Copy ${label}`}
        onClick={async () => {
          if (!await copy(value, label)) return;
          setCopied(true);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(() => setCopied(false), 2000);
        }}
      >
        <Icon name={copied ? "check" : "copy"} size={15} />{copied ? "Copied" : "Copy"}
      </button>
    </div>
  );
}
