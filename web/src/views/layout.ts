// How the grouped views (dials, bars) are set out. With a handful of accounts every
// provider sits in one row and each account is drawn large. As the pool grows the drawings
// shrink, then each provider's accounts wrap onto more lines, then the providers themselves
// wrap, so the band stays as short as it can whatever the number of accounts.

/** How tightly a pool has to be drawn, from how many accounts it holds. */
export type Density = "roomy" | "snug" | "dense";

export const densityOf = (accounts: number): Density => (accounts <= 12 ? "roomy" : accounts <= 32 ? "snug" : "dense");

/** The narrowest an account's slot may get, and the most it is worth giving it. */
const LIMITS: Record<Density, { min: number; most: number }> = {
  roomy: { min: 88, most: Infinity },
  snug: { min: 80, most: 112 },
  dense: { min: 64, most: 84 },
};

// A provider's heading and the space under it, and the space between two rows of providers.
const HEAD = 70;
const ROW_GAP = 12;

export interface GroupsLayout {
  /** Which providers (by index) share each row, top to bottom. */
  rows: number[][];
  /** How many accounts across each provider is set. */
  columns: number[];
  /** The width one account's drawing may take, in px. The same for every account. */
  slot: number;
  /** How many lines of accounts a provider is folded into. */
  depth: number;
}

interface Request {
  /** The width available to a row of providers, in px. */
  width: number;
  /** Accounts per provider, in the order they are drawn. */
  counts: number[];
  density: Density;
  /** A provider's inset on each side, and the gap between two accounts. */
  pad: number;
  gap: number;
  /** The widest a slot is worth being: the drawing's own largest size. */
  ideal: number;
  /** The height of one line of accounts, given the slot it gets and the depth it is folded to. */
  lineHeight: (slot: number, depth: number) => number;
}

/**
 * Picks the arrangement that keeps the band shortest while every drawing stays at least
 * as wide as its density allows. Arrangements within an eighth of the shortest count as
 * equal, and the one with the largest drawings wins. A small pool never has a provider
 * folded onto two lines if there is a way to avoid it.
 */
export function layoutGroups({ width, counts, density, pad, gap, ideal, lineHeight }: Request): GroupsLayout {
  const { min, most } = LIMITS[density];
  const cap = Math.min(ideal, most);
  const deepest = Math.max(1, ...counts);
  const found: (GroupsLayout & { height: number })[] = [];
  let last = "";

  for (let depth = 1; depth <= deepest; depth += 1) {
    const columns = counts.map((count) => Math.max(1, Math.ceil(count / depth)));
    const key = columns.join(",");
    if (key === last) continue;
    last = key;
    const widest = Math.max(...columns);
    const all = columns.reduce((sum, n) => sum + n, 0);
    // Let a row hold anything from the widest single provider up to every provider at once.
    for (let limit = widest; limit <= all; limit += 1) {
      const rows = fill(columns, limit);
      const slot = Math.min(
        ...rows.map((row) => {
          const across = row.reduce((sum, index) => sum + columns[index]!, 0);
          return (width - row.length * 2 * pad - (across - row.length) * gap) / across;
        }),
      );
      if (slot < min) continue;
      const size = Math.min(slot, cap);
      const height =
        rows.reduce(
          (sum, row) =>
            sum + HEAD + Math.max(...row.map((index) => Math.ceil(counts[index]! / columns[index]!))) * lineHeight(size, depth),
          0,
        ) +
        (rows.length - 1) * ROW_GAP;
      found.push({ rows, columns, slot: size, depth, height });
    }
  }

  if (found.length === 0) {
    // Nothing fits at the smallest size: one provider to a row, as many across as will go.
    const across = Math.max(1, Math.floor((width - 2 * pad + gap) / (min + gap)));
    return {
      rows: counts.map((_, index) => [index]),
      columns: counts.map((count) => Math.min(count, across)),
      slot: Math.max(40, (width - 2 * pad - (across - 1) * gap) / across),
      depth: Math.ceil(deepest / across),
    };
  }

  const unfolded = density === "roomy" ? found.filter((option) => option.depth === 1) : [];
  const options = unfolded.length ? unfolded : found;
  const shortest = Math.min(...options.map((option) => option.height));
  return options
    .filter((option) => option.height <= shortest * 1.125)
    .sort((a, b) => b.slot - a.slot || a.height - b.height || a.rows.length - b.rows.length)[0]!;
}

/** Sets providers into rows in order, starting a new row when the next would not fit. */
function fill(columns: number[], limit: number): number[][] {
  const rows: number[][] = [];
  let row: number[] = [];
  let used = 0;
  columns.forEach((n, index) => {
    if (row.length && used + n > limit) {
      rows.push(row);
      row = [];
      used = 0;
    }
    row.push(index);
    used += n;
  });
  if (row.length) rows.push(row);
  return rows;
}
