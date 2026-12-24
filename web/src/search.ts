// Finding things by what someone types: names, other words for them, and near misses.
// Kept free of React so its one safety rule can be tested: a name never runs a command.

export interface Entry {
  id: string;
  group: string;
  label: string;
  description?: string;
  /** Other words someone might type. */
  keywords?: readonly string[];
  /** For a command that changes routing: it shows only once one of these words is typed. */
  verbs?: readonly string[];
  /** Shown before anything is typed. */
  open?: boolean;
}

const split = (text: string) => text.toLowerCase().normalize("NFKD").replace(/\p{M}/gu, "").split(/[^\p{L}\p{N}#@.]+/u).filter(Boolean);

/** True when two words are one slip apart, or two for long words: a missing, extra, wrong or swapped letter. */
function near(a: string, b: string): boolean {
  const slips = a.length >= 8 ? 2 : a.length >= 4 ? 1 : 0;
  if (!slips || Math.abs(a.length - b.length) > slips) return false;
  let before: number[] = [], last = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i += 1) {
    const row = [i];
    for (let j = 1; j <= b.length; j += 1) {
      const same = a[i - 1] === b[j - 1] ? 0 : 1;
      row[j] = Math.min(last[j]! + 1, row[j - 1]! + 1, last[j - 1]! + same);
      if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) row[j] = Math.min(row[j]!, before[j - 2]! + 1);
    }
    before = last;
    last = row;
  }
  return last[b.length]! <= slips;
}

function scoreWord(word: string, entry: Entry): number {
  const label = split(entry.label);
  if (label.some((item) => item === word)) return 100;
  if (label.some((item) => item.startsWith(word))) return 80;
  if (entry.label.toLowerCase().includes(word)) return 60;
  const keywords = (entry.keywords ?? []).flatMap(split);
  if (keywords.some((item) => item === word)) return 55;
  if (keywords.some((item) => item.startsWith(word))) return 45;
  if (keywords.some((item) => item.includes(word))) return 30;
  const words = split(entry.description ?? "");
  if (words.some((item) => item.startsWith(word))) return 25;
  if (label.some((item) => near(word, item))) return 20;
  if (keywords.some((item) => near(word, item))) return 14;
  return 0;
}

/** Every entry that matches all the words, best first. An empty query gives the entries marked open. */
export function search<T extends Entry>(entries: readonly T[], query: string, limit = 40): T[] {
  const words = split(query);
  if (!words.length) return entries.filter((entry) => entry.open);
  const found: { entry: T; score: number; index: number }[] = [];
  entries.forEach((entry, index) => {
    if (entry.verbs && !entry.verbs.some((verb) => words.some((word) => word.length > 1 && verb.startsWith(word)))) return;
    let score = 0;
    for (const word of words) {
      const part = scoreWord(word, entry);
      if (!part) return;
      score += part;
    }
    found.push({ entry, score: score / words.length, index });
  });
  return found.sort((a, b) => b.score - a.score || a.index - b.index).slice(0, limit).map((item) => item.entry);
}
