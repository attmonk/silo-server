import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, test, vi } from "vitest";

import { setAccessToken, setProfileId } from "@/api/client";
import SupportChatSettings from "./SupportChatSettings";

const auth = vi.hoisted(() => ({ profileID: "admin-profile" }));
vi.mock("@/hooks/useAuth", () => ({
  useAuth: () => ({ user: { id: 1 }, profile: { id: auth.profileID } }),
}));
afterEach(() => {
  cleanup();
  setProfileId(null);
  setAccessToken(null);
  vi.unstubAllGlobals();
  auth.profileID = "admin-profile";
});

const configuration = {
  enabled: false,
  homeserver_url: "https://matrix.other.test",
  server_name: "people.other.test",
  bot_user_id: "@help:people.other.test",
  element_url: "https://chat.other.test",
  worker_url: "https://agent.other.test",
  has_worker_key: false,
  has_admission_key: false,
};

function mount(save: (init: RequestInit) => Promise<Response>, initial = configuration) {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("fetch", async (_input: RequestInfo | URL, init: RequestInit = {}) => {
    if (init.method === "PUT") return save(init);
    return Response.json(initial, { headers: { ETag: '"fixture-1"' } });
  });
  setAccessToken("silo-admin-fixture");
  setProfileId("admin-profile");
  const queries = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <QueryClientProvider client={queries}>
      <SupportChatSettings />
    </QueryClientProvider>,
  );
  return { ...view, queries };
}

test("custom Matrix setup sends the read validator and keeps issued keys out of query caches", async () => {
  const workerKey = "fixture-worker-direction-".repeat(2);
  const admissionKey = "fixture-admission-direction-".repeat(2);
  let saved: RequestInit | undefined;
  const { queries, unmount } = mount(
    async (init) => {
      saved = init;
      return Response.json(
        {
          ...configuration,
          enabled: true,
          has_worker_key: true,
          has_admission_key: true,
          issued_worker_key: workerKey,
          issued_admission_key: admissionKey,
        },
        { headers: { ETag: '"fixture-2"' } },
      );
    },
    {
      ...configuration,
      homeserver_url: "",
      server_name: "",
      bot_user_id: "",
      element_url: "",
      worker_url: "",
    },
  );
  await screen.findByLabelText("Matrix homeserver URL");
  for (const [label, value] of [
    ["Matrix homeserver URL", configuration.homeserver_url],
    ["Matrix server name", configuration.server_name],
    ["Support bot account", configuration.bot_user_id],
    ["Element URL", configuration.element_url],
    ["Support worker URL", configuration.worker_url],
  ] as const) {
    await userEvent.type(screen.getByLabelText(label), value);
  }
  await userEvent.selectOptions(screen.getByRole("combobox"), "all");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByDisplayValue(workerKey);
  expect(new Headers(saved?.headers).get("If-Match")).toBe('"fixture-1"');
  expect(JSON.parse(String(saved?.body))).toMatchObject({
    enabled: true,
    access_mode: "all",
    user_ids: "",
    group_ids: "",
    homeserver_url: configuration.homeserver_url,
    server_name: configuration.server_name,
    bot_user_id: configuration.bot_user_id,
    element_url: configuration.element_url,
    worker_url: configuration.worker_url,
    worker_key: "",
    admission_key: "",
  });
  const cached = JSON.stringify(
    queries
      .getQueryCache()
      .getAll()
      .map((query) => query.state.data),
  );
  expect(cached).not.toContain(workerKey);
  expect(cached).not.toContain(admissionKey);
  expect(cached).not.toContain("issued_");
  expect(queries.getMutationCache().getAll()).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "I saved these keys" }));
  expect(screen.queryByDisplayValue(workerKey)).not.toBeInTheDocument();
  expect(screen.getByLabelText("Silo-to-worker key")).toHaveValue("");
  unmount();
});

test("an uncertain credential save is not retried and requires an explicit reload", async () => {
  let writes = 0;
  mount(async () => {
    writes++;
    throw new TypeError("Fixture response lost");
  });
  await screen.findByDisplayValue("https://matrix.other.test");
  await userEvent.selectOptions(screen.getByRole("combobox"), "all");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByRole("alert");
  expect(writes).toBe(1);
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  await userEvent.click(screen.getByRole("button", { name: "Reload settings" }));
  await waitFor(() => expect(screen.getByRole("combobox")).toBeEnabled());
  expect(screen.getByRole("combobox")).toHaveValue("off");
  expect(writes).toBe(1);
});

test("a save completed after leaving the admin profile never reveals its keys", async () => {
  const key = "fixture-old-profile-worker-key-".repeat(2);
  let finish!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  let writes = 0;
  const { queries, rerender } = mount(async () => {
    writes++;
    return pending;
  });
  await screen.findByDisplayValue(configuration.homeserver_url);
  await userEvent.selectOptions(screen.getByRole("combobox"), "all");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(writes).toBe(1));
  auth.profileID = "another-profile";
  setProfileId(auth.profileID);
  rerender(
    <QueryClientProvider client={queries}>
      <SupportChatSettings />
    </QueryClientProvider>,
  );
  await act(async () => {
    finish(
      Response.json(
        { ...configuration, issued_worker_key: key },
        { headers: { ETag: '"fixture-2"' } },
      ),
    );
  });
  expect(screen.queryByDisplayValue(key)).not.toBeInTheDocument();
  expect(
    JSON.stringify(
      queries
        .getQueryCache()
        .getAll()
        .map((query) => query.state.data),
    ),
  ).not.toContain(key);
});
