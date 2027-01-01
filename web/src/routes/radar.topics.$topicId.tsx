import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";
import { ApiError } from "@/shared/api/errors";
import { PageBackLink } from "@/shared/layout/PageBackLink";
import { Button } from "@/shared/ui/button";
import { useTopicQuery, useMatchesFollow, useMatchesQuery } from "@/features/radar/use-radar";
import { useUpdateTopic, useDeleteTopic } from "@/features/radar/use-mutations";
import { TopicHeader } from "@/features/radar/components/TopicHeader";
import { StatsLine } from "@/features/radar/components/StatsLine";
import { MatchGrid } from "@/features/radar/components/MatchGrid";
import { MatchGridSkeleton } from "@/features/radar/components/MatchGridSkeleton";
import { EmptyTopicMatches } from "@/features/radar/components/EmptyTopicMatches";
import { MaybeSection } from "@/features/radar/components/MaybeSection";
import { PreparingNote } from "@/features/radar/components/PreparingNote";
import { EditTopicDialog } from "@/features/radar/components/EditTopicDialog";
import { DeleteTopicConfirm } from "@/features/radar/components/DeleteTopicConfirm";
import { ErrorPanel } from "@/shared/ui/ErrorPanel";

export default function TopicRoute() {
  return (
    <>
      <PageBackLink to="/radar/topics">Back to topics</PageBackLink>
      <Topic />
    </>
  );
}

function Topic() {
  const { topicId } = useParams();
  const id = Number(topicId);
  const topic = useTopicQuery(id);
  const matches = useMatchesQuery({ topicId: id });
  const stats = topic.data?.stats;
  useMatchesFollow(stats && `${stats.totalCount} ${stats.maybeCount}`);
  const update = useUpdateTopic();
  const del = useDeleteTopic();
  const navigate = useNavigate();
  const [editOpen, setEditOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);

  if (Number.isNaN(id) || id <= 0) {
    return <div className="p-8 font-body text-muted-foreground">Invalid topic id.</div>;
  }

  if (topic.isLoading) {
    return (
      <div className="px-4 lg:px-8 pt-10" aria-label="Loading topic">
        <div className="skeleton h-12 w-3/4 mb-6" />
        <div className="skeleton h-4 w-1/2 mb-10" />
      </div>
    );
  }

  if (topic.isError) {
    const notFound = topic.error instanceof ApiError && topic.error.status === 404;
    return (
      <div className="px-4 lg:px-8 pt-10">
        {notFound ? (
          <div className="text-center py-20">
            <h1 className="display-tight text-3xl text-ink mb-3">Topic not found</h1>
            <Link to="/radar/topics" className="back-link">← Back to topics</Link>
          </div>
        ) : (
          <p className="font-body text-muted-foreground">Couldn&rsquo;t load this topic.</p>
        )}
      </div>
    );
  }

  const t = topic.data!;

  function onTogglePause() {
    update.mutate(
      { id: t.id, input: { isActive: !t.isActive } },
      {
        onError: () => toast.error("Could not update — please try again"),
      },
    );
  }

  function onDeleteConfirmed() {
    del.mutate(t.id, {
      onSuccess: () => {
        toast.success("Topic deleted");
        navigate("/radar");
      },
      onError: () => toast.error("Could not delete — please try again"),
    });
  }

  return (
    <div className="px-4 lg:px-8 pt-10 pb-20">
      <TopicHeader
        topic={t}
        onEdit={() => setEditOpen(true)}
        onTogglePause={onTogglePause}
        onDelete={() => setDeleteOpen(true)}
        togglePending={update.isPending}
      />
      <StatsLine topic={t} />
      {t.checking && (
        <p role="status" className="font-body italic text-base text-muted-foreground">
          Radar is reading the stored articles for this topic
          {t.leftToCheck ? `, ${t.leftToCheck} to go` : ""}.
        </p>
      )}
      {t.isActive && <PreparingNote />}

      <div className="rule-thick my-8" />

      <div className="flex items-center gap-4 mb-8">
        <div className="label-sc-lg text-ink">Found entries</div>
        <div className="flex-1 rule-dotted" />
        <div className="label-sc text-muted-foreground">
          {matches.items.length} shown
        </div>
      </div>

      {matches.isLoading ? (
        <MatchGridSkeleton count={3} />
      ) : matches.isError ? (
        <ErrorPanel
          message={
            matches.error instanceof Error
              ? matches.error.message
              : "Failed to load matches"
          }
          onRetry={() => matches.refetch()}
        />
      ) : matches.items.length === 0 ? (
        <EmptyTopicMatches checking={t.checking} />
      ) : (
        <>
          <MatchGrid matches={matches.items} />
          {matches.hasMore && (
            <div className="flex justify-center mt-10">
              <Button
                variant="outline"
                onClick={() => matches.fetchNextPage()}
                disabled={matches.isFetchingNextPage}
              >
                {matches.isFetchingNextPage ? "Loading…" : "Load more"}
              </Button>
            </div>
          )}
        </>
      )}

      <MaybeSection topicId={t.id} />

      <EditTopicDialog topic={t} open={editOpen} onOpenChange={setEditOpen} />
      <DeleteTopicConfirm
        open={deleteOpen}
        topicName={t.name}
        pending={del.isPending}
        onOpenChange={setDeleteOpen}
        onConfirm={onDeleteConfirmed}
      />
    </div>
  );
}
