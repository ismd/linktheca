import { describe, it, expect, beforeEach } from "vitest";
import { http, HttpResponse } from "msw";
import { server } from "@/test/setup";
import { useAuthStore } from "@/features/auth/store";
import {
  listTopics,
  getTopic,
  createTopic,
  updateTopic,
  deleteTopic,
  listMatches,
  getMatch,
  updateMatch,
  getStatus,
  previewTopic,
  listFeeds,
  updateFeed,
  addFeed,
  listTopicMarks,
  setTopicMark,
  deleteTopicMark,
} from "./api";

const rawTopic = (overrides: Record<string, unknown> = {}) => ({
  id: 1,
  user_id: 7,
  name: "T",
  description: "Desc",
  except: null,
  is_active: true,
  checking: false,
  created_at: "2026-05-01T10:00:00Z",
  updated_at: "2026-05-02T10:00:00Z",
  stats: {
    new_count: 0,
    total_count: 0,
    source_count: 0,
    last_match_at: null, maybe_count: 0,
  },
  ...overrides,
});

const rawMatch = (overrides: Record<string, unknown> = {}) => ({
  id: 100,
  topic_id: 1,
  topic_name: "T",
  standing: "match",
  confidence: 0.88,
  state: "new",
  matched_at: "2026-05-18T10:00:00Z",
  finding: {
    id: 200, feed_id: 5, feed_title: "Feed",
    url: "https://x.example/a", title: "Title", summary: "Summary",
    published_at: "2026-05-17T10:00:00Z",
    discovered_at: "2026-05-18T09:00:00Z",
  },
  ...overrides,
});

beforeEach(() => {
  useAuthStore.getState().setSession("access", {
    id: 1, email: "u@x.co", displayName: "U", isAdmin: false,
  });
});

describe("radar api", () => {
  it("listTopics maps items[]", async () => {
    server.use(
      http.get("/api/radar/topics", () =>
        HttpResponse.json({ items: [rawTopic(), rawTopic({ id: 2 })] })),
    );
    const ts = await listTopics();
    expect(ts).toHaveLength(2);
    expect(ts[0]!.createdAt).toBeInstanceOf(Date);
    expect(ts[0]!.stats.lastMatchAt).toBeNull();
  });

  it("getTopic maps response", async () => {
    server.use(
      http.get("/api/radar/topics/42", () =>
        HttpResponse.json(rawTopic({ id: 42 }))),
    );
    const t = await getTopic(42);
    expect(t.id).toBe(42);
  });

  it("createTopic POSTs body", async () => {
    let captured: unknown = null;
    server.use(
      http.post("/api/radar/topics", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json(rawTopic({ id: 99, name: "New" }), { status: 201 });
      }),
    );
    const t = await createTopic({ description: "Go", except: "" });
    expect(captured).toEqual({ description: "Go" });
    expect(t.id).toBe(99);
  });

  it("createTopic sends an explicit name and an exception when given", async () => {
    let captured: unknown = null;
    server.use(
      http.post("/api/radar/topics", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json(rawTopic({ id: 99, name: "New" }), { status: 201 });
      }),
    );
    await createTopic({ name: "New", description: "Go", except: "Job offers" });
    expect(captured).toEqual({ name: "New", description: "Go", except: "Job offers" });
  });

  it("updateTopic PATCHes only provided fields", async () => {
    let captured: unknown = null;
    server.use(
      http.patch("/api/radar/topics/3", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json(rawTopic({ id: 3, is_active: false }));
      }),
    );
    await updateTopic(3, { isActive: false });
    expect(captured).toEqual({ is_active: false });
    await updateTopic(3, { except: "" });
    expect(captured).toEqual({ except: "" });
  });

  it("deleteTopic DELETEs", async () => {
    let called = false;
    server.use(
      http.delete("/api/radar/topics/9", () => {
        called = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    await deleteTopic(9);
    expect(called).toBe(true);
  });

  it("listMatches sends query params", async () => {
    let capturedUrl = "";
    server.use(
      http.get("/api/radar/matches", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json({ items: [rawMatch()], total: 1 });
      }),
    );
    const page = await listMatches({
      topicId: 5, state: "new", standing: "maybe", limit: 20, offset: 40,
    });
    expect(capturedUrl).toContain("topic_id=5");
    expect(capturedUrl).toContain("state=new");
    expect(capturedUrl).toContain("standing=maybe");
    expect(capturedUrl).toContain("limit=20");
    expect(capturedUrl).toContain("offset=40");
    expect(page.total).toBe(1);
  });

  it("listMatches omits filters when not set", async () => {
    let capturedUrl = "";
    server.use(
      http.get("/api/radar/matches", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json({ items: [], total: 0 });
      }),
    );
    await listMatches({ limit: 20, offset: 0 });
    expect(capturedUrl).not.toContain("topic_id=");
    expect(capturedUrl).not.toContain("state=");
    expect(capturedUrl).not.toContain("standing=");
  });

  it("getMatch maps response", async () => {
    server.use(
      http.get("/api/radar/matches/42", () => HttpResponse.json(rawMatch({ id: 42 }))),
    );
    const m = await getMatch(42);
    expect(m.id).toBe(42);
    expect(m.matchedAt).toBeInstanceOf(Date);
    expect(m.standing).toBe("match");
    expect(m.confidence).toBe(0.88);
  });

  it("updateMatch PATCHes state and returns 204", async () => {
    let captured: unknown = null;
    server.use(
      http.patch("/api/radar/matches/42", async ({ request }) => {
        captured = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );
    await updateMatch(42, { state: "seen" });
    expect(captured).toEqual({ state: "seen" });
  });

  it("getStatus maps response", async () => {
    server.use(
      http.get("/api/radar/status", () =>
        HttpResponse.json({ last_sweep_at: "2026-05-18T10:00:00Z", preparing: 40 })),
    );
    const s = await getStatus();
    expect(s.lastSweepAt).toBeInstanceOf(Date);
    expect(s.preparing).toBe(40);
  });
});

describe("previewTopic", () => {
  it("POSTs the draft and maps the rows", async () => {
    let captured: unknown = null;
    server.use(
      http.post("/api/radar/topics/preview", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json({
          status: "checking",
          close: 31,
          line: 0.5,
          items: [
            {
              standing: "maybe",
              confidence: 0.41,
              far: false,
              rejected: false,
              finding: {
                id: 200, feed_id: 5, feed_title: "Feed",
                url: "https://x.example/a", title: "Title", summary: "Summary",
                published_at: "2026-05-17T10:00:00Z",
                discovered_at: "2026-05-18T09:00:00Z",
              },
            },
          ],
        });
      }),
    );

    const preview = await previewTopic({ description: "Go", except: "Job offers" });

    expect(captured).toEqual({ description: "Go", except: "Job offers" });
    expect(preview.status).toBe("checking");
    expect(preview.close).toBe(31);
    expect(preview.items[0]!.standing).toBe("maybe");
    expect(preview.items[0]!.confidence).toBe(0.41);
    expect(preview.items[0]!.far).toBe(false);
    expect(preview.items[0]!.rejected).toBe(false);
    expect(preview.line).toBe(0.5);
    expect(preview.items[0]!.finding.publishedAt).toBeInstanceOf(Date);
  });
});

