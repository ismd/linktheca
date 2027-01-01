import { useEffect, useRef } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { ApiError } from "@/shared/api/errors";
import { PageBackLink } from "@/shared/layout/PageBackLink";
import { Button } from "@/shared/ui/button";
import { percent } from "../finding";
import { useMatchQuery } from "../use-radar";
import { useMarkMatchSeen, useSetTopicMark } from "../use-mutations";
import type { MatchView, Verdict } from "../types";
import { FindingArticle, ReaderError, ReaderSkeleton } from "./FindingArticle";

/** Asks whether the match is about its topic; the answer moves the line between
 * what the topic shows and what it doesn't. */
function MatchVerdict({ match: m }: { match: MatchView }) {
  const setMark = useSetTopicMark();
  // Show the answer right away rather than after the match is read again.
  const verdict = setMark.isPending ? setMark.variables.verdict : m.verdict;

  function mark(v: Verdict | null) {
    setMark.mutate(
      { topicId: m.topicId, findingId: m.finding.id, verdict: v },
      { onError: () => toast.error("Could not save the mark — please try again") },
    );
  }

  const undo = (
    <Button variant="ghost" size="sm" onClick={() => mark(null)} disabled={setMark.isPending}>
      Undo
    </Button>
  );

  return (
    <div
      className="mb-10 flex flex-wrap items-center gap-x-4 gap-y-2 border-y border-rule py-3 wrap-anywhere"
      aria-live="polite"
    >
      {verdict === null ? (
        <>
          <span className="label-sc text-ink-3">Is this about {m.topicName}?</span>
          {m.confidence !== null && (
            <span className="label-sc text-muted-foreground">
              Radar says {percent(m.confidence)}
            </span>
          )}
          <div className="flex gap-2">
            <Button variant="outline" size="sm" onClick={() => mark("relevant")} disabled={setMark.isPending}>
              ✓ About it
            </Button>
            <Button variant="outline" size="sm" onClick={() => mark("irrelevant")} disabled={setMark.isPending}>
              ✗ Not about it
            </Button>
          </div>
        </>
      ) : verdict === "relevant" ? (
        <>
          <span className="label-sc text-ink">✓ Marked as about {m.topicName}</span>
          {undo}
        </>
      ) : (
        <>
          <span className="label-sc text-vermillion">
            ✗ Left out of {m.topicName}, which is stricter now
          </span>
          {undo}
        </>
      )}
    </div>
  );
}

type Props = { matchId: number };

export function MatchReader({ matchId }: Props) {
  const q = useMatchQuery(matchId);
  const mark = useMarkMatchSeen();
  const marked = useRef(false);

  useEffect(() => {
    if (q.data && q.data.state === "new" && !marked.current) {
      marked.current = true;
      mark.mutate(matchId);
    }
  }, [q.data, mark, matchId]);

  if (q.isLoading) {
    return <ReaderSkeleton label="Loading match" />;
  }

  if (q.isError) {
    return (
      <>
        <PageBackLink to="/radar">Back to radar</PageBackLink>
        <ReaderError
          notFound={q.error instanceof ApiError && q.error.status === 404}
          notFoundTitle="Match not found"
          failure="Couldn’t load this match."
        />
      </>
    );
  }

  const m = q.data!;
  const topicPath = `/radar/topics/${m.topicId}`;

  return (
    <>
      <PageBackLink to={topicPath}>Back to {m.topicName}</PageBackLink>
      <FindingArticle
        finding={m.finding}
        stamps={
          <Link
            to={topicPath}
            className="stamp whitespace-normal wrap-anywhere text-ink hover:text-vermillion"
          >
            {m.topicName}
          </Link>
        }
        aside={<MatchVerdict match={m} />}
      />
    </>
  );
}
