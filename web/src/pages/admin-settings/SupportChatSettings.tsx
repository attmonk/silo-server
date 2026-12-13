import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import {
  captureProfileRequestContext,
  captureSessionIdentity,
  isCapturedProfileAuthorityActive,
  isSessionIdentityCurrent,
} from "@/api/client";
import {
  getSupportChatConfiguration,
  saveSupportChatConfiguration,
  type SupportChatConfiguration,
  type SupportChatUpdate,
} from "@/api/v2/adminSupportChat";
import { V2ProblemError } from "@/api/v2/request";
import { SaveBar } from "@/components/SaveBar";
import { SecretField } from "@/components/settings/SecretField";
import { SettingsPageHeader } from "@/components/settings/SettingsPageHeader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { listAdminUsers } from "@/api/v2/adminUsers";
import { listAccessGroups } from "@/api/v2/accessGroups";
import { useAuth } from "@/hooks/useAuth";
import { useReportUnsavedChanges } from "@/hooks/useUnsavedChanges";
import { useT, type MessageKey } from "@/i18n";

import { FieldGroup } from "./FieldGroup";
import { SettingFieldRow, SETTINGS_CONTROL_WIDTH } from "./SettingField";
import { useStagedDraft } from "./useStagedDraft";

type Draft = Required<SupportChatUpdate>;
type Receipt = { workerKey?: string; admissionKey?: string };

function toDraft(base: SupportChatConfiguration): Draft {
  return {
    enabled: base.enabled,
    access_mode: base.access_mode ?? "selected",
    user_ids: base.user_ids ?? "",
    group_ids: base.group_ids ?? "",
    homeserver_url: base.homeserver_url ?? "",
    server_name: base.server_name,
    bot_user_id: base.bot_user_id,
    element_url: base.element_url ?? "",
    worker_url: base.worker_url ?? "",
    worker_key: "",
    admission_key: "",
  };
}
function countChanges(draft: Draft, base: Draft) {
  return (Object.keys(draft) as (keyof Draft)[]).filter((key) => draft[key] !== base[key]).length;
}
const identityFields = [
  [
    "homeserver_url",
    "web.admin.supportChat.homeserver",
    "web.admin.supportChat.homeserverHelp",
    true,
  ],
  [
    "server_name",
    "web.admin.supportChat.serverName",
    "web.admin.supportChat.serverNameHelp",
    false,
  ],
  ["bot_user_id", "web.admin.supportChat.bot", "web.admin.supportChat.botHelp", false],
  ["element_url", "web.admin.supportChat.element", "web.admin.supportChat.elementHelp", true],
  ["worker_url", "web.admin.supportChat.worker", "web.admin.supportChat.workerHelp", true],
] as const satisfies readonly [keyof Draft, MessageKey, MessageKey, boolean][];

export default function SupportChatSettings() {
  const { user, profile } = useAuth();
  const identity = captureSessionIdentity();
  return <SupportChatEditor key={JSON.stringify([identity, user?.id, profile?.id])} />;
}

