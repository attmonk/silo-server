import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type FormEvent,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { MessageCircle, ShieldCheck } from "lucide-react";
import {
  captureProfileRequestContext,
  captureSessionIdentity,
  isCapturedProfileAuthorityActive,
} from "@/api/client";
import { v2, type V2Result } from "@/api/v2/request";
import { useAuth } from "@/hooks/useAuth";
import { useDocumentTitle } from "@/hooks/useDocumentTitle";
import { useT, type MessageKey } from "@/i18n";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Skeleton } from "@/components/ui/skeleton";
import { formatDate } from "@/lib/datetime";
import {
  beginMatrixSignIn,
  completeMatrixSignIn,
  readMatrixSession,
  revokeMatrixSession,
  type MatrixSession,
} from "@/support/auth";
import { SupportMatrixClient, SupportChatError, type ChatMessage } from "@/support/client";
import {
  forgetSupportChat,
  onSupportChatForgotten,
  supportChatGeneration,
} from "@/support/storage";
import { SupportChoice } from "@/support/NativeChat";
import { DeviceVerification } from "@/support/DeviceVerification";

type Connection = V2Result<"GET /api/v2/support-chat/connection">;
interface ChatState {
  connection: Connection;
  owner: string;
  session: MatrixSession | null;
  client: SupportMatrixClient | null;
}

export default function SupportChat() {
  const t = useT();
  const { user, profile, isImpersonating } = useAuth();
  useDocumentTitle(t("web.attmonk.supportChat.title"));
  const capability = useQuery({
    queryKey: ["support-chat", "capabilities"],
    queryFn: () => v2("GET /api/v2/support-chat/capabilities"),
    retry: false,
    staleTime: 30_000,
  });
  const generation = useSyncExternalStore(onSupportChatForgotten, supportChatGeneration);
  const identity = captureSessionIdentity();
  const key = JSON.stringify([identity, user?.id, profile?.id, generation]);
  return (
    <div className="mx-auto w-full max-w-4xl px-4 py-8 sm:px-6">
      <div className="mb-2 flex items-center gap-2.5">
        <MessageCircle className="size-6" aria-hidden="true" />
        <h1 className="text-2xl font-semibold">{t("web.attmonk.supportChat.title")}</h1>
      </div>
      {capability.isPending ? (
        <Skeleton className="h-40" />
      ) : capability.data?.state !== "available" || isImpersonating ? (
        <p>{t("web.attmonk.supportChat.unavailable")}</p>
      ) : (
        <SupportChoice key={key}>
          <p className="text-muted-foreground mb-6 text-sm">
            {t("web.attmonk.supportChat.subtitle")}
          </p>
          <PersonalChat />
        </SupportChoice>
      )}
    </div>
  );
}

