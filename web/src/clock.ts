// The page measures everything against the gateway's readings, and the device it is open on can be
// off. A phone that runs one second behind would take a brand-new reading for one from the future.

/** How much to add to this device's clock, from an answer that has just arrived. */
export function skewOf(evaluatedAt: string, received: number): number {
  // The answer names whole seconds. Being up to a second ahead of it does no harm.
  const off = Date.parse(evaluatedAt) + 1000 - received;
  // An answer that took its time says nothing about a clock that is a little fast.
  return off > 0 || off < -60_000 ? off : 0;
}
