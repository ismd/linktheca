import { Check, X } from "lucide-react";
import type { Verdict } from "../types";

const button =
  "inline-flex h-7 w-7 items-center justify-center border transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ink/20";

type Props = {
  verdict: Verdict | null;
  /** Called with the new verdict, null when the user takes theirs back. */
  onMark: (verdict: Verdict | null) => void;
};

/** ✓ and ✗ next to an article: whether it is about the topic. */
export function MarkButtons({ verdict, onMark }: Props) {
  const relevant = verdict === "relevant";
  const irrelevant = verdict === "irrelevant";
  return (
    <div className="flex shrink-0 gap-1 self-center">
      <button
        type="button"
        aria-label="About this topic"
        aria-pressed={relevant}
        title="About this topic"
        onClick={() => onMark(relevant ? null : "relevant")}
        className={`${button} ${
          relevant
            ? "border-ink bg-ink text-paper"
            : "border-rule text-muted-foreground hover:border-ink hover:text-ink"
        }`}
      >
        <Check className="h-3.5 w-3.5" aria-hidden="true" />
      </button>
      <button
        type="button"
        aria-label="Not about this topic"
        aria-pressed={irrelevant}
        title="Not about this topic"
        onClick={() => onMark(irrelevant ? null : "irrelevant")}
        className={`${button} ${
          irrelevant
            ? "border-vermillion bg-vermillion text-paper"
            : "border-rule text-muted-foreground hover:border-vermillion hover:text-vermillion"
        }`}
      >
        <X className="h-3.5 w-3.5" aria-hidden="true" />
      </button>
    </div>
  );
}
