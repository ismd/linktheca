import { describe, it, expect, beforeEach } from "vitest";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { server } from "@/test/setup";
import { useAuthStore } from "@/features/auth/store";
import {
  useTopicsQuery,
  useTopicQuery,
  useMatchesQuery,
  useMatchQuery,
  useRadarStatusQuery,
} from "./use-radar";

function wrapper() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const Wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  Wrapper.displayName = "TestWrapper";
  return Wrapper;
}

const rawTopic = (id: number) => ({
  id, user_id: 1, name: `T${id}`, description: "D",
  except: null, is_active: true, checking: false,
  created_at: "2026-05-01T10:00:00Z", updated_at: "2026-05-02T10:00:00Z",
  stats: { new_count: 0, total_count: 0, source_count: 0, last_match_at: null, maybe_count: 0 },
});

const rawMatch = (id: number) => ({
  id, topic_id: 1, topic_name: "T1", standing: "match", confidence: 0.88, state: "new",
  matched_at: "2026-05-18T10:00:00Z",
  finding: {
    id: 200, feed_id: 5, feed_title: "F",
    url: "https://x.example/a", title: "Title", summary: null,
    published_at: null, discovered_at: "2026-05-18T09:00:00Z",
  },
});

beforeEach(() => {
  useAuthStore.getState().setSession("access", {
    id: 1, email: "u@x.co", displayName: "U", isAdmin: false,
  });
});

describe("useTopicsQuery", () => {
  it("loads topics array", async () => {
    server.use(
      http.get("/api/radar/topics", () =>
        HttpResponse.json({ items: [rawTopic(1), rawTopic(2)] })),
    );
    const { result } = renderHook(() => useTopicsQuery(), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toHaveLength(2);
  });
});

describe("useTopicQuery", () => {
  it("loads single topic", async () => {
    server.use(
      http.get("/api/radar/topics/7", () => HttpResponse.json(rawTopic(7))),
    );
    const { result } = renderHook(() => useTopicQuery(7), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.id).toBe(7);
  });
});

describe("useMatchesQuery", () => {
  it("first page with topicId filter", async () => {
    let capturedUrl = "";
    server.use(
      http.get("/api/radar/matches", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json({
          items: [rawMatch(1), rawMatch(2)],
          total: 2,
        });
      }),
    );
    const { result } = renderHook(
      () => useMatchesQuery({ topicId: 1 }),
      { wrapper: wrapper() },
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(capturedUrl).toContain("topic_id=1");
    expect(result.current.items).toHaveLength(2);
    expect(result.current.hasMore).toBe(false);
  });

  it("computes hasMore when total > loaded", async () => {
    server.use(
      http.get("/api/radar/matches", () =>
        HttpResponse.json({
          items: Array.from({ length: 20 }, (_, i) => rawMatch(i + 1)),
          total: 55,
        })),
    );
    const { result } = renderHook(() => useMatchesQuery({}), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.hasMore).toBe(true);
  });
});

describe("useMatchQuery", () => {
  it("loads single match", async () => {
    server.use(
      http.get("/api/radar/matches/42", () => HttpResponse.json(rawMatch(42))),
    );
    const { result } = renderHook(() => useMatchQuery(42), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.id).toBe(42);
  });
});

describe("useRadarStatusQuery", () => {
  it("loads last_sweep_at", async () => {
    server.use(
      http.get("/api/radar/status", () =>
        HttpResponse.json({ last_sweep_at: "2026-05-18T10:00:00Z" })),
    );
    const { result } = renderHook(() => useRadarStatusQuery(), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.lastSweepAt).toBeInstanceOf(Date);
  });
});

// noUncheckedIndexedAccess makes items[0] optional; compare the whole list instead.
const ids = (items: { id: number }[]) => items.map((i) => i.id);

describe("useMatchesQuery filter switching", () => {
  function matchesByTopic() {
    return http.get("/api/radar/matches", ({ request }) => {
      const topic = new URL(request.url).searchParams.get("topic_id");
      const id = topic === "2" ? 9 : 1;
      return HttpResponse.json({ items: [rawMatch(id)], total: 1 });
    });
  }

  it("keeps the previous filter's matches while the next filter loads", async () => {
    server.use(matchesByTopic());
    const { result, rerender } = renderHook(
      ({ topicId }: { topicId: number }) => useMatchesQuery({ topicId }),
      { wrapper: wrapper(), initialProps: { topicId: 1 } },
    );
    await waitFor(() => expect(result.current.items).toHaveLength(1));
    expect(ids(result.current.items)).toEqual([1]);

    rerender({ topicId: 2 });

    expect(result.current.isLoading).toBe(false);
    expect(ids(result.current.items)).toEqual([1]);
  });

  it("flags the carried-over matches as placeholder data until the new ones arrive", async () => {
    server.use(matchesByTopic());
    const { result, rerender } = renderHook(
      ({ topicId }: { topicId: number }) => useMatchesQuery({ topicId }),
      { wrapper: wrapper(), initialProps: { topicId: 1 } },
    );
    await waitFor(() => expect(result.current.items).toHaveLength(1));

    rerender({ topicId: 2 });
    expect(result.current.isPlaceholderData).toBe(true);

    await waitFor(() => expect(ids(result.current.items)).toEqual([9]));
    expect(result.current.isPlaceholderData).toBe(false);
  });
});
