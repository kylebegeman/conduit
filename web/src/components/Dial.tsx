interface DialProps {
  label: string;
  usedPercent: number | null | undefined;
  showRemaining: boolean;
  sublabel?: string;
  size?: number;
}

export function Dial({ label, usedPercent, showRemaining, sublabel, size = 76 }: DialProps) {
  const stroke = 5;
  const r = (size - stroke) / 2;
  const circ = 2 * Math.PI * r;
  const known = usedPercent !== null && usedPercent !== undefined;
  const displayPct = known ? (showRemaining ? Math.max(0, 100 - usedPercent) : usedPercent) : 0;
  const offset = circ - (displayPct / 100) * circ;

  let color = "var(--accent)";
  if (known) {
    if (usedPercent >= 100) color = "var(--danger)";
    else if (usedPercent >= 90) color = "var(--warn)";
    else if (showRemaining && displayPct >= 50) color = "var(--ok)";
  }

  return (
    <div className="cd-dial">
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} aria-label={label}>
        <circle
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          stroke="var(--surface-subtle)"
          strokeWidth={stroke}
        />
        {known && (
          <circle
            cx={size / 2}
            cy={size / 2}
            r={r}
            fill="none"
            stroke={color}
            strokeWidth={stroke}
            strokeDasharray={circ}
            strokeDashoffset={offset}
            strokeLinecap="round"
            transform={`rotate(-90 ${size / 2} ${size / 2})`}
            style={{ transition: "stroke-dashoffset 280ms ease" }}
          />
        )}
        <text
          x="50%"
          y="50%"
          textAnchor="middle"
          dominantBaseline="central"
          fill="var(--text)"
          fontSize="14"
          fontWeight="600"
          className="cd-mono"
        >
          {known ? `${Math.round(displayPct)}%` : "—"}
        </text>
      </svg>
      <span className="cd-dial-label">{label}</span>
      {sublabel && <span className="cd-dial-sub">{sublabel}</span>}
    </div>
  );
}