function PersonalChat() {
  const t = useT();
  const [context] = useState(captureProfileRequestContext);
  const [generation] = useState(supportChatGeneration);
  const active = useCallback(
    () =>
      generation === supportChatGeneration() &&
      !!context &&
      isCapturedProfileAuthorityActive(context),
    [context, generation],
  );
  const current = useRef<ChatState | null>(null);
  const [state, setState] = useState<ChatState | null>(null);
  const [error, setError] = useState<MessageKey | null>(null);
  const [busy, setBusy] = useState(false);
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [trusted, setTrusted] = useState(false);
  const [deviceKey, setDeviceKey] = useState("");
  const [revision, setRevision] = useState(0);
  const [body, setBody] = useState("");
  const [recovery, setRecovery] = useState("");
  const [verification, setVerification] = useState(false);
  const operation = useRef(false);

  const readConnection = useCallback(
    () => v2("GET /api/v2/support-chat/connection", { profileContext: context! }),
    [context],
  );
  const changed = useCallback(() => {
    if (active()) setRevision((value) => value + 1);
  }, [active]);
  const refresh = useCallback(async () => {
    const connection = await readConnection();
    if (!active()) return;
    const previous = current.current;
    if (!previous) return;
    if (
      connection.homeserver_url !== previous.connection.homeserver_url ||
      connection.bot_user_id !== previous.connection.bot_user_id ||
      connection.binding_id !== previous.connection.binding_id
    ) {
      previous.client?.stop();
      setMessages([]);
      setTrusted(false);
      forgetSupportChat();
      const next = { ...previous, connection, client: null, session: null };
      current.current = next;
      setState(next);
      return;
    }
    const next = { ...previous, connection };
    current.current = next;
    setState(next);
  }, [active, readConnection]);

  useEffect(() => {
    let live = true;
    const valid = () => live && active();
    queueMicrotask(() => {
      if (!valid()) return;
      void (async () => {
        const [connection, sessions] = await Promise.all([
          readConnection(),
          v2("GET /api/v2/auth/sessions", { query: { limit: 1 } }),
        ]);
        if (!valid() || !sessions.current_session?.id) throw new Error("personal-session-required");
        const owner = JSON.stringify([
          context!.serverOrigin,
          sessions.current_session.id,
          context!.profileId,
        ]);
        const params = new URLSearchParams(window.location.hash.slice(1));
        const callback = params.has("code") || params.has("error");
        if (callback)
          window.history.replaceState(window.history.state, "", window.location.pathname);
        const session = callback
          ? await completeMatrixSignIn(connection, owner, params, valid)
          : readMatrixSession(connection, owner);
        if (!valid()) return;
        const next: ChatState = { connection, owner, session, client: null };
        current.current = next;
        setState(next);
        if (session) {
          if (connection.matrix_user_id && connection.matrix_user_id !== session.userId)
            throw new SupportChatError("mismatch");
          next.client = await SupportMatrixClient.open(
            session,
            connection.bot_user_id,
            valid,
            changed,
          );
          if (!valid()) {
            next.client.stop();
            return;
          }
          current.current = { ...next };
          setState({ ...next });
          setDeviceKey((await next.client.client.getCrypto()!.getOwnDeviceKeys()).ed25519);
        }
      })().catch((problem) => {
        if (valid())
          setError(
            problem instanceof SupportChatError
              ? `web.attmonk.supportChat.${problem.reason}`
              : "web.attmonk.supportChat.failed",
          );
      });
    });
    return () => {
      live = false;
      current.current?.client?.stop();
      current.current = null;
    };
  }, [active, changed, context, readConnection]);

  const hasState = state !== null;
  useEffect(() => {
    if (!hasState) return;
    let live = true;
    const check = () => {
      if (document.visibilityState === "visible")
        void refresh().catch(() => {
          if (live && active()) {
            setMessages([]);
            setTrusted(false);
            setError("web.attmonk.supportChat.unavailable");
          }
        });
    };
    const timer = setInterval(check, 15_000);
    window.addEventListener("focus", check);
    return () => {
      live = false;
      clearInterval(timer);
      window.removeEventListener("focus", check);
    };
  }, [active, hasState, refresh]);

  useEffect(() => {
    const client = state?.client;
    const room = state?.connection.room_id;
    if (!client || !room) return;
    let live = true;
    void (async () => {
      if (client.client.getRoom(room)?.getMyMembership() !== "join") await client.join(room);
      const [rows, safe] = await Promise.all([client.messages(room), client.trusted()]);
      if (live && active()) {
        setMessages(rows);
        setTrusted(safe);
      }
    })().catch((problem) => {
      if (live && active()) {
        setMessages([]);
        setTrusted(false);
        setError(
          problem instanceof SupportChatError
            ? `web.attmonk.supportChat.${problem.reason}`
            : "web.attmonk.supportChat.failed",
        );
      }
    });
    return () => {
      live = false;
    };
  }, [active, state?.client, state?.connection.room_id, revision]);

  async function action(
    work: (value: ChatState) => Promise<void>,
    failure: MessageKey = "web.attmonk.supportChat.failed",
  ) {
    if (operation.current || !current.current || !active()) return;
    operation.current = true;
    setBusy(true);
    setError(null);
    try {
      await work(current.current);
    } catch (problem) {
      if (active())
        setError(
          problem instanceof SupportChatError
            ? `web.attmonk.supportChat.${problem.reason}`
            : failure,
        );
    } finally {
      operation.current = false;
      if (active()) setBusy(false);
    }
  }
  async function link(value: ChatState) {
    if (!value.client || !value.session) return;
    const challenge = await v2("POST /api/v2/support-chat/link-challenges", {
      profileContext: context!,
    });
    const proof = await value.client.client.getOpenIdToken();
    if (!active()) return;
    const connection = await v2("POST /api/v2/support-chat/connection", {
      profileContext: context!,
      body: {
        challenge: challenge.challenge,
        matrix_server_name: proof.matrix_server_name,
        openid_access_token: proof.access_token,
      },
    });
    if (active()) {
      const next = { ...value, connection };
      current.current = next;
      setState(next);
    }
  }
  async function send(event: FormEvent) {
    event.preventDefault();
    if (!body.trim()) return;
    const text = body;
    await action(async (value) => {
      if (!value.client || !value.connection.room_id) return;
      await value.client.send(value.connection.room_id, text, async () => {
        const fresh = await readConnection();
        if (
          !active() ||
          fresh.binding_id !== value.connection.binding_id ||
          fresh.room_id !== value.connection.room_id ||
          fresh.matrix_user_id !== value.session?.userId
        )
          throw new Error("revoked-link");
      });
      if (active()) {
        setBody("");
        changed();
      }
    }, "web.attmonk.supportChat.sendFailed");
  }

  if (!active()) return null;
  const connection = state?.connection;
  const client = state?.client;
  const session = state?.session;
  const room = connection?.room_id;
  const hasBinding = !!connection?.binding_id;
  const linked = hasBinding && connection?.matrix_user_id === session?.userId;
  const element = connection
    ? `${connection.element_url}/#/${room ? `room/${encodeURIComponent(room)}` : ""}`
    : null;
  return (
    <div className="space-y-5">
      {error ? (
        <p role="alert" className="text-destructive text-sm">
          {t(error)}
        </p>
      ) : null}
      {!state ? (
        error ? (
          <Button variant="outline" onClick={() => window.location.reload()}>
            {t("common.tryAgain")}
          </Button>
        ) : (
          <Skeleton className="h-40" />
        )
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-3">
            {session ? (
              <p className="min-w-0 text-sm">
                {t("web.attmonk.supportChat.signedIn", { user: session.userId })}
              </p>
            ) : (
              <Button
                disabled={busy}
                onClick={() =>
                  void action(async (value) => {
                    const target = await beginMatrixSignIn(
                      value.connection,
                      value.owner,
                      `${window.location.origin}/support`,
                      active,
                    );
                    if (active()) window.location.assign(target);
                  })
                }
              >
                {t("web.attmonk.supportChat.signIn")}
              </Button>
            )}
            {element ? (
              <Button variant="outline" asChild>
                <a href={element} target="_blank" rel="noopener noreferrer">
                  {t("web.attmonk.supportChat.openElement")}
                </a>
              </Button>
            ) : null}
            <Button
              variant="ghost"
              disabled={busy}
              onClick={() =>
                void action(async () => {
                  await refresh();
                  changed();
                })
              }
            >
              {t("web.attmonk.supportChat.refresh")}
            </Button>
            {session ? (
              <Button
                variant="ghost"
                disabled={busy}
                onClick={() =>
                  void action(async (value) => {
                    try {
                      if (value.client) await value.client.signOut();
                      else if (value.session) await revokeMatrixSession(value.session);
                    } finally {
                      forgetSupportChat();
                      if (active()) {
                        const next = { ...value, client: null, session: null };
                        current.current = next;
                        setState(next);
                        setMessages([]);
                        setTrusted(false);
                      }
                    }
                  })
                }
              >
                {t("web.attmonk.supportChat.signOut")}
              </Button>
            ) : null}
          </div>
          {client && !linked ? (
            <div className="bg-card space-y-3 rounded-xl border p-5">
              <p className="text-sm">{t("web.attmonk.supportChat.linkHelp")}</p>
              <Button disabled={busy} onClick={() => void action(link)}>
                {t("web.attmonk.supportChat.link")}
              </Button>
            </div>
          ) : null}
          {hasBinding ? (
            <div className="flex flex-wrap items-center gap-3">
              {linked && !room ? (
                <Button
                  disabled={busy || connection?.room_pending}
                  onClick={() =>
                    void action(async (value) => {
                      await v2("POST /api/v2/support-chat/room", { profileContext: context! });
                      await refresh();
                      if (active()) {
                        const fresh = current.current;
                        if (fresh && fresh.connection.binding_id === value.connection.binding_id)
                          changed();
                      }
                    })
                  }
                >
                  {t("web.attmonk.supportChat.createRoom")}
                </Button>
              ) : null}
              {connection?.room_pending ? (
                <p role="status" className="text-muted-foreground text-sm">
                  {t("web.attmonk.supportChat.waitingRoom")}
                </p>
              ) : null}
              <Button
                variant="ghost"
                disabled={busy}
                onClick={() => {
                  if (
                    window.confirm(
                      `${t("web.attmonk.supportChat.confirmUnlink")}\n\n${t("web.attmonk.supportChat.unlinkHelp")}`,
                    )
                  )
                    void action(async (value) => {
                      await v2("DELETE /api/v2/support-chat/connection", {
                        profileContext: context!,
                      });
                      try {
                        if (value.client) await value.client.signOut();
                        else if (value.session) await revokeMatrixSession(value.session);
                      } finally {
                        forgetSupportChat();
                        await refresh();
                      }
                    });
                }}
              >
                {t("web.attmonk.supportChat.unlink")}
              </Button>
            </div>
          ) : null}
          {client ? (
            <div className="border-border space-y-3 rounded-xl border p-5">
              <p className="text-muted-foreground text-xs">
                {t("web.attmonk.supportChat.device", { device: session!.deviceId })}
              </p>
              <p className="text-muted-foreground text-xs break-all">
                {t("web.attmonk.supportChat.deviceKey", { key: deviceKey })}
              </p>
              {trusted ? (
                <p className="flex items-center gap-2 text-sm">
                  <ShieldCheck className="size-4" aria-hidden="true" />
                  {t("web.attmonk.supportChat.verified")}
                </p>
              ) : (
                <p className="text-muted-foreground text-sm">
                  {t("web.attmonk.supportChat.trustRequired")}
                </p>
              )}
              {linked && room && (
                <Button
                  className="me-2"
                  disabled={busy}
                  onClick={() =>
                    void action(async (value) => {
                      const { binding_id, room_id, matrix_user_id } = value.connection;
                      if (
                        !binding_id ||
                        !room_id ||
                        !value.client ||
                        !value.session ||
                        matrix_user_id !== value.session.userId
                      )
                        return;
                      const device = value.session.deviceId;
                      await value.client.enroll(room_id, async (master, bot_master) => {
                        if (!active() || current.current?.connection.binding_id !== binding_id)
                          throw new SupportChatError("mismatch");
                        await v2("POST /api/v2/support-chat/verify-device", {
                          profileContext: context!,
                          body: { binding_id, device, master, bot_master },
                          retryAuthentication: false,
                        });
                      });
                      changed();
                    })
                  }
                >
                  {t("web.attmonk.supportChat.enroll")}
                </Button>
              )}
              <Button variant="outline" disabled={busy} onClick={() => setVerification(true)}>
                {t("web.attmonk.supportChat.verify")}
              </Button>
              <p className="text-muted-foreground text-sm">
                {t("web.attmonk.supportChat.historyHelp")}
              </p>
              <form
                className="space-y-2"
                onSubmit={(event) => {
                  event.preventDefault();
                  const key = recovery;
                  setRecovery("");
                  void action(async (value) => {
                    await value.client!.recover(key);
                    changed();
                  });
                }}
              >
                <Label htmlFor="support-recovery">{t("web.attmonk.supportChat.recoveryKey")}</Label>
                <p id="support-recovery-hint" className="text-muted-foreground text-xs">
                  {t("web.attmonk.supportChat.recoveryHelp")}
                </p>
                <Input
                  id="support-recovery"
                  aria-describedby="support-recovery-hint"
                  type="password"
                  autoComplete="off"
                  value={recovery}
                  onChange={(event) => setRecovery(event.target.value)}
                  disabled={busy}
                />
                <Button variant="outline" type="submit" disabled={busy || !recovery.trim()}>
                  {t("web.attmonk.supportChat.recover")}
                </Button>
              </form>
              {verification ? (
                <DeviceVerification
                  client={client}
                  onClose={() => {
                    setVerification(false);
                    changed();
                  }}
                />
              ) : null}
            </div>
          ) : null}
          {client && linked && room ? (
            <div className="bg-card overflow-hidden rounded-xl border">
              <Button
                variant="ghost"
                disabled={busy}
                className="m-2"
                onClick={() =>
                  void action(async () => {
                    await client.earlier(room);
                    changed();
                  })
                }
              >
                {t("web.attmonk.supportChat.loadOlder")}
              </Button>
              <ol
                className="max-h-[55dvh] min-h-48 space-y-4 overflow-y-auto p-5"
                aria-label={t("web.attmonk.supportChat.title")}
                aria-live="polite"
                aria-relevant="additions"
                tabIndex={0}
              >
                {messages.map((message) => (
                  <li
                    key={message.id}
                    className={message.sender === session?.userId ? "ms-8" : "me-8"}
                  >
                    <p
                      className="text-muted-foreground mb-1 flex flex-wrap gap-2 text-xs"
                      dir="auto"
                    >
                      <bdi>{message.sender}</bdi>
                      <time dateTime={new Date(message.timestamp).toISOString()}>
                        {formatDate(new Date(message.timestamp), "numeric")}
                      </time>
                    </p>
                    <p
                      className="bg-muted rounded-lg px-3 py-2 text-sm break-words whitespace-pre-wrap"
                      dir="auto"
                    >
                      {message.body ?? t("web.attmonk.supportChat.undecryptable")}
                    </p>
                  </li>
                ))}
              </ol>
              {messages.length === 0 ? (
                <p className="text-muted-foreground px-5 pb-5 text-sm">
                  {t("web.attmonk.supportChat.empty")}
                </p>
              ) : null}
              <form className="space-y-3 border-t p-5" onSubmit={(event) => void send(event)}>
                <Label htmlFor="support-message">{t("web.attmonk.supportChat.message")}</Label>
                <Textarea
                  id="support-message"
                  dir={body ? "auto" : undefined}
                  value={body}
                  maxLength={8000}
                  onChange={(event) => setBody(event.target.value)}
                  disabled={busy || !trusted || !!error}
                />
                <Button type="submit" disabled={busy || !trusted || !!error || !body.trim()}>
                  {t("web.attmonk.supportChat.send")}
                </Button>
              </form>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}
