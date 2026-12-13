import { createClient, OAuth2, type ValidatedAuthMetadata } from "matrix-js-sdk";
import type { Logger } from "matrix-js-sdk/lib/logger";
import { MATRIX_PENDING_KEY, MATRIX_SESSION_KEY } from "./storage";

export interface MatrixConfiguration {
  homeserver_url: string;
  server_name: string;
}
export interface MatrixSession {
  owner: string;
  baseUrl: string;
  userId: string;
  deviceId: string;
  clientId: string;
  accessToken: string;
  refreshToken?: string;
  storeKey: string;
}
interface PendingSignIn {
  owner: string;
  baseUrl: string;
  state: string;
  expiresAt: number;
  redirectUri: string;
  metadata: ValidatedAuthMetadata;
  context: OAuth2["context"];
}

// SDK errors can contain transport payloads. Present translated errors at the view boundary.
const silent = () => {};
export const matrixLogger: Logger = {
  trace: silent,
  debug: silent,
  info: silent,
  warn: silent,
  error: silent,
  getChild: () => matrixLogger,
};
export const matrixFetch: typeof fetch = (input, init) =>
  fetch(input, {
    ...init,
    redirect: "error",
    referrerPolicy: "no-referrer",
    signal: init?.signal ?? AbortSignal.timeout(20_000),
  });

function read<T>(key: string): T | null {
  try {
    return JSON.parse(sessionStorage.getItem(key) ?? "null") as T | null;
  } catch {
    return null;
  }
}
export function readMatrixSession(
  config: MatrixConfiguration,
  owner: string,
): MatrixSession | null {
  const value = read<MatrixSession>(MATRIX_SESSION_KEY);
  if (
    !value ||
    value.owner !== owner ||
    value.baseUrl !== config.homeserver_url ||
    typeof value.userId !== "string" ||
    !value.userId.endsWith(`:${config.server_name}`) ||
    !value.deviceId ||
    !value.accessToken ||
    !value.storeKey
  )
    return null;
  return value;
}
export function saveMatrixSession(session: MatrixSession): void {
  sessionStorage.setItem(MATRIX_SESSION_KEY, JSON.stringify(session));
}

export async function beginMatrixSignIn(
  config: MatrixConfiguration,
  owner: string,
  redirectUri: string,
  active: () => boolean,
): Promise<string> {
  const origin = new URL(config.homeserver_url);
  if (origin.protocol !== "https:" || new URL(redirectUri).protocol !== "https:")
    throw new Error("secure-context-required");
  const client = createClient({
    baseUrl: config.homeserver_url,
    logger: matrixLogger,
    fetchFn: matrixFetch,
  });
  const metadata = await client.getAuthMetadata();
  const clientId = await OAuth2.registerClient(
    metadata,
    {
      application_type: "web",
      client_name: "Silo",
      client_uri: new URL(redirectUri).origin,
      redirect_uris: [redirectUri],
    },
    matrixLogger,
  );
  const oauth = new OAuth2(metadata, { clientId }, matrixLogger, { fetchFn: matrixFetch });
  const state = crypto.randomUUID();
  const url = await oauth.generateAuthorizationCodeGrantUrl(
    state,
    redirectUri,
    "fragment",
    metadata.prompt_values_supported?.includes("login") ? "login" : undefined,
  );
  if (!active()) throw new Error("stale-profile");
  const pending: PendingSignIn = {
    owner,
    baseUrl: config.homeserver_url,
    state,
    expiresAt: Date.now() + 600_000,
    redirectUri,
    metadata,
    context: oauth.context,
  };
  sessionStorage.setItem(MATRIX_PENDING_KEY, JSON.stringify(pending));
  return url;
}

export async function completeMatrixSignIn(
  config: MatrixConfiguration,
  owner: string,
  params: URLSearchParams,
  active: () => boolean,
): Promise<MatrixSession> {
  const pending = read<PendingSignIn>(MATRIX_PENDING_KEY);
  sessionStorage.removeItem(MATRIX_PENDING_KEY);
  if (
    !pending ||
    pending.owner !== owner ||
    pending.baseUrl !== config.homeserver_url ||
    pending.expiresAt <= Date.now() ||
    params.get("state") !== pending.state ||
    !params.get("code") ||
    params.has("error") ||
    (params.has("iss") && params.get("iss") !== pending.metadata.issuer) ||
    !active()
  )
    throw new Error("invalid-sign-in");
  const oauth = new OAuth2(pending.metadata, pending.context, matrixLogger, {
    fetchFn: matrixFetch,
  });
  const tokens = await oauth.completeAuthorizationCodeGrant(
    params.get("code")!,
    pending.redirectUri,
  );
  const client = createClient({
    baseUrl: config.homeserver_url,
    accessToken: tokens.access_token,
    logger: matrixLogger,
    fetchFn: matrixFetch,
  });
  const identity = await client.whoami();
  if (
    !active() ||
    identity.device_id !== pending.context.deviceId ||
    !identity.user_id.endsWith(`:${config.server_name}`)
  ) {
    await oauth
      .revokeToken(
        tokens.refresh_token ?? tokens.access_token,
        tokens.refresh_token ? "refresh_token" : "access_token",
      )
      .catch(silent);
    throw new Error("identity-mismatch");
  }
  const key = crypto.getRandomValues(new Uint8Array(32));
  const session: MatrixSession = {
    owner,
    baseUrl: config.homeserver_url,
    userId: identity.user_id,
    deviceId: identity.device_id,
    clientId: pending.context.clientId,
    accessToken: tokens.access_token,
    refreshToken: tokens.refresh_token,
    storeKey: btoa(String.fromCharCode(...key)),
  };
  key.fill(0);
  saveMatrixSession(session);
  return session;
}

export async function revokeMatrixSession(session: MatrixSession): Promise<void> {
  const client = createClient({
    baseUrl: session.baseUrl,
    userId: session.userId,
    deviceId: session.deviceId,
    accessToken: session.accessToken,
    refreshToken: session.refreshToken,
    oauthClientId: session.clientId,
    onTokenRefresh: () => {},
    fetchFn: matrixFetch,
    logger: matrixLogger,
  });
  try {
    await client.logout(false);
  } finally {
    client.stopClient();
  }
}
