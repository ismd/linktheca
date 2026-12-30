import { beforeEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { server } from "@/test/setup";
import { useAuthStore } from "@/features/auth/store";
import { Toaster } from "@/shared/ui/sonner";
import { MaybeSection } from "./MaybeSection";

const rawMatch = (id: number, title: string, confidence: number | null) => ({
  id, topic_id: 7, topic_name: "Pentest", standing: "maybe", confidence,
  state: "new", matched_at: "2026-05-18T10:00:00Z", verdict: null,
  finding: {
    id: id + 100, feed_id: 5, feed_title: "Lobsters", url: `https://x.example/${id}`, title,
    summary: null, published_at: null, discovered_at: "2026-05-18T09:00:00Z",
  },
});

/** A server that keeps the marks and leaves marked articles out of the list. */
function stub(...matches: ReturnType<typeof rawMatch>[]) {
  const marks = new Map<string, string>();
  const urls: string[] = [];
  server.use(
    http.get("/api/radar/matches", ({ request }) => {
      urls.push(request.url);
      const items = matches.filter((m) => !marks.has(String(m.finding.id)));
      return HttpResponse.json({ items, total: items.length });
    }),
    http.put("/api/radar/topics/7/feedback/:id", async ({ request, params }) => {
      marks.set(String(params.id), ((await request.json()) as { verdict: string }).verdict);
      return new HttpResponse(null, { status: 204 });
    }),
    http.delete("/api/radar/topics/7/feedback/:id", ({ params }) => {
      marks.delete(String(params.id));
      return new HttpResponse(null, { status: 204 });
    }),
  );
  return { marks, urls };
}

function renderSection() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <MaybeSection topicId={7} />
        <Toaster />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const button = (title: string, name: string) =>
  within(screen.getByText(title).closest("li")!).getByRole("button", { name });

beforeEach(() => {
  useAuthStore.getState().setSession("access", {
    id: 1, email: "u@x.co", displayName: "U", isAdmin: false,
  });
});

describe("MaybeSection", () => {
  it("lists what may be about the topic", async () => {
    const { urls } = stub(rawMatch(1, "Smaller images", 0.41));
    renderSection();

    expect(await screen.findByText("Maybe about this topic")).toBeInTheDocument();
    expect(screen.getByText("41%")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /smaller images/i }))
      .toHaveAttribute("href", "/radar/matches/1");
    const query = new URL(urls[0]!).searchParams;
    expect(query.get("standing")).toBe("maybe");
    expect(query.get("topic_id")).toBe("7");
  });

  it("is not there when there is nothing to doubt", async () => {
    const { urls } = stub();
    renderSection();
    await waitFor(() => expect(urls).toHaveLength(1));
    expect(screen.queryByText("Maybe about this topic")).not.toBeInTheDocument();
  });

  it("marks rows, which then leave, and takes a mark back", async () => {
    const { marks } = stub(rawMatch(1, "Smaller images", 0.41), rawMatch(2, "Kali on ARM", 0.3));
    const user = userEvent.setup();
    renderSection();

    await screen.findByText("Smaller images");
    await user.click(button("Smaller images", "Not about this topic"));
    await user.click(button("Kali on ARM", "About this topic"));
    await waitFor(() =>
      expect(screen.queryByText("Maybe about this topic")).not.toBeInTheDocument());
    expect(Object.fromEntries(marks)).toEqual({ 101: "irrelevant", 102: "relevant" });

    const toast = (await screen.findByText("Left out of this topic")).closest("li")!;
    // Not user.click: toasts capture the pointer, which jsdom cannot do.
    fireEvent.click(within(toast).getByRole("button", { name: "Undo" }));
    expect(await screen.findByText("Smaller images")).toBeInTheDocument();
    expect(Object.fromEntries(marks)).toEqual({ 102: "relevant" });
  });

  it("brings a row back when its mark could not be saved", async () => {
    stub(rawMatch(1, "Smaller images", 0.41));
    server.use(
      http.put("/api/radar/topics/7/feedback/:id", () =>
        HttpResponse.json({ error: "internal", message: "boom" }, { status: 500 })),
    );
    const user = userEvent.setup();
    renderSection();

    await screen.findByText("Smaller images");
    await user.click(button("Smaller images", "About this topic"));
    expect(await screen.findByText(/could not save the mark/i)).toBeInTheDocument();
    expect(screen.getByText("Smaller images")).toBeInTheDocument();
  });
});
