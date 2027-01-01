import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { AppShell } from "./AppShell";
import { PageBackLink } from "./PageBackLink";

const shell = (page: React.ReactNode) => (
  <MemoryRouter>
    <QueryClientProvider client={new QueryClient()}>
      <AppShell>{page}</AppShell>
    </QueryClientProvider>
  </MemoryRouter>
);

describe("PageBackLink", () => {
  it("shows in the top bar, not in the page, and leaves with the page", () => {
    const { rerender } = render(shell(<PageBackLink to="/library">Back to library</PageBackLink>));

    const link = screen.getByRole("link", { name: "← Back to library" });
    expect(link).toHaveAttribute("href", "/library");
    expect(screen.getByRole("main")).not.toContainElement(link);

    rerender(shell(<p>Another page</p>));
    expect(screen.queryByRole("link", { name: /back to/i })).not.toBeInTheDocument();
  });
});