function SupportChatEditor() {
  const t = useT();
  const queryClient = useQueryClient();
  const identity = captureSessionIdentity();
  const profileID = captureProfileRequestContext()?.profileId;
  const queryKey = ["admin-support-chat", identity, profileID];
  const query = useQuery({
    queryKey,
    queryFn: getSupportChatConfiguration,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const staged = useStagedDraft(query.data, toDraft, countChanges);
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState<"conflict" | "saveFailed" | null>(null);
  const [receipt, setReceipt] = useState<Receipt | null>(null);
  const form = useRef<HTMLFormElement>(null);
  const mounted = useRef(false);
  const id = useId();
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  useReportUnsavedChanges(staged.changes > 0 || receipt !== null);

  async function save(event: FormEvent) {
    event.preventDefault();
    const { base, draft } = staged;
    if (!base || !draft || !staged.changes || saving || failure || receipt) return;
    if (draft.enabled && draft.access_mode === "selected" && !draft.user_ids && !draft.group_ids)
      return;
    const session = captureSessionIdentity();
    const authority = captureProfileRequestContext();
    const current = () =>
      mounted.current &&
      isSessionIdentityCurrent(session) &&
      (authority
        ? isCapturedProfileAuthorityActive(authority)
        : captureProfileRequestContext() === null);
    setSaving(true);
    try {
      const saved = await saveSupportChatConfiguration(base.etag, draft);
      if (!current()) return;
      queryClient.setQueryData(queryKey, saved.configuration);
      staged.adopt(saved.configuration);
      const workerKey = saved.workerKey || draft.worker_key || undefined;
      const admissionKey = saved.admissionKey || draft.admission_key || undefined;
      if (workerKey || admissionKey) setReceipt({ workerKey, admissionKey });
      toast.success(t("web.admin.supportChat.saved"));
    } catch (error) {
      if (current()) {
        setFailure(
          error instanceof V2ProblemError && error.status === 412 ? "conflict" : "saveFailed",
        );
      }
    } finally {
      if (current()) setSaving(false);
    }
  }

  async function reload() {
    const session = captureSessionIdentity();
    const authority = captureProfileRequestContext();
    const result = await query.refetch();
    const active = authority
      ? isCapturedProfileAuthorityActive(authority)
      : captureProfileRequestContext() === null;
    if (
      mounted.current &&
      isSessionIdentityCurrent(session) &&
      active &&
      result.data &&
      !result.isError
    ) {
      staged.adopt(result.data);
      setFailure(null);
    }
  }

  const draft = staged.draft;
  const selected = !!draft?.enabled && draft.access_mode === "selected";
  const users = useQuery({
    queryKey: [...queryKey, "users"],
    queryFn: () => listAdminUsers(),
    enabled: selected,
    retry: false,
  });
  const groups = useQuery({
    queryKey: [...queryKey, "groups"],
    queryFn: () => listAccessGroups(),
    enabled: selected,
    retry: false,
  });
  const empty = selected && !draft?.user_ids && !draft?.group_ids;
  return (
    <div className="flex h-full flex-col">
      <SettingsPageHeader title={t("web.admin.supportChat.title")} className="mb-8" />
      <div className="flex-1 space-y-5">
        <p className="text-muted-foreground text-sm">{t("web.admin.supportChat.servicesHelp")}</p>
        {failure && (
          <div role="alert" className="space-y-3">
            <p className="text-destructive text-sm">{t(`web.admin.supportChat.${failure}`)}</p>
            <Button
              type="button"
              variant="outline"
              onClick={() => void reload()}
              disabled={query.isFetching}
            >
              {t("web.admin.supportChat.reload")}
            </Button>
          </div>
        )}
        {receipt && (
          <section
            aria-labelledby={`${id}-keys`}
            className="border-border space-y-4 rounded-xl border p-4"
          >
            <h2 id={`${id}-keys`} className="font-medium">
              {t("web.admin.supportChat.generated")}
            </h2>
            <p className="text-muted-foreground text-sm">
              {t("web.admin.supportChat.generatedHelp")}
            </p>
            {receipt.workerKey && (
              <IssuedKey label={t("web.admin.supportChat.workerKey")} value={receipt.workerKey} />
            )}
            {receipt.admissionKey && (
              <IssuedKey
                label={t("web.admin.supportChat.admissionKey")}
                value={receipt.admissionKey}
              />
            )}
            <Button type="button" onClick={() => setReceipt(null)}>
              {t("web.admin.supportChat.keysSaved")}
            </Button>
          </section>
        )}
        {query.isPending ? (
          <Skeleton className="h-64 w-full" />
        ) : !draft || query.isError ? (
          <div role="alert" className="space-y-3">
            <p>{t("web.admin.supportChat.loadFailed")}</p>
            <Button type="button" variant="outline" onClick={() => void reload()}>
              {t("web.admin.supportChat.reload")}
            </Button>
          </div>
        ) : (
          <form
            ref={form}
            method="post"
            action="/api/v2/admin/support-chat/configuration"
            onSubmit={(event) => void save(event)}
            className="space-y-5"
          >
            <fieldset disabled={saving || !!failure || !!receipt} className="min-w-0 space-y-5">
              <legend className="sr-only">{t("web.admin.supportChat.title")}</legend>
              <FieldGroup
                label={t("web.admin.supportChat.connection")}
                description={t("web.admin.supportChat.identityChange")}
              >
                <SettingFieldRow
                  label={t("web.admin.supportChat.access")}
                  htmlFor={id + "-access"}
                  description={t("web.admin.supportChat.accessHelp")}
                >
                  <select
                    id={id + "-access"}
                    className="bg-background border-input w-full rounded-md border px-3 py-2 text-sm"
                    value={draft.enabled ? draft.access_mode : "off"}
                    onChange={(event) => {
                      const mode = event.target.value;
                      staged.update((previous) => ({
                        ...previous,
                        enabled: mode !== "off",
                        access_mode: mode === "all" ? "all" : "selected",
                      }));
                    }}
                  >
                    {(["off", "selected", "all"] as const).map((mode) => (
                      <option value={mode} key={mode}>
                        {t(`web.admin.supportChat.${mode}`)}
                      </option>
                    ))}
                  </select>
                </SettingFieldRow>
                {selected &&
                  (["user_ids", "group_ids"] as const).map((field) => {
                    const query = field === "user_ids" ? users : groups;
                    const chosen = new Set(
                      draft[field]
                        .split(",")
                        .map((x) => x.trim())
                        .filter(Boolean),
                    );
                    const entries = (query.data ?? []).map((item) => ({
                      id: String(item.id),
                      name: "username" in item ? item.username : item.name,
                    }));
                    return (
                      <fieldset key={field} className="py-3">
                        <legend className="text-sm font-medium">
                          {t(
                            field === "user_ids"
                              ? "web.admin.supportChat.users"
                              : "web.admin.supportChat.groups",
                          )}
                        </legend>
                        {query.isError ? (
                          <p role="alert">{t("web.admin.supportChat.loadFailed")}</p>
                        ) : query.isPending ? (
                          <Skeleton className="h-10" />
                        ) : (
                          <div className="grid max-h-56 gap-2 overflow-y-auto sm:grid-cols-2">
                            {entries.map((item) => (
                              <label className="flex items-center gap-2 text-sm" key={item.id}>
                                <input
                                  type="checkbox"
                                  checked={chosen.has(item.id)}
                                  onChange={(event) => {
                                    if (event.target.checked) chosen.add(item.id);
                                    else chosen.delete(item.id);
                                    const next = [...chosen].join(",");
                                    staged.update((previous) => ({ ...previous, [field]: next }));
                                  }}
                                />
                                {item.name}
                              </label>
                            ))}
                          </div>
                        )}
                      </fieldset>
                    );
                  })}
                {empty && <p role="alert">{t("web.admin.supportChat.pick")}</p>}
                {identityFields.map(([field, label, help, origin]) => (
                  <SettingFieldRow
                    key={field}
                    htmlFor={`${id}-${field}`}
                    label={t(label)}
                    description={t(help)}
                    descriptionId={`${id}-${field}-help`}
                    dirty={draft[field] !== staged.base?.[field]}
                  >
                    <Input
                      id={`${id}-${field}`}
                      name={field}
                      value={draft[field]}
                      onChange={(event) =>
                        staged.update((previous) => ({ ...previous, [field]: event.target.value }))
                      }
                      type={origin ? "url" : "text"}
                      required
                      pattern={origin ? "https://[^\\/?#@]+/?" : undefined}
                      maxLength={origin ? 2048 : 255}
                      autoComplete="off"
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                      dir="ltr"
                      aria-describedby={`${id}-${field}-help`}
                      className={SETTINGS_CONTROL_WIDTH}
                    />
                  </SettingFieldRow>
                ))}
              </FieldGroup>
              <FieldGroup
                label={t("web.admin.supportChat.credentials")}
                description={t("web.admin.supportChat.keysHelp")}
              >
                <SecretField
                  label={t("web.admin.supportChat.workerKey")}
                  value={draft.worker_key}
                  configured={staged.base?.has_worker_key ?? false}
                  onChange={(worker_key) =>
                    staged.update((previous) => ({ ...previous, worker_key }))
                  }
                />
                <SecretField
                  label={t("web.admin.supportChat.admissionKey")}
                  value={draft.admission_key}
                  configured={staged.base?.has_admission_key ?? false}
                  onChange={(admission_key) =>
                    staged.update((previous) => ({ ...previous, admission_key }))
                  }
                />
              </FieldGroup>
            </fieldset>
            <button type="submit" hidden>
              {t("common.save")}
            </button>
          </form>
        )}
        <FieldGroup label={t("web.admin.supportChat.verification")}>
          <p className="py-3.5 text-sm">{t("web.admin.supportChat.verificationHelp")}</p>
          {staged.base?.element_url && (
            <Button asChild variant="outline" className="mb-3.5">
              <a href={staged.base.element_url} target="_blank" rel="noopener noreferrer">
                {t("web.admin.supportChat.openElement")}
              </a>
            </Button>
          )}
        </FieldGroup>
      </div>
      <SaveBar
        dirtyCount={staged.changes}
        onSave={() => form.current?.requestSubmit()}
        onDiscard={staged.reset}
        isSaving={saving}
        canSave={
          !failure && !receipt && !empty && (!selected || (users.isSuccess && groups.isSuccess))
        }
      />
    </div>
  );
}

function IssuedKey({ label, value }: { label: string; value: string }) {
  const id = useId();
  const t = useT();
  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      toast.success(t("web.admin.supportChat.copied"));
    } catch {
      toast.error(t("web.admin.supportChat.copyFailed"));
    }
  }
  return (
    <div className="space-y-2">
      <label id={`${id}-label`} htmlFor={id} className="text-sm font-medium">
        {label}
      </label>
      <div className="flex flex-wrap gap-2">
        <Input
          id={id}
          readOnly
          value={value}
          dir="ltr"
          autoComplete="off"
          spellCheck={false}
          className="min-w-0 flex-1 font-mono"
        />
        <Button
          id={`${id}-copy`}
          type="button"
          variant="outline"
          aria-labelledby={`${id}-copy ${id}-label`}
          onClick={() => void copy()}
        >
          {t("web.admin.supportChat.copy")}
        </Button>
      </div>
    </div>
  );
}
