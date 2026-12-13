import { masterPublicKey, signVerifiedBot } from "./identity";
import {
  ClientEvent,
  createClient,
  EventType,
  MatrixEventEvent,
  RoomEvent,
  type MatrixClient,
} from "matrix-js-sdk";
import {
  OnlySignedDevicesIsolationMode,
  EventShieldColour,
  decodeRecoveryKey,
} from "matrix-js-sdk/lib/crypto-api";
import type { VerificationRequest } from "matrix-js-sdk/lib/crypto-api";
import { matrixFetch, matrixLogger, saveMatrixSession, type MatrixSession } from "./auth";
import { onSupportChatForgotten } from "./storage";

export interface ChatMessage {
  id: string;
  sender: string;
  timestamp: number;
  body: string | null;
}
export type ChatFailure =
  | "browserUnavailable"
  | "otherTab"
  | "unsafeRoom"
  | "trustRequired"
  | "mismatch";
export class SupportChatError extends Error {
  constructor(readonly reason: ChatFailure) {
    super(reason);
  }
}

async function acquireStore(device: string): Promise<() => void> {
  if (!globalThis.isSecureContext || !navigator.locks || !globalThis.indexedDB)
    throw new SupportChatError("browserUnavailable");
  let release!: () => void;
  const done = new Promise<void>((resolve) => {
    release = resolve;
  });
  let acquired!: () => void;
  let refused!: (error: unknown) => void;
  const ready = new Promise<void>((resolve, reject) => {
    acquired = resolve;
    refused = reject;
  });
  void navigator.locks
    .request(`silo-matrix:${device}`, { ifAvailable: true }, async (lock) => {
      if (!lock) {
        refused(new SupportChatError("otherTab"));
        return;
      }
      acquired();
      await done;
    })
    .catch(refused);
  await ready;
  return release;
}

export class SupportMatrixClient {
  readonly client: MatrixClient;
  private stopped = false;
  private authorizedRoom: string | null = null;
  private readonly lifecycle = new AbortController();
  private unsubscribe = () => {};
  private recoveryKey: Uint8Array<ArrayBuffer> | null = null;

  private constructor(
    readonly session: MatrixSession,
    private bot: string,
    private active: () => boolean,
    private release: () => void,
  ) {
    this.client = createClient({
      baseUrl: session.baseUrl,
      userId: session.userId,
      deviceId: session.deviceId,
      accessToken: session.accessToken,
      refreshToken: session.refreshToken,
      oauthClientId: session.clientId,
      logger: matrixLogger,
      verificationMethods: ["m.sas.v1"],
      fetchFn: (input, init) => {
        this.assertActive();
        this.checkOutbound(input, init);
        return matrixFetch(input, {
          ...init,
          signal: AbortSignal.any([
            this.lifecycle.signal,
            init?.signal ?? AbortSignal.timeout(35_000),
          ]),
        });
      },
      onTokenRefresh: (tokens) => {
        this.assertActive();
        session.accessToken = tokens.accessToken;
        session.refreshToken = tokens.refreshToken;
        saveMatrixSession(session);
      },
      cryptoCallbacks: {
        getSecretStorageKey: async ({ keys }) => {
          this.assertActive();
          const id = await this.client.secretStorage.getDefaultKeyId();
          if (
            !id ||
            !keys[id] ||
            !this.recoveryKey ||
            !(await this.client.secretStorage.checkKey(this.recoveryKey, keys[id]))
          )
            return null;
          return [id, this.recoveryKey];
        },
      },
    });
  }

