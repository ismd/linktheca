import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { MemoryRouter, Route, Routes } from "react-router";
import { server } from "@/test/setup";
import { useAuthStore } from "@/features/auth/store";
import { AppShell } from "@/shared/layout/AppShell";
import TopicRoute from "./radar.topics.$topicId";

const rawTopic = {
  id: 7,
  user_id: 1,
  name: "Rust",
  description: "D",
  except: null,
  is_active: true,
  checking: false,
  created_at: "2026-05-01T10:00:00Z",
  updated_at: "2026-05-02T10:00:00Z",
  stats: {
    new_count: 1,
    total_count: 10,
    source_count: 2,
    last_match_at: null, maybe_count: 0,
  },
};

function renderTopic() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <MemoryRouter initialEntries={["/radar/topics/7"]}>
      <QueryClientProvider client={qc}>
        <Routes>
          <Route path="/radar/topics/:topicId" element={<AppShell><TopicRoute /></AppShell>} />
        </Routes>
      </QueryClientProvider>
    </MemoryRouter>,
  );
}

const rawMatch = (id: number, standing: "match" | "maybe") => ({
  id,
  topic_id: 7,
  topic_name: "Rust",
  standing,
  confidence: standing === "match" ? 0.9 : 0.4,
  state: "new",
  matched_at: "2026-05-18T10:00:00Z",
  finding: {
    id: id + 100, feed_id: 5, feed_title: "Lobsters", url: `https://x.example/${id}`,
    title: `Title ${id}`, summary: null, published_at: null,
    discovered_at: "2026-05-18T09:00:00Z",
  },
});

afterEach(() => {
  vi.useRealTimers();
});

const status = (preparing: number) =>
  http.get("/api/radar/status", () =>
    HttpResponse.json({ last_sweep_at: null, max_user_feeds: 20, preparing }),
  );

beforeEach(() => {
  server.use(status(0));
  useAuthStore.getState().setSession("access", {
    id: 1,
    email: "u@x.co",
    displayName: "U",
    isAdmin: false,
  });
});

describe("TopicRoute back link", () => {
  it("leads to the list of topics, also while the topic loads", async () => {
    server.use(
      http.get("/api/radar/topics/7", async () => {
        await delay("infinite");
        return HttpResponse.json(rawTopic);
      }),
      http.get("/api/radar/matches", () => HttpResponse.json({ items: [], total: 0 })),
    );
    renderTopic();

    expect(screen.getByLabelText("Loading topic")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /back to topics/i }))
      .toHaveAttribute("href", "/radar/topics");
  });
});

describe("TopicRoute match list", () => {
  it("holds the grid open with skeleton cards while matches load", async () => {
    server.use(
      http.get("/api/radar/topics/7", () => HttpResponse.json(rawTopic)),
      http.get("/api/radar/matches", async () => {
        await delay("infinite");
        return HttpResponse.json({ items: [], total: 0 });
      }),
    );
    renderTopic();

    const cards = await screen.findAllByTestId("match-skeleton-card");
    expect(cards.length).toBeGreaterThan(0);
    expect(screen.queryByText("Loading…")).toBeNull();
  });

  it("reports a failed match request instead of claiming the topic is empty", async () => {
    server.use(
      http.get("/api/radar/topics/7", () => HttpResponse.json(rawTopic)),
      http.get("/api/radar/matches", () =>
        HttpResponse.json({ error: "internal", message: "boom" }, { status: 500 }),
      ),
    );
    renderTopic();

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.queryByText("Nothing yet")).toBeNull();
  });
});

describe("TopicRoute while the stored articles are read", () => {
  it("fills up on its own", async () => {
    let found: ReturnType<typeof rawMatch>[] = [];
    const topic = () => ({
      ...rawTopic,
      except: "Rust the game",
      checking: found.length === 0,
      ...(found.length === 0 && { left_to_check: 12 }),
      stats: { ...rawTopic.stats, total_count: found.length },
    });
    server.use(
      http.get("/api/radar/topics/7", () => HttpResponse.json(topic())),
      http.get("/api/radar/matches", ({ request }) => {
        const maybe = new URL(request.url).searchParams.get("standing") === "maybe";
        const items = found.filter((m) => (m.standing === "maybe") === maybe);
        return HttpResponse.json({ items, total: items.length });
      }),
    );
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderTopic();

    expect(await screen.findByText(/stored articles for this topic, 12 to go/i)).toBeInTheDocument();
    expect(await screen.findByText(/appears as it goes/i)).toBeInTheDocument();
    expect(screen.getByText("except Rust the game")).toBeInTheDocument();

    found = [rawMatch(1, "match"), rawMatch(2, "maybe")];
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(await screen.findByText("Title 1")).toBeInTheDocument();
    expect(await screen.findByText("Title 2")).toBeInTheDocument();
    expect(screen.getByText("Maybe about this topic")).toBeInTheDocument();
    expect(screen.queryByText(/to go/i)).not.toBeInTheDocument();
  });

  it("says that articles are missing while Radar prepares them", async () => {
    server.use(
      status(3214),
      http.get("/api/radar/topics/7", () => HttpResponse.json(rawTopic)),
      http.get("/api/radar/matches", () => HttpResponse.json({ items: [], total: 0 })),
    );
    renderTopic();

    expect(await screen.findByText(/preparing 3,214 articles/i)).toBeInTheDocument();
  });
});
