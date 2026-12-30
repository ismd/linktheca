import { useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { relativeFromNow } from "@/features/library/time";
import { Button } from "@/shared/ui/button";
import { findingSource, findingTitle, percent } from "../finding";
import type { MatchView, Verdict } from "../types";
import { useSetTopicMark } from "../use-mutations";
import { useMatchesQuery } from "../use-radar";
import { MarkButtons } from "./MarkButtons";

function MaybeRow({ match: m, onMark }: { match: MatchView; onMark: (v: Verdict) => void }) {
  const f = m.finding;
  return (
    <li className="flex items-center gap-4 border-b border-rule py-3">
      <span className="w-9 shrink-0 font-mono text-xs tabular-nums text-muted-foreground">
        {m.confidence === null ? "—" : percent(m.confidence)}
      </span>
      <Link to={`/radar/matches/${m.id}`} className="group min-w-0 flex-1">
        <span className="block truncate font-body text-lg leading-snug text-ink group-hover:text-vermillion">
          {findingTitle(f)}
        </span>
        <span className="label-sc text-muted-foreground">
          {findingSource(f)} · {relativeFromNow(f.publishedAt ?? f.discoveredAt)}
        </span>
      </Link>
      <MarkButtons verdict={null} onMark={(v) => v && onMark(v)} />
    </li>
  );
}

/** The articles just below a topic's line. Radar is least sure about these, so
 * marking them teaches the topic most. */
export function MaybeSection({ topicId }: { topicId: number }) {
  const maybe = useMatchesQuery({ topicId, standing: "maybe" });
  const setMark = useSetTopicMark();
  // A marked row leaves at once, not when the lists have been read again.
  const [leaving, setLeaving] = useState<ReadonlySet<number>>(new Set());

  async function mark(findingId: number, verdict: Verdict) {
    setLeaving((ids) => new Set(ids).add(findingId));
    try {
      await setMark.mutateAsync({ topicId, findingId, verdict });
      toast(verdict === "relevant" ? "Moved to the found entries" : "Left out of this topic", {
        action: {
          label: "Undo",
          onClick: () => setMark.mutate({ topicId, findingId, verdict: null }),
        },
      });
    } catch {
      toast.error("Could not save the mark — please try again");
    } finally {
      setLeaving((ids) => new Set([...ids].filter((id) => id !== findingId)));
    }
  }

  const rows = maybe.items.filter((m) => !leaving.has(m.finding.id));
  if (rows.length === 0) return null;

  return (
    <section className="mt-16" aria-labelledby="maybe-heading">
      <div className="mb-3 flex items-center gap-4">
        <h2 id="maybe-heading" className="label-sc-lg text-ink">
          Maybe about this topic
        </h2>
        <div className="flex-1 rule-dotted" />
      </div>
      <p className="mb-3 font-body text-base text-muted-foreground">
        Radar wasn&rsquo;t sure about these. Mark them ✓ or ✗ and it learns where you draw the line.
      </p>
      <ul className="border-t border-rule">
        {rows.map((m) => (
          <MaybeRow key={m.id} match={m} onMark={(v) => mark(m.finding.id, v)} />
        ))}
      </ul>
      {maybe.hasMore && (
        <div className="mt-6 flex justify-center">
          <Button
            variant="outline"
            onClick={() => maybe.fetchNextPage()}
            disabled={maybe.isFetchingNextPage}
          >
            {maybe.isFetchingNextPage ? "Loading…" : "Load more"}
          </Button>
        </div>
      )}
    </section>
  );
}
