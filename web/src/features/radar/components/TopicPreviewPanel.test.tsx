import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { server } from "@/test/setup";
import { useAuthStore } from "@/features/auth/store";
import { TopicPreviewPanel } from "./TopicPreviewPanel";
import type { TopicMark } from "../types";

function Wrap({ children }: { children: React.ReactNode }) {
  const [qc] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  );
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

const DESCRIPTION = "Docker images for pentest";

const row = (id: number, title: string, standing: string, confidence: number | null) => ({
  standing,
  confidence,
  far: false,
  rejected: standing === "no",
  finding: {
    id, feed_id: 5, feed_title: "Lobsters",
    url: `https://x.example/${id}`, title, summary: null,
    published_at: null, discovered_at: "2026-05-18T09:00:00Z",
  },
});

const farRow = (id: number, title: string) => ({ ...row(id, title, "no", null), far: true });

type Preview = { status: string; items: ReturnType<typeof row>[]; close?: number; line?: number };

/** Answers with each preview in turn, then keeps repeating the last one. */
function answer(...previews: Preview[]) {
  const sent: unknown[] = [];
  server.use(
    http.post("/api/radar/topics/preview", async ({ request }) => {
      sent.push(await request.json());
      const preview = previews[Math.min(sent.length, previews.length) - 1]!;
      return HttpResponse.json({ close: 0, line: 0.5, ...preview });
    }),
  );
  return sent;
}

function preparing(count: number) {
  server.use(
    http.get("/api/radar/status", () =>
      HttpResponse.json({ last_sweep_at: null, max_user_feeds: 20, preparing: count })),
  );
}

const rowOf = (title: string) => screen.getByText(title).closest("li")!;

