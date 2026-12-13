import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, test, vi } from "vitest";
import { setAccessToken, setProfileId } from "@/api/client";
import SupportChat from "./SupportChat";

vi.mock("@/hooks/useAuth", () => ({
  useAuth: () => ({ user: { id: 1 }, profile: { id: "personal-profile" }, isImpersonating: false }),
}));
afterEach(() => {
  cleanup();
  setProfileId(null);
  setAccessToken(null);
  vi.unstubAllGlobals();
});

test("a Silo profile can revoke its Matrix binding without signing in to Matrix", async () => {
  let linked = true;
  let removed = 0;
  vi.stubGlobal("confirm", () => true);
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(
      input instanceof Request ? input.url : String(input),
      window.location.origin,
    ).pathname;
    if (path.endsWith("/support-chat/capabilities")) return Response.json({ state: "available" });
    if (path.endsWith("/support-chat/connection")) {
      if (init?.method === "DELETE") {
        linked = false;
        removed++;
        return new Response(null, { status: 204 });
      }
      return Response.json({
        homeserver_url: "https://matrix.example.org",
        server_name: "example.org",
        bot_user_id: "@support:example.org",
        element_url: "https://chat.example.org",
        room_pending: false,
        ...(linked
          ? {
              binding_id: "binding-1",
              matrix_user_id: "@person:example.org",
              room_id: "!room:example.org",
            }
          : {}),
      });
    }
    if (path.endsWith("/auth/sessions"))
      return Response.json({ current_session: { id: "personal-login" }, items: [] });
    throw new Error(`Unexpected fixture endpoint: ${path}`);
  });
  setAccessToken("silo-fixture-access");
  setProfileId("personal-profile");
  const queries = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  render(
    <QueryClientProvider client={queries}>
      <SupportChat />
    </QueryClientProvider>,
  );
  await userEvent.click(await screen.findByRole("button", { name: "Unlink Matrix account" }));
  await waitFor(() => expect(removed).toBe(1));
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Unlink Matrix account" })).not.toBeInTheDocument(),
  );
  expect(await screen.findByRole("button", { name: "Sign in to Matrix" })).toBeInTheDocument();
  queries.clear();
});
