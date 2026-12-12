import { webcrypto } from "node:crypto";
import * as fakeIDB from "fake-indexeddb";
import { afterEach, expect, test, vi } from "vitest";
import { SupportMatrixClient } from "./client";
import type { MatrixSession } from "./auth";

const opened: SupportMatrixClient[] = [];
afterEach(() => {
  for (const client of opened.splice(0)) client.stop();
  vi.unstubAllGlobals();
});

test("encrypted browser device persists its keys, rejects a second tab and refuses an unsafe room", async () => {
  vi.stubGlobal("crypto", webcrypto);
  for (const [name, value] of Object.entries(fakeIDB)) {
    if (name === "indexedDB" || name.startsWith("IDB")) vi.stubGlobal(name, value);
  }
  vi.stubGlobal("isSecureContext", true);
  const locks = new Set<string>();
  vi.stubGlobal("navigator", {
    locks: {
      request: async (
        name: string,
        _options: unknown,
        callback: (lock: object | null) => Promise<void>,
      ) => {
        if (locks.has(name)) return callback(null);
        locks.add(name);
        try {
          await callback({ name });
        } finally {
          locks.delete(name);
        }
      },
    },
  });
  let syncs = 0;
  let sends = 0;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input));
      const path = url.pathname;
      if (path.endsWith("/versions"))
        return Response.json({ versions: ["v1.11"], unstable_features: {} });
      if (path.endsWith("/capabilities")) return Response.json({ capabilities: {} });
      if (path.endsWith("/pushrules/"))
        return Response.json({
          global: { override: [], content: [], room: [], sender: [], underride: [] },
        });
      if (path.endsWith("/filter")) return Response.json({ filter_id: "fixture-filter" });
      if (path.endsWith("/keys/upload"))
        return Response.json({ one_time_key_counts: { signed_curve25519: 50 } });
      if (path.endsWith("/keys/query"))
        return Response.json({
          device_keys: {},
          master_keys: {},
          self_signing_keys: {},
          user_signing_keys: {},
        });
      if (path.endsWith("/room_keys/version"))
        return Response.json({ errcode: "M_NOT_FOUND", error: "missing" }, { status: 404 });
      if (path.includes("/account_data/"))
        return Response.json({ errcode: "M_NOT_FOUND", error: "missing" }, { status: 404 });
      if (path.endsWith("/sync")) {
        if (syncs++ === 0)
          return Response.json({
            next_batch: "fixture-1",
            rooms: {},
            device_lists: { changed: [], left: [] },
            device_one_time_keys_count: { signed_curve25519: 50 },
          });
        return new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => reject(init.signal!.reason), {
            once: true,
          });
        });
      }
      if (path.endsWith("/state")) return Response.json([]);
      if (path.includes("/send/")) {
        sends++;
        throw new Error("plaintext must never be sent");
      }
      return Response.json({});
    }),
  );
  const session: MatrixSession = {
    owner: "fixture-profile",
    baseUrl: "https://matrix.example.org",
    userId: "@person:example.org",
    deviceId: `fixture-${crypto.randomUUID()}`,
    clientId: "fixture-client",
    accessToken: "fixture-token",
    storeKey: btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32)))),
  };
  const first = await SupportMatrixClient.open(
    session,
    "@support:example.org",
    () => true,
    () => {},
  );
  opened.push(first);
  const original = await first.client.getCrypto()!.getOwnDeviceKeys();
  expect(original.ed25519).toBeTruthy();
  await expect(
    SupportMatrixClient.open(
      session,
      "@support:example.org",
      () => true,
      () => {},
    ),
  ).rejects.toMatchObject({ reason: "otherTab" });
  await expect(
    first.send("!room:example.org", "private text", async () => {}),
  ).rejects.toMatchObject({ reason: "unsafeRoom" });
  expect(sends).toBe(0);
  first.stop();
  await vi.waitFor(() => expect(locks.size).toBe(0));
  const reopened = await SupportMatrixClient.open(
    session,
    "@support:example.org",
    () => true,
    () => {},
  );
  opened.push(reopened);
  expect(await reopened.client.getCrypto()!.getOwnDeviceKeys()).toEqual(original);
});
