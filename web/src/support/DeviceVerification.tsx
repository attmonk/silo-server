import { useEffect, useState } from "react";
import {
  VerificationPhase,
  VerificationRequestEvent,
  VerifierEvent,
  type ShowSasCallbacks,
  type VerificationRequest,
  type Verifier,
} from "matrix-js-sdk/lib/crypto-api";
import { useT } from "@/i18n";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import type { SupportMatrixClient } from "./client";

export function DeviceVerification({
  client,
  onClose,
}: {
  client: SupportMatrixClient;
  onClose: () => void;
}) {
  const t = useT();
  const [request, setRequest] = useState<VerificationRequest | null>(null);
  const [sas, setSas] = useState<ShowSasCallbacks | null>(null);
  const [phase, setPhase] = useState(VerificationPhase.Unsent);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let live = true;
    let current: VerificationRequest | null = null;
    let verifier: Verifier | undefined;
    const show = (value: ShowSasCallbacks) => {
      if (live) setSas(value);
    };
    const changed = () => {
      if (!live || !current) return;
      setPhase(current.phase);
      if (current.verifier && current.verifier !== verifier) {
        verifier?.off(VerifierEvent.ShowSas, show);
        setSas(null);
        verifier = current.verifier;
        verifier.on(VerifierEvent.ShowSas, show);
        const existing = verifier.getShowSasCallbacks();
        if (existing) show(existing);
        void verifier.verify().catch(() => {
          if (live) setFailed(true);
        });
      }
    };
    queueMicrotask(() => {
      if (!live) return;
      void client
        .verify()
        .then((value) => {
          current = value;
          if (!live) {
            void value.cancel();
            return;
          }
          setRequest(value);
          value.on(VerificationRequestEvent.Change, changed);
          changed();
        })
        .catch(() => {
          if (live) setFailed(true);
        });
    });
    return () => {
      live = false;
      current?.off(VerificationRequestEvent.Change, changed);
      verifier?.off(VerifierEvent.ShowSas, show);
      if (current?.pending) void current.cancel().catch(() => {});
    };
  }, [client]);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("web.attmonk.supportChat.verify")}</DialogTitle>
          <DialogDescription>{t("web.attmonk.supportChat.verifyHelp")}</DialogDescription>
        </DialogHeader>
        {failed || phase === VerificationPhase.Cancelled ? (
          <p role="alert">{t("web.attmonk.supportChat.failed")}</p>
        ) : phase === VerificationPhase.Done ? (
          <p role="status">{t("web.attmonk.supportChat.verified")}</p>
        ) : sas && (sas.sas.emoji?.length === 7 || sas.sas.decimal?.length === 3) ? (
          <>
            {sas.sas.emoji?.length === 7 && (
              <ol dir="ltr" className="grid grid-cols-4 gap-2 text-center">
                {sas.sas.emoji.map(([symbol, name], index) => (
                  <li key={index} className="flex flex-col items-center gap-1 text-xs">
                    <span aria-hidden="true" className="text-3xl">
                      {symbol}
                    </span>
                    {name}
                  </li>
                ))}
              </ol>
            )}
            {sas.sas.decimal?.length === 3 && (
              <p className="text-center font-mono text-2xl" dir="ltr">
                {sas.sas.decimal.join(" · ")}
              </p>
            )}
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => void sas.confirm().catch(() => setFailed(true))}>
                {t("web.attmonk.supportChat.numbersMatch")}
              </Button>
              <Button variant="outline" onClick={() => sas.mismatch()}>
                {t("web.attmonk.supportChat.numbersDiffer")}
              </Button>
            </div>
          </>
        ) : (
          <>
            <p role="status">{t("web.attmonk.supportChat.verifyPending")}</p>
            {phase === VerificationPhase.Ready ? (
              <Button
                onClick={() =>
                  void request?.startVerification("m.sas.v1").catch(() => setFailed(true))
                }
              >
                {t("web.attmonk.supportChat.compare")}
              </Button>
            ) : null}
          </>
        )}
        <Button variant="ghost" onClick={onClose}>
          {t("common.cancel")}
        </Button>
      </DialogContent>
    </Dialog>
  );
}
