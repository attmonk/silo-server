import { useEffect, useRef, useState, type ReactNode } from "react";
import { Bot, Send, Trash2 } from "lucide-react";
import { captureProfileRequestContext, isCapturedProfileAuthorityActive } from "@/api/client";
import { v2, type V2Result } from "@/api/v2/request";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { useT } from "@/i18n";

type History = Pick<V2Result<"GET /api/v2/support-chat/native">, "available" | "turns">;

export function SupportChoice({ children }: { children: ReactNode }) {
  const t = useT();
  const [context] = useState(captureProfileRequestContext);
  const [history, setHistory] = useState<History | null>(null);
  const [matrix, setMatrix] = useState(() => {
    const p = new URLSearchParams(window.location.hash.slice(1));
    return p.has("code") || p.has("error");
  });
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const sequence = useRef(0);
  const end = useRef<HTMLDivElement>(null);
  const pending = history?.turns.find((turn) => turn.pending)?.id;

  const latestReply = history?.turns[0]?.reply;
  useEffect(() => {
    if (!context) return;
    const id = ++sequence.current;
    const valid = () => id === sequence.current && isCapturedProfileAuthorityActive(context);
    void v2("GET /api/v2/support-chat/native", { profileContext: context })
      .then((data) => {
        if (valid()) setHistory(data);
      })
      .catch(() => {
        if (valid()) setHistory({ available: false, turns: [] });
      });
    return () => {
      sequence.current = -id;
    };
  }, [context]);

  useEffect(() => {
    if (!pending || !context || busy || failed) return;
    const id = sequence.current;
    const timer = setTimeout(() => {
      if (!isCapturedProfileAuthorityActive(context) || id !== sequence.current) return;
      void v2("POST /api/v2/support-chat/native", {
        profileContext: context,
        body: { id: pending, poll: true },
        retryAuthentication: false,
      })
        .then((data) => {
          if (id === sequence.current && isCapturedProfileAuthorityActive(context))
            setHistory(data);
        })
        .catch(() => {
          if (id === sequence.current) setFailed(true);
        });
    }, 1800);
    return () => clearTimeout(timer);
  }, [history, pending, context, busy, failed]);
  useEffect(() => {
    end.current?.scrollIntoView?.({ block: "nearest" });
  }, [history?.turns.length, latestReply, matrix]);

  async function submit(clear: boolean) {
    if (!context || !isCapturedProfileAuthorityActive(context) || busy) return;
    if (
      clear
        ? !window.confirm(t("web.attmonk.supportChat.confirmClear"))
        : !!pending || !draft.trim()
    )
      return;
    const id = ++sequence.current;
    setBusy(true);
    setFailed(false);
    try {
      let result: History;
      if (clear) {
        await v2("DELETE /api/v2/support-chat/native", {
          profileContext: context,
          retryAuthentication: false,
        });
        result = { available: true, turns: [] };
      } else {
        result = await v2("POST /api/v2/support-chat/native", {
          profileContext: context,
          retryAuthentication: false,
          body: { id: crypto.randomUUID(), message: draft.trim(), poll: false },
        });
      }
      if (sequence.current === id && isCapturedProfileAuthorityActive(context)) {
        setHistory(result);
        setDraft("");
      }
    } catch {
      if (sequence.current === id) setFailed(true);
    } finally {
      if (sequence.current === id) setBusy(false);
    }
  }

  if (!context || !history) return <Skeleton className="h-40" />;
  return (
    <>
      {history.available && (
        <div className="mb-4 flex flex-wrap gap-2">
          <Button
            variant={matrix ? "outline" : "default"}
            aria-pressed={!matrix}
            onClick={() => setMatrix(false)}
          >
            {t("web.attmonk.supportChat.nativeTab")}
          </Button>
          <Button
            variant={matrix ? "default" : "outline"}
            aria-pressed={matrix}
            onClick={() => setMatrix(true)}
          >
            {t("web.attmonk.supportChat.matrixTab")}
          </Button>
        </div>
      )}
      {matrix || !history.available ? (
        children
      ) : (
        <section className="bg-card overflow-hidden rounded-xl border">
          <div className="flex items-center gap-3 border-b p-4">
            <Bot aria-hidden className="size-5 shrink-0" />
            <strong className="flex-1">{t("web.attmonk.supportChat.nativeName")}</strong>
            <Button
              variant="ghost"
              size="sm"
              disabled={busy || history.turns.length === 0}
              onClick={() => void submit(true)}
            >
              <Trash2 aria-hidden className="size-4" />
              {t("web.attmonk.supportChat.clearNative")}
            </Button>
          </div>
          <p className="text-muted-foreground px-4 pt-4 text-sm">
            {t("web.attmonk.supportChat.nativeNotice")}
          </p>
          <div
            role="log"
            aria-label={t("web.attmonk.supportChat.title")}
            className="max-h-[48vh] min-h-48 space-y-4 overflow-y-auto p-4"
          >
            {!history.turns.length && (
              <p className="bg-muted w-fit rounded-xl p-3">
                {t("web.attmonk.supportChat.nativeIntro")}
              </p>
            )}
            {[...history.turns].reverse().map((turn) => (
              <div key={turn.id} className="space-y-3">
                <p className="bg-primary text-primary-foreground ms-auto w-fit max-w-[85%] rounded-xl p-3 wrap-anywhere whitespace-pre-wrap">
                  <span className="sr-only">{t("web.attmonk.supportChat.nativeYou")} </span>
                  {turn.message}
                </p>
                <p className="bg-muted w-fit max-w-[90%] rounded-xl p-3 wrap-anywhere whitespace-pre-wrap">
                  <span className="sr-only">{t("web.attmonk.supportChat.nativeName")} </span>
                  {turn.reply ??
                    t(
                      turn.pending && !failed
                        ? "web.attmonk.supportChat.thinking"
                        : "web.attmonk.supportChat.waitingFailed",
                    )}
                </p>
              </div>
            ))}
            <div ref={end} />
          </div>
          {failed && (
            <p role="alert" className="text-destructive px-4 text-sm">
              {t("web.attmonk.supportChat.sendFailed")}
            </p>
          )}
          <form
            className="flex items-end gap-3 border-t p-4"
            onSubmit={(e) => {
              e.preventDefault();
              void submit(false);
            }}
          >
            <Textarea
              aria-label={t("web.attmonk.supportChat.message")}
              placeholder={t("web.attmonk.supportChat.message")}
              rows={2}
              maxLength={2000}
              value={draft}
              disabled={busy}
              onChange={(e) => setDraft(e.target.value)}
            />
            <Button
              type="submit"
              disabled={busy || !!pending || !draft.trim()}
              aria-label={t("web.attmonk.supportChat.send")}
            >
              <Send aria-hidden className="size-4" />
              <span className="hidden sm:inline">{t("web.attmonk.supportChat.send")}</span>
            </Button>
          </form>
        </section>
      )}
    </>
  );
}
