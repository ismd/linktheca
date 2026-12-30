import { describe, it, expect, beforeEach } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { MemoryRouter, useLocation } from "react-router";
import { server } from "@/test/setup";
import { useAuthStore } from "@/features/auth/store";
import { Toaster } from "@/shared/ui/sonner";
import { useNewTopicStore } from "../use-new-topic-store";
import { NewTopicDialog } from "./NewTopicDialog";

function Address() {
  return <output aria-label="Address">{useLocation().pathname}</output>;
}

function Wrap({ children }: { children: React.ReactNode }) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return (
    <MemoryRouter initialEntries={["/library"]}>
      <QueryClientProvider client={qc}>
        {children}
        <Toaster />
        <Address />
      </QueryClientProvider>
    </MemoryRouter>
  );
}

const rawTopic = {
  id: 1, user_id: 1, name: "X", description: "Long enough description.",
  except: null, is_active: true, checking: false,
  created_at: "2026-05-01T10:00:00Z", updated_at: "2026-05-02T10:00:00Z",
  stats: { new_count: 0, total_count: 0, source_count: 0, last_match_at: null, maybe_count: 0 },
};

beforeEach(() => {
  useAuthStore.getState().setSession("access", {
    id: 1, email: "u@x.co", displayName: "U", isAdmin: false,
  });
  useNewTopicStore.getState().open();
  // The description field probes for matches while it is typed in.
  server.use(
    http.post("/api/radar/topics/preview", () =>
      HttpResponse.json({ status: "done", items: [], close: 0, line: 0.5 })),
    http.get("/api/radar/status", () => HttpResponse.json({ last_sweep_at: null })),
  );
});

describe("NewTopicDialog", () => {
  it("asks what to watch for and what to leave out, but not for a name", () => {
    render(
      <Wrap>
        <NewTopicDialog />
      </Wrap>,
    );
    expect(screen.getByLabelText(/what to watch for/i)).toBeInTheDocument();
    expect(screen.queryByLabelText(/^name$/i)).not.toBeInTheDocument();
    expect(screen.getByLabelText("Except")).toBeInTheDocument();
    expect(screen.getByText(/a few words are enough/i)).toBeInTheDocument();
  });

  it("saves a short topic with its exception and opens its page", async () => {
    let captured: unknown = null;
    server.use(
      http.post("/api/radar/topics", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json(rawTopic, { status: 201 });
      }),
    );
    const user = userEvent.setup();
    render(
      <Wrap>
        <NewTopicDialog />
      </Wrap>,
    );
    await user.type(
      screen.getByLabelText(/what to watch for/i),
      "  Go ",
    );
    await user.type(screen.getByLabelText("Except"), " Job offers ");
    await user.click(screen.getByRole("button", { name: /save/i }));

    await screen.findByText(/saved/i);
    expect(useNewTopicStore.getState().isOpen).toBe(false);
    expect(screen.getByLabelText("Address")).toHaveTextContent("/radar/topics/1");
    expect(captured).toEqual({ description: "Go", except: "Job offers" });
  });

  it("shows the server's objection and stays open", async () => {
    server.use(
      http.post("/api/radar/topics", () =>
        HttpResponse.json(
          { error: "bad_request", message: "at most 200 marks" },
          { status: 400 },
        )),
    );
    const user = userEvent.setup();
    render(
      <Wrap>
        <NewTopicDialog />
      </Wrap>,
    );
    await user.type(screen.getByLabelText(/what to watch for/i), "Long enough description for radar.");
    await user.click(screen.getByRole("button", { name: /save/i }));

    expect(await screen.findByText("at most 200 marks")).toBeInTheDocument();
    expect(useNewTopicStore.getState().isOpen).toBe(true);
    expect(screen.getByLabelText("Address")).toHaveTextContent("/library");
  });

  it("previews what the typed description would match", async () => {
    server.use(
      http.post("/api/radar/topics/preview", () =>
        HttpResponse.json({
          status: "done",
          items: [
            {
              standing: "match", confidence: 0.88, far: false, rejected: false,
              finding: {
                id: 1, feed_id: 5, feed_title: "Lobsters",
                url: "https://x.example/1", title: "Local-first software",
                summary: null, published_at: null,
                discovered_at: "2026-05-18T09:00:00Z",
              },
            },
          ],
          close: 1,
          line: 0.5,
        })),
    );
    const user = userEvent.setup();
    render(
      <Wrap>
        <NewTopicDialog />
      </Wrap>,
    );

    expect(screen.getByText(/write a few words/i)).toBeInTheDocument();

    await user.type(
      screen.getByLabelText(/what to watch for/i),
      "CRDTs and offline-first tooling, the user-owned data movement.",
    );

    expect(
      await screen.findByText("Local-first software", undefined, { timeout: 3000 }),
    ).toBeInTheDocument();
  });

  it("validates both texts before submit", async () => {
    const user = userEvent.setup();
    render(
      <Wrap>
        <NewTopicDialog />
      </Wrap>,
    );
    await user.type(screen.getByLabelText(/what to watch for/i), "   C   ");
    await user.type(screen.getByLabelText("Except"), "x");
    await user.click(screen.getByRole("button", { name: /save/i }));
    expect(await screen.findAllByText(/at least 2 characters/i)).toHaveLength(2);
  });

  it("sends the marks given in the preview with the new topic", async () => {
    let captured: unknown = null;
    server.use(
      http.post("/api/radar/topics/preview", () =>
        HttpResponse.json({
          status: "done",
          items: [{
            standing: "match", confidence: 0.88, far: false, rejected: false,
            finding: {
              id: 9, feed_id: 5, feed_title: "HN", url: "https://x.example/9",
              title: "Docker has always used microVMs", summary: null,
              published_at: null, discovered_at: "2026-05-18T09:00:00Z",
            },
          }],
          close: 1,
          line: 0.5,
        })),
      http.post("/api/radar/topics", async ({ request }) => {
        captured = await request.json();
        return HttpResponse.json(rawTopic, { status: 201 });
      }),
    );
    const user = userEvent.setup();
    render(
      <Wrap>
        <NewTopicDialog />
      </Wrap>,
    );
    await user.type(screen.getByLabelText(/what to watch for/i), "BlackArch Linux in Docker");

    const row = (await screen.findByText("Docker has always used microVMs")).closest("li")!;
    await user.click(within(row).getByRole("button", { name: "Not about this topic" }));
    await user.click(screen.getByRole("button", { name: /save/i }));

    await screen.findByText(/saved/i);
    expect(captured).toEqual({
      description: "BlackArch Linux in Docker",
      feedback: [{ finding_id: 9, verdict: "irrelevant" }],
    });
  });
});