  static async open(
    session: MatrixSession,
    bot: string,
    active: () => boolean,
    changed: () => void,
  ): Promise<SupportMatrixClient> {
    const release = await acquireStore(session.deviceId);
    const support = new SupportMatrixClient(session, bot, active, release);
    support.unsubscribe = onSupportChatForgotten(() => support.stop());
    try {
      support.assertActive();
      const storageKey = Uint8Array.from(atob(session.storeKey), (c) => c.charCodeAt(0));
      try {
        await support.client.initRustCrypto({
          cryptoDatabasePrefix: `silo-support-${session.deviceId}`,
          storageKey,
        });
      } finally {
        storageKey.fill(0);
      }
      support.assertActive();
      support.client.getCrypto()!.setDeviceIsolationMode(new OnlySignedDevicesIsolationMode());
      support.client.on(ClientEvent.Sync, changed);
      support.client.on(RoomEvent.Timeline, changed);
      support.client.on(MatrixEventEvent.Decrypted, changed);
      await support.client.startClient({ initialSyncLimit: 40, lazyLoadMembers: false });
      support.assertActive();
      return support;
    } catch (error) {
      support.stop();
      throw error;
    }
  }

  private checkOutbound(input: RequestInfo | URL, init?: RequestInit): void {
    const path = new URL(input instanceof Request ? input.url : String(input)).pathname;
    if (path.includes("/sendToDevice/")) {
      const body = JSON.parse(String(init?.body ?? "{}")) as { messages?: Record<string, unknown> };
      if (
        !body.messages ||
        Object.keys(body.messages).some((user) => user !== this.session.userId && user !== this.bot)
      )
        throw new SupportChatError("unsafeRoom");
    }
    const send = path.match(/\/rooms\/([^/]+)\/send\/([^/]+)\//);
    if (
      send &&
      (decodeURIComponent(send[1]!) !== this.authorizedRoom ||
        decodeURIComponent(send[2]!) !== EventType.RoomMessageEncrypted)
    )
      throw new SupportChatError("unsafeRoom");
  }
  private assertActive(): void {
    if (this.stopped || !this.active()) throw new Error("stale-profile");
  }
  stop(): void {
    if (this.stopped) return;
    this.stopped = true;
    this.lifecycle.abort();
    this.recoveryKey?.fill(0);
    this.recoveryKey = null;
    this.client.stopClient();
    this.client.removeAllListeners();
    this.unsubscribe();
    this.release();
  }
  async signOut(): Promise<void> {
    try {
      this.assertActive();
      await this.client.logout(false);
    } finally {
      this.stop();
    }
  }
  async join(roomId: string): Promise<void> {
    this.assertActive();
    await this.client.joinRoom(roomId);
    await this.checkRoom(roomId);
  }
  async checkRoom(roomId: string): Promise<void> {
    this.assertActive();
    const state = await this.client.roomState(roomId);
    const content = (type: string) =>
      state.find((e) => e.type === type && e.state_key === "")?.content;
    const joined = state
      .filter((e) => e.type === EventType.RoomMember && e.content.membership === "join")
      .map((e) => e.state_key ?? "");
    const invited = state.some(
      (e) => e.type === EventType.RoomMember && e.content.membership === "invite",
    );
    if (
      content(EventType.RoomEncryption)?.algorithm !== "m.megolm.v1.aes-sha2" ||
      content(EventType.RoomJoinRules)?.join_rule !== "invite" ||
      content(EventType.RoomHistoryVisibility)?.history_visibility !== "joined" ||
      content(EventType.RoomGuestAccess)?.guest_access !== "forbidden" ||
      invited ||
      joined.length !== 2 ||
      !joined.includes(this.session.userId) ||
      !joined.includes(this.bot)
    )
      throw new SupportChatError("unsafeRoom");
    this.assertActive();
  }
  async enroll(room: string, confirm: (master: string, botMaster: string) => Promise<void>) {
    await this.checkRoom(room);
    const crypto = this.client.getCrypto()!;
    const { userId, deviceId } = this.session;
    await crypto.getUserDeviceInfo([userId, this.bot], true);
    const own = await crypto.getDeviceVerificationStatus(userId, deviceId);
    if (!own?.isVerified() || !own.signedByOwner) throw new SupportChatError("trustRequired");
    const read = async (user: string) =>
      masterPublicKey((await crypto.getUserCrossSigningKeys(user))?.master_key, user);
    const master = await read(userId),
      botMaster = await read(this.bot);
    this.assertActive();
    await confirm(master, botMaster);
    await this.checkRoom(room);
    if ((await read(userId)) !== master || (await read(this.bot)) !== botMaster)
      throw new SupportChatError("mismatch");
    if (!(await crypto.getUserVerificationStatus(this.bot)).isCrossSigningVerified()) {
      await signVerifiedBot(crypto, this.bot, botMaster, () => this.assertActive());
    }
    if (!(await this.trusted())) throw new SupportChatError("trustRequired");
  }
  async trusted(): Promise<boolean> {
    this.assertActive();
    const crypto = this.client.getCrypto()!;
    await crypto.getUserDeviceInfo([this.session.userId, this.bot], true);
    const own = await crypto.getDeviceVerificationStatus(
      this.session.userId,
      this.session.deviceId,
    );
    const bot = await crypto.getUserVerificationStatus(this.bot);
    this.assertActive();
    return !!own?.isVerified() && bot.isCrossSigningVerified();
  }
  async messages(roomId: string): Promise<ChatMessage[]> {
    await this.checkRoom(roomId);
    const result: ChatMessage[] = [];
    const crypto = this.client.getCrypto()!;
    for (const event of this.client.getRoom(roomId)?.getLiveTimeline().getEvents() ?? []) {
      if (
        event.getWireType() !== EventType.RoomMessageEncrypted ||
        event.isRedacted() ||
        ![this.session.userId, this.bot].includes(event.getSender() ?? "")
      )
        continue;
      await this.client.decryptEventIfNeeded(event);
      const info = await crypto.getEncryptionInfoForEvent(event);
      const text = event.getOriginalContent();
      if (!event.isDecryptionFailure() && text.msgtype !== "m.text" && text.msgtype !== "m.notice")
        continue;
      result.push({
        id: event.getId()!,
        sender: event.getSender()!,
        timestamp: event.getTs(),
        body:
          !event.isDecryptionFailure() &&
          info?.shieldColour === EventShieldColour.NONE &&
          typeof text.body === "string"
            ? text.body
            : null,
      });
    }
    this.assertActive();
    return result;
  }
  async send(roomId: string, body: string, authority: () => Promise<void>): Promise<void> {
    await authority();
    await this.checkRoom(roomId);
    if (!(await this.trusted())) throw new SupportChatError("trustRequired");
    this.assertActive();
    this.authorizedRoom = roomId;
    await this.client.sendTextMessage(roomId, body);
  }
  async earlier(roomId: string): Promise<void> {
    await this.checkRoom(roomId);
    const room = this.client.getRoom(roomId);
    if (room) await this.client.scrollback(room, 40);
    this.assertActive();
  }
  async verify(): Promise<VerificationRequest> {
    this.assertActive();
    return this.client.getCrypto()!.requestOwnUserVerification();
  }
  async recover(key: string): Promise<void> {
    this.assertActive();
    this.recoveryKey = decodeRecoveryKey(key);
    try {
      for (const secret of [
        "m.cross_signing.master",
        "m.cross_signing.self_signing",
        "m.cross_signing.user_signing",
      ] as const) {
        if (!(await this.client.secretStorage.get(secret)))
          throw new Error("existing-keys-required");
      }
      this.assertActive();
      const crypto = this.client.getCrypto()!;
      await crypto.bootstrapCrossSigning({ setupNewCrossSigning: false });
      await crypto.loadSessionBackupPrivateKeyFromSecretStorage();
      await crypto.restoreKeyBackup();
      this.assertActive();
    } finally {
      this.recoveryKey?.fill(0);
      this.recoveryKey = null;
    }
  }
}
