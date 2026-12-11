/** Conduit's mark: several lines joining into one. Drawn to sit beside the Lucide icons. */
export function Mark({ size = 22 }: { size?: number }) {
  return (
    <svg
      className="cd-mark"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 5h3c5 0 4 7 9 7h6" />
      <path d="M3 12h18" />
      <path d="M3 19h3c5 0 4-7 9-7" />
    </svg>
  );
}