beforeEach(() => {
  useAuthStore.getState().setSession("access", {
    id: 1, email: "u@x.co", displayName: "U", isAdmin: false,
  });
  preparing(0);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("TopicPreviewPanel", () => {
  it("waits for a few words", async () => {
    // No handler for the preview: a request would fail the test.
    render(<TopicPreviewPanel description=" G " />, { wrapper: Wrap });
    expect(await screen.findByText(/write a few words/i)).toBeInTheDocument();
  });

  it("shows how each article stands, in per cent", async () => {
    answer({
      status: "done",
      items: [
        row(1, "BlackArch in Docker", "match", 0.9996),
        row(2, "Smaller images", "maybe", 0.41),
        row(3, "Pentest jobs", "excepted", 0.8),
        row(4, "Docker 30 is out", "no", 0.03),
        farRow(5, "Gardening"),
      ],
      close: 4,
    });
    const user = userEvent.setup();
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    expect(await screen.findByText("BlackArch in Docker")).toBeInTheDocument();
    expect(within(rowOf("BlackArch in Docker")).getByText("99%")).toBeInTheDocument();
    expect(rowOf("Smaller images")).toHaveTextContent("41%");
    expect(rowOf("Smaller images")).toHaveTextContent("maybe");
    expect(rowOf("Pentest jobs")).toHaveTextContent("left out");
    expect(screen.getByText("1 match · 1 maybe")).toBeInTheDocument();
    expect(screen.queryByText("Docker 30 is out")).not.toBeInTheDocument();

    expect(screen.getByText("2 others would not match.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Show what would not match" }));
    expect(rowOf("Docker 30 is out")).toHaveTextContent("3%");
    expect(rowOf("Gardening")).toHaveTextContent("—");
    expect(screen.queryByText(/more stored/i)).not.toBeInTheDocument();
  });

  it("folds away what is too far to be read, and does not count it", async () => {
    answer({
      status: "checking",
      items: [
        row(1, "BlackArch in Docker", "match", 0.9),
        row(2, "Smaller images", "pending", null),
        row(5, "Docker 30 is out", "no", 0.03),
        farRow(3, "Gardening"),
        farRow(4, "Knitting"),
      ],
      close: 3,
    });
    const onMarksChange = vi.fn();
    const user = userEvent.setup();
    render(<TopicPreviewPanel description={DESCRIPTION} onMarksChange={onMarksChange} />, {
      wrapper: Wrap,
    });

    expect(await screen.findByText("read 2 of 3…")).toBeInTheDocument();
    expect(rowOf("Docker 30 is out")).toHaveTextContent("3%"); // stays put until the end
    expect(screen.getByText("2 more are too far from the topic to be read.")).toBeInTheDocument();
    expect(screen.queryByText("Gardening")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Show what would not match" }));
    await user.click(within(rowOf("Gardening")).getByRole("button", { name: "About this topic" }));
    expect(onMarksChange).toHaveBeenCalledWith([
      expect.objectContaining({ verdict: "relevant", finding: expect.objectContaining({ id: 3 }) }),
    ]);
  });

  it("has more read when asked, until the text changes", async () => {
    const first = [row(1, "One", "match", 0.9), row(2, "Two", "no", 0.1)];
    const sent = answer(
      { status: "done", items: first, close: 40 },
      { status: "checking", items: [...first, row(3, "Three", "pending", null)], close: 40 },
      { status: "done", items: [...first, row(3, "Three", "maybe", 0.4)], close: 40 },
      { status: "done", items: first, close: 40 },
    );
    const user = userEvent.setup();
    const { rerender } = render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    await user.click(await screen.findByRole("button", { name: "Read more now" }));
    expect(await screen.findByText("read 2 of 3…")).toBeInTheDocument();
    expect(sent[1]).toEqual({ description: DESCRIPTION, more: true });
    expect(screen.queryByText("Two")).not.toBeInTheDocument(); // stays folded away
    expect(screen.getByText("1 other would not match.")).toBeInTheDocument();

    expect(await screen.findByText("1 match · 1 maybe", {}, { timeout: 4_000 })).toBeInTheDocument();
    expect(screen.getByText(/37 more stored articles come close/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Read more now" })).not.toBeInTheDocument();

    rerender(<TopicPreviewPanel description="Podman" />);
    await waitFor(() => expect(sent).toHaveLength(4));
    expect(sent[3]).toEqual({ description: "Podman" });
    expect(await screen.findByRole("button", { name: "Read more now" })).toBeInTheDocument();
  });

  it("keeps a row in place when its own mark rejects it", async () => {
    const marked = { ...row(1, "Smaller images", "no", 0.41), rejected: false };
    answer({ status: "done", items: [marked, row(2, "Docker 30 is out", "no", 0.03)] });
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    expect(await screen.findByText("Smaller images")).toBeInTheDocument();
    expect(screen.getByText("1 other would not match.")).toBeInTheDocument();
    expect(screen.getByText("no matches")).toBeInTheDocument();
  });

  it("says from what confidence on an article is a match", async () => {
    answer({ status: "done", items: [row(1, "One", "maybe", 0.499)] });
    const { unmount } = render(
      <TopicPreviewPanel description={DESCRIPTION} onMarksChange={() => {}} />, { wrapper: Wrap });
    expect(await screen.findByText(/^50% and up is a match/)).toBeInTheDocument();
    expect(rowOf("One")).toHaveTextContent("49%");
    unmount();

    answer({ status: "done", items: [row(1, "One", "match", 0.4)], line: 0.336 });
    render(<TopicPreviewPanel description={DESCRIPTION} onMarksChange={() => {}} />, { wrapper: Wrap });
    expect(await screen.findByText(/^About 33% and up is a match/)).toBeInTheDocument();
  });

  it("says when nothing matches", async () => {
    answer({ status: "done", items: [farRow(1, "Gardening")] });
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    expect(await screen.findByText(/nothing in your feeds matches/i)).toBeInTheDocument();
    expect(screen.getByText("1 article would not match.")).toBeInTheDocument();
  });

  it("asks again until everything has been read", async () => {
    const sent = answer(
      { status: "reading", items: [] },
      { status: "checking", items: [row(1, "One", "match", 0.9), row(2, "Two", "pending", null)] },
      { status: "done", items: [row(1, "One", "match", 0.9), row(2, "Two", "no", 0.1)], close: 14 },
    );
    vi.useFakeTimers({ shouldAdvanceTime: true });
    render(<TopicPreviewPanel description={` ${DESCRIPTION} `} except=" jobs " />, { wrapper: Wrap });

    expect(await screen.findByText("reading the topic…")).toBeInTheDocument();
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toEqual({ description: DESCRIPTION, except: "jobs" });

    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(await screen.findByText("read 1 of 2…")).toBeInTheDocument();
    expect(within(rowOf("Two")).getByText("Not read yet")).toBeInTheDocument();

    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(await screen.findByText("1 match")).toBeInTheDocument();
    expect(screen.getByText(/12 more stored articles come close/i)).toBeInTheDocument();

    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(sent).toHaveLength(3);
  });

  it("says what takes so long, and that saving does not have to wait", async () => {
    answer({ status: "reading", items: [] });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    expect(await screen.findByText("reading the topic…")).toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(25_000));
    expect(screen.queryByText(/models may still be starting/i)).not.toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(screen.getByText(/models may still be starting/i)).toBeInTheDocument();
  });

  it("tells when many articles are still being prepared", async () => {
    preparing(1234);
    answer({ status: "done", items: [] });
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    expect(await screen.findByText(/no articles in your feeds/i)).toBeInTheDocument();
    expect(await screen.findByText(/preparing 1,234 articles/i)).toBeInTheDocument();
  });

  it("does not stand in the way when the preview fails", async () => {
    server.use(
      http.post("/api/radar/topics/preview", () =>
        HttpResponse.json({ error: "internal", message: "boom" }, { status: 500 })),
    );
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });
    expect(await screen.findByText(/you can still save it/i)).toBeInTheDocument();
  });

  it("opens each article in a new tab", async () => {
    answer({ status: "done", items: [row(17, "BlackArch in Docker", "match", 0.9)] });
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    const link = await screen.findByRole("link", { name: /blackarch in docker/i });
    expect(link).toHaveAttribute("href", "/radar/findings/17");
    expect(link).toHaveAttribute("target", "_blank");
  });

  it("has no mark buttons when nothing listens for marks", async () => {
    answer({ status: "done", items: [row(1, "BlackArch in Docker", "match", 0.9)] });
    render(<TopicPreviewPanel description={DESCRIPTION} />, { wrapper: Wrap });

    expect(await screen.findByText("BlackArch in Docker")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /about this topic/i })).not.toBeInTheDocument();
  });

  it("marks rows, sends the marks with the next preview and takes them back", async () => {
    const sent = answer({
      status: "done",
      items: [row(1, "BlackArch in Docker", "match", 0.9), row(2, "Smaller images", "maybe", 0.4)],
    }) as { feedback?: unknown }[];

    function Marking() {
      const [marks, setMarks] = useState<TopicMark[]>([]);
      return <TopicPreviewPanel description={DESCRIPTION} marks={marks} onMarksChange={setMarks} />;
    }

    const user = userEvent.setup();
    render(<Marking />, { wrapper: Wrap });

    await screen.findByText("BlackArch in Docker");
    const button = (title: string, name: string) =>
      within(rowOf(title)).getByRole("button", { name });
    await user.click(button("BlackArch in Docker", "About this topic"));
    await user.click(button("Smaller images", "Not about this topic"));
    expect(button("BlackArch in Docker", "About this topic")).toHaveAttribute("aria-pressed", "true");
    expect(button("Smaller images", "Not about this topic")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("Marked 1 ✓ · 1 ✗")).toBeInTheDocument();
    await waitFor(() =>
      expect(sent.at(-1)?.feedback).toEqual([
        { finding_id: 1, verdict: "relevant" },
        { finding_id: 2, verdict: "irrelevant" },
      ]));

    // A second click on the same mark takes it back.
    await user.click(button("Smaller images", "Not about this topic"));
    expect(screen.getByText("Marked 1 ✓ · 0 ✗")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Show" }));
    await user.click(screen.getByRole("button", { name: "Undo" }));
    expect(screen.queryByText(/^Marked/)).not.toBeInTheDocument();

    await user.click(button("Smaller images", "About this topic"));
    await user.click(screen.getByRole("button", { name: "Forget all" }));
    expect(screen.queryByText(/^Marked/)).not.toBeInTheDocument();
  });
});
