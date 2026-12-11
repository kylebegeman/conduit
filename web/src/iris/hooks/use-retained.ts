import { useRef } from "react";

/**
 * The value, or while it is absent the last one that was present. A surface that animates
 * away keeps showing what it held, such as a Dialog whose subject the host just cleared:
 * `const shown = useRetained(target)` with `open={Boolean(target)}`.
 */
export function useRetained<T>(value: T | null | undefined): T | null | undefined {
  const last = useRef(value);
  if (value !== null && value !== undefined) last.current = value;
  return value ?? last.current;
}
