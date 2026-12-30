import { useEffect, useRef } from "react";
import {
  keepPreviousData,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  listTopics,
  getTopic,
  listMatches,
  getMatch,
  getFinding,
  getStatus,
  previewTopic,
  listFeeds,
  listTopicMarks,
} from "./api";
import { PAGE_SIZE, type MatchFilters, type MatchList, type TopicMark } from "./types";

export const radarKeys = {
  all: ["radar"] as const,
  topics: ["radar", "topics"] as const,
  topic: (id: number) => ["radar", "topic", id] as const,
  matches: (filters: MatchFilters) => ["radar", "matches", filters] as const,
  match: (id: number) => ["radar", "match", id] as const,
  finding: (id: number) => ["radar", "finding", id] as const,
  status: ["radar", "status"] as const,
  feeds: ["radar", "feeds"] as const,
  topicPreview: (description: string, except: string, marks: string, more: boolean) =>
    ["radar", "topic-preview", description, except, marks, more] as const,
  topicMarks: (id: number) => ["radar", "topic-marks", id] as const,
};

/** A stable key for a set of marks, whatever order they were given in. */
function marksKey(marks: TopicMark[]): string {
  return marks
    .map((m) => `${m.finding.id}:${m.verdict}`)
    .sort()
    .join(",");
}

/** The shortest text the server takes for a topic or its exception. */
export const MIN_TOPIC_TEXT = 2;

/** How often a topic is asked about while its stored articles are read. */
const CHECKING_INTERVAL_MS = 10_000;

export function useTopicsQuery() {
  return useQuery({
    queryKey: radarKeys.topics,
    queryFn: listTopics,
    refetchInterval: (query) =>
      query.state.data?.some((t) => t.checking) ? CHECKING_INTERVAL_MS : false,
  });
}

export function useTopicQuery(id: number) {
  return useQuery({
    queryKey: radarKeys.topic(id),
    queryFn: () => getTopic(id),
    enabled: Number.isFinite(id) && id > 0,
    refetchInterval: (query) => (query.state.data?.checking ? CHECKING_INTERVAL_MS : false),
  });
}

/** Reads the match lists again when counts changes: topics fill up on their own
 * while Radar reads the stored articles. */
export function useMatchesFollow(counts: string | undefined) {
  const qc = useQueryClient();
  const last = useRef(counts);

  useEffect(() => {
    if (last.current !== undefined && last.current !== counts) {
      qc.invalidateQueries({ queryKey: ["radar", "matches"] });
    }
    last.current = counts;
  }, [counts, qc]);
}

/** Asks for the preview until Radar has read everything in it, also while the
 * user looks at one of its articles in another tab. After five minutes the
 * models are probably down, and it asks less often. */
export function useTopicPreviewQuery(
  description: string,
  except: string,
  marks: TopicMark[] = [],
  more = false,
) {
  const about = description.trim();
  const leftOut = except.trim().length < MIN_TOPIC_TEXT ? "" : except.trim();

  return useQuery({
    queryKey: radarKeys.topicPreview(about, leftOut, marksKey(marks), more),
    queryFn: () => previewTopic({ description: about, except: leftOut, marks, more }),
    enabled: about.length >= MIN_TOPIC_TEXT,
    placeholderData: keepPreviousData,
    refetchInterval: ({ state }) => {
      if (!state.data || state.data.status === "done") return false;
      return state.dataUpdateCount < 150 ? 2_000 : 15_000;
    },
    refetchIntervalInBackground: true,
  });
}

export function useTopicMarksQuery(topicId: number, enabled = true) {
  return useQuery({
    queryKey: radarKeys.topicMarks(topicId),
    queryFn: () => listTopicMarks(topicId),
    enabled: enabled && Number.isFinite(topicId) && topicId > 0,
  });
}

export function useMatchesQuery(filters: MatchFilters) {
  const query = useInfiniteQuery({
    queryKey: radarKeys.matches(filters),
    queryFn: ({ pageParam }) =>
      listMatches({
        ...filters,
        limit: PAGE_SIZE,
        offset: pageParam as number,
      }),
    initialPageParam: 0,
    getNextPageParam: (last: MatchList, all: MatchList[]) => {
      const loaded = all.reduce((s, p) => s + p.items.length, 0);
      return loaded < last.total ? loaded : undefined;
    },
    // Switching a filter mints a new query key, which would otherwise blank the
    // list and flash a loader. Holding the previous page keeps the grid on
    // screen until the new one lands; isPlaceholderData says it is still stale.
    placeholderData: keepPreviousData,
  });

  const items = (query.data?.pages ?? []).flatMap((p) => p.items);
  const total = query.data?.pages?.[0]?.total ?? 0;
  const hasMore = query.hasNextPage ?? false;

  return {
    items,
    total,
    hasMore,
    isLoading: query.isLoading,
    isPlaceholderData: query.isPlaceholderData,
    isSuccess: query.isSuccess,
    isError: query.isError,
    error: query.error,
    isFetchingNextPage: query.isFetchingNextPage,
    fetchNextPage: query.fetchNextPage,
    refetch: query.refetch,
  };
}

export function useMatchQuery(id: number) {
  return useQuery({
    queryKey: radarKeys.match(id),
    queryFn: () => getMatch(id),
    enabled: Number.isFinite(id) && id > 0,
  });
}

export function useFindingQuery(id: number) {
  return useQuery({
    queryKey: radarKeys.finding(id),
    queryFn: () => getFinding(id),
    enabled: Number.isFinite(id) && id > 0,
  });
}

export function useRadarStatusQuery() {
  return useQuery({
    queryKey: radarKeys.status,
    queryFn: getStatus,
    refetchInterval: (query) => (query.state.data?.preparing ? 60_000 : false),
  });
}

export function useFeedsQuery() {
  return useQuery({
    queryKey: radarKeys.feeds,
    queryFn: listFeeds,
  });
}
