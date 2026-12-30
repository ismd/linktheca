import type { MatchFinding } from "./types";

function host(url: string): string {
  try {
    return new URL(url).host.replace(/^www\./, "");
  } catch {
    return url;
  }
}

/** What to call a finding whose feed gave no title. */
export function findingTitle(f: MatchFinding): string {
  return f.title ?? host(f.url);
}

export function findingSource(f: MatchFinding): string {
  return f.feedTitle ?? host(f.url);
}

/** Radar's confidence in per cent. Never 0% or 100%: it is never that sure.
 * Rounded down, so that what just misses a match at 50% does not say 50%. */
export function percent(confidence: number): string {
  return `${Math.min(99, Math.max(1, Math.floor(confidence * 100)))}%`;
}
