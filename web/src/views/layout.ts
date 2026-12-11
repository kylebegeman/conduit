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
  const n = counts.length;
  let deepest = 1;
  for (let i = 0; i < n; i += 1) {
    if (counts[i]! > deepest) deepest = counts[i]!;
  }

  // Flat candidate storage avoids allocating rows[][] and columns[] for rejected options.
  const candDepth: number[] = [];
  const candLimit: number[] = [];
  const candSlot: number[] = [];
  const candHeight: number[] = [];
  const candRows: number[] = [];
  let shortest = Infinity;

  const cols = new Array<number>(n);
  const prevCols = new Array<number>(n);
  const linesPerProv = new Array<number>(n);
  const rowLines = new Array<number>(n);
  const twoPad = 2 * pad;

  for (let depth = 1; n > 0 && depth <= deepest; depth += 1) {
    let changed = depth === 1;
    let widest = 0;
    let all = 0;
    for (let i = 0; i < n; i += 1) {
      const c = Math.max(1, Math.ceil(counts[i]! / depth));
      cols[i] = c;
      if (!changed && c !== prevCols[i]) changed = true;
      if (c > widest) widest = c;
      all += c;
    }
    if (!changed) continue;
    for (let i = 0; i < n; i += 1) {
      prevCols[i] = cols[i]!;
      linesPerProv[i] = Math.ceil(counts[i]! / cols[i]!);
    }

    // Let a row hold anything from the widest single provider up to every provider at once.
    // Jumping limit to the smallest overflow skips every intermediate limit with an identical partition.
    for (let limit = widest; limit <= all; ) {
      let rowCount = 0;
      let rowLen = 0;
      let used = 0;
      let rowMaxLines = 0;
      let minSlot = Infinity;
      let nextLimit = Infinity;

      for (let i = 0; i < n; i += 1) {
        const c = cols[i]!;
        const provLines = linesPerProv[i]!;
        if (rowLen > 0 && used + c > limit) {
          const overflow = used + c;
          if (overflow < nextLimit) nextLimit = overflow;
          const rowSlot = (width - rowLen * twoPad - (used - rowLen) * gap) / used;
          if (rowSlot < minSlot) minSlot = rowSlot;
          rowLines[rowCount] = rowMaxLines;
          rowCount += 1;
          rowLen = 1;
          used = c;
          rowMaxLines = provLines;
        } else {
          rowLen += 1;
          used += c;
          if (provLines > rowMaxLines) rowMaxLines = provLines;
        }
      }
      if (rowLen > 0) {
        const rowSlot = (width - rowLen * twoPad - (used - rowLen) * gap) / used;
        if (rowSlot < minSlot) minSlot = rowSlot;
        rowLines[rowCount] = rowMaxLines;
        rowCount += 1;
      }

      if (minSlot >= min) {
        const size = Math.min(minSlot, cap);
        const lh = lineHeight(size, depth);
        let height = 0;
        for (let r = 0; r < rowCount; r += 1) {
          height += HEAD + rowLines[r]! * lh;
        }
        height += (rowCount - 1) * ROW_GAP;
        candDepth.push(depth);
        candLimit.push(limit);
        candSlot.push(size);
        candHeight.push(height);
        candRows.push(rowCount);
        if (height < shortest) shortest = height;
      }

      if (nextLimit === Infinity) break;
      limit = nextLimit;
    }

    // In roomy mode, any unfolded (depth === 1) solution supersedes all folded ones.
    if (density === "roomy" && depth === 1 && candDepth.length > 0) break;
  }

  if (candDepth.length === 0) {
    // Nothing fits at the smallest size: one provider to a row, as many across as will go.
    const across = Math.max(1, Math.floor((width - twoPad + gap) / (min + gap)));
    return {
      rows: counts.map((_, index) => [index]),
      columns: counts.map((count) => Math.min(count, across)),
      slot: Math.max(40, (width - twoPad - (across - 1) * gap) / across),
      depth: Math.ceil(deepest / across),
    };
  }

  const maxHeight = shortest * 1.125;
  let best = -1;
  for (let i = 0; i < candDepth.length; i += 1) {
    const h = candHeight[i]!;
    if (h > maxHeight) continue;
    if (
      best === -1 ||
      candSlot[i]! > candSlot[best]! ||
      (candSlot[i]! === candSlot[best]! &&
        (h < candHeight[best]! || (h === candHeight[best]! && candRows[i]! < candRows[best]!)))
    ) {
      best = i;
    }
  }

  const bestDepth = candDepth[best]!;
  const columns = new Array<number>(n);
  for (let i = 0; i < n; i += 1) {
    columns[i] = Math.max(1, Math.ceil(counts[i]! / bestDepth));
  }
  return {
    rows: fill(columns, candLimit[best]!),
    columns,
    slot: candSlot[best]!,
    depth: bestDepth,
  };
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