describe("radar feeds api", () => {
  it("maps the feed catalog", async () => {
    server.use(
      http.get("/api/radar/feeds", () =>
        HttpResponse.json({
          items: [
            {
              id: 3, url: "https://theverge.com/rss", kind: "rss", title: "The Verge",
              fetch_interval_seconds: 3600, is_active: true,
              last_fetched_at: "2026-08-15T10:00:00Z", last_error: null,
              created_at: "2026-08-01T10:00:00Z",
              subscribed: true, finding_count: 214, is_own: false,
            },
          ],
          total: 1,
        })),
    );

    const feeds = await listFeeds();
    expect(feeds[0]!.title).toBe("The Verge");
    expect(feeds[0]!.subscribed).toBe(true);
    expect(feeds[0]!.findingCount).toBe(214);
    expect(feeds[0]!.lastFetchedAt).toBeInstanceOf(Date);
  });

  it("maps is_own and reports whether a feed was created", async () => {
    server.use(
      http.get("/api/radar/feeds", () =>
        HttpResponse.json({
          items: [
            {
              id: 3, url: "https://mine.example/rss", kind: "rss", title: "Mine",
              fetch_interval_seconds: 3600, is_active: true,
              last_fetched_at: null, last_error: null,
              created_at: "2026-08-01T10:00:00Z",
              subscribed: true, finding_count: 4, is_own: true,
            },
          ],
          total: 1,
        })),
      http.post("/api/radar/feeds", () =>
        HttpResponse.json(
          {
            feed: {
              id: 9, url: "https://shared.example/rss", kind: "rss", title: null,
              fetch_interval_seconds: 3600, is_active: true,
              last_fetched_at: null, last_error: null,
              created_at: "2026-08-01T10:00:00Z",
            },
            created: false,
          },
          { status: 200 },
        )),
    );

    const feeds = await listFeeds();
    expect(feeds[0]!.isOwn).toBe(true);

    const result = await addFeed({
      url: "https://shared.example/rss",
      fetchIntervalSeconds: 3600,
    });
    expect(result.created).toBe(false);
  });

  it("sends an empty title to clear it", async () => {
    let captured: unknown = null;
    server.use(
      http.patch("/api/radar/feeds/3", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json({
          id: 3, url: "https://theverge.com/rss", kind: "rss", title: null,
          fetch_interval_seconds: 3600, is_active: true,
          last_fetched_at: null, last_error: null, created_at: "2026-08-01T10:00:00Z",
        });
      }),
    );

    await updateFeed(3, { title: "" });
    expect(captured).toEqual({ title: "" });
  });
});

describe("topic marks api", () => {
  it("lists, sets and deletes marks", async () => {
    const calls: string[] = [];
    server.use(
      http.get("/api/radar/topics/7/feedback", () =>
        HttpResponse.json({
          items: [{
            verdict: "relevant", created_at: "2026-05-18T10:00:00Z",
            finding: {
              id: 3, feed_id: 5, feed_title: "HN", url: "https://x.example/3", title: "T",
              summary: null, published_at: null, discovered_at: "2026-05-18T09:00:00Z",
            },
          }],
        })),
      http.put("/api/radar/topics/7/feedback/3", async ({ request }) => {
        calls.push(`PUT ${JSON.stringify(await request.json())}`);
        return new HttpResponse(null, { status: 204 });
      }),
      http.delete("/api/radar/topics/7/feedback/3", () => {
        calls.push("DELETE");
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const marks = await listTopicMarks(7);
    expect(marks).toHaveLength(1);
    expect(marks[0]?.verdict).toBe("relevant");
    expect(marks[0]?.finding.id).toBe(3);

    await setTopicMark(7, 3, "irrelevant");
    await deleteTopicMark(7, 3);
    expect(calls).toEqual(['PUT {"verdict":"irrelevant"}', "DELETE"]);
  });

  it("updateTopic sends marks as feedback, an empty list included", async () => {
    let body: unknown = null;
    server.use(
      http.patch("/api/radar/topics/1", async ({ request }) => {
        body = await request.json();
        return HttpResponse.json(rawTopic());
      }),
    );

    await updateTopic(1, { marks: [] });
    expect(body).toEqual({ feedback: [] });
  });
});
