import { webcrypto } from "node:crypto";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { beginMatrixSignIn, completeMatrixSignIn, readMatrixSession } from "./auth";
import { forgetSupportChat, supportChatGeneration } from "./storage";

const config = { homeserver_url: "https://matrix.example.org", server_name: "example.org" };
const owner = JSON.stringify(["https://silo.example.org", "login-1", "profile-1"]);
const metadata = {
  issuer: "https://matrix.example.org/auth/",
  authorization_endpoint: "https://matrix.example.org/auth/authorize",
  token_endpoint: "https://matrix.example.org/auth/token",
  registration_endpoint: "https://matrix.example.org/auth/register",
  revocation_endpoint: "https://matrix.example.org/auth/revoke",
  grant_types_supported: ["authorization_code", "refresh_token"],
  response_types_supported: ["code"],
  response_modes_supported: ["query", "fragment"],
  code_challenge_methods_supported: ["S256"],
};
let authorization: URL;
let tokenRequests: URLSearchParams[];
beforeEach(() => {
  sessionStorage.clear();
  tokenRequests = [];
  vi.stubGlobal("crypto", webcrypto);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(input instanceof Request ? input.url : String(input));
      if (url.pathname.endsWith("auth_metadata")) return Response.json(metadata);
      if (url.pathname.endsWith("/register")) return Response.json({ client_id: "silo-browser" });
      if (url.pathname.endsWith("/token")) {
        tokenRequests.push(new URLSearchParams(String(init?.body)));
        return Response.json({
          access_token: "fixture-access",
          refresh_token: "fixture-refresh",
          token_type: "Bearer",
        });
      }
      if (url.pathname.endsWith("/account/whoami"))
        return Response.json({
          user_id: "@person:example.org",
          device_id: authorization.searchParams.get("scope")!.split("urn:matrix:client:device:")[1],
        });
      throw new Error(`Unexpected fixture route: ${url.pathname}`);
    }),
  );
});
afterEach(() => {
  forgetSupportChat();
  vi.unstubAllGlobals();
});

test("Matrix sign-in exchanges PKCE only for the same Silo login, profile and state", async () => {
  authorization = new URL(
    await beginMatrixSignIn(config, owner, "https://silo.example.org/support", () => true),
  );
  expect(authorization.searchParams.get("response_mode")).toBe("fragment");
  expect(authorization.searchParams.get("code_challenge_method")).toBe("S256");
  const callback = new URLSearchParams({
    code: "fixture-code",
    state: authorization.searchParams.get("state")!,
    iss: metadata.issuer,
  });
  await expect(
    completeMatrixSignIn(config, "another-profile", callback, () => true),
  ).rejects.toThrow();
  expect(tokenRequests).toHaveLength(0);
  expect(readMatrixSession(config, owner)).toBeNull();
});

test("Matrix sign-in persists only the browser's own independently issued device", async () => {
  authorization = new URL(
    await beginMatrixSignIn(config, owner, "https://silo.example.org/support", () => true),
  );
  const callback = new URLSearchParams({
    code: "fixture-code",
    state: authorization.searchParams.get("state")!,
    iss: metadata.issuer,
  });
  const session = await completeMatrixSignIn(config, owner, callback, () => true);
  expect(session.userId).toBe("@person:example.org");
  expect(session.deviceId).toBeTruthy();
  expect(tokenRequests[0]!.get("code_verifier")).toBeTruthy();
  expect(readMatrixSession(config, owner)?.deviceId).toBe(session.deviceId);
  expect(readMatrixSession(config, "another-login")).toBeNull();
});

test("changing household profile clears the Matrix session before it can be reused", async () => {
  const { setProfileId } = await import("@/api/client");
  setProfileId("profile-1");
  authorization = new URL(
    await beginMatrixSignIn(config, owner, "https://silo.example.org/support", () => true),
  );
  await completeMatrixSignIn(
    config,
    owner,
    new URLSearchParams({ code: "fixture-code", state: authorization.searchParams.get("state")! }),
    () => true,
  );
  setProfileId("profile-2");
  setProfileId("profile-1");
  expect(readMatrixSession(config, owner)).toBeNull();
  setProfileId(null);
});

test("a late Matrix proof after the Silo profile changes is discarded", async () => {
  const { setProfileId } = await import("@/api/client");
  setProfileId("profile-1");
  authorization = new URL(
    await beginMatrixSignIn(config, owner, "https://silo.example.org/support", () => true),
  );
  const generation = supportChatGeneration();
  const transport = globalThis.fetch;
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const response = await transport(input, init);
    if (String(input).includes("/account/whoami")) {
      setProfileId("profile-2");
      setProfileId("profile-1");
    }
    return response;
  });
  await expect(
    completeMatrixSignIn(
      config,
      owner,
      new URLSearchParams({
        code: "fixture-code",
        state: authorization.searchParams.get("state")!,
      }),
      () => supportChatGeneration() === generation,
    ),
  ).rejects.toThrow();
  expect(tokenRequests).toHaveLength(1);
  expect(readMatrixSession(config, owner)).toBeNull();
});

test.each(["wrong-state", "expired-proof"])(
  "Matrix callback rejects %s before exchanging tokens",
  async (reason) => {
    authorization = new URL(
      await beginMatrixSignIn(config, owner, "https://silo.example.org/support", () => true),
    );
    const clock =
      reason === "expired-proof"
        ? vi.spyOn(Date, "now").mockReturnValue(Date.now() + 610_000)
        : null;
    try {
      await expect(
        completeMatrixSignIn(
          config,
          owner,
          new URLSearchParams({
            code: "fixture-code",
            state:
              reason === "wrong-state"
                ? "unexpected-state"
                : authorization.searchParams.get("state")!,
          }),
          () => true,
        ),
      ).rejects.toThrow();
      expect(tokenRequests).toHaveLength(0);
      expect(readMatrixSession(config, owner)).toBeNull();
    } finally {
      clock?.mockRestore();
    }
  },
);
