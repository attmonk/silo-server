import { v2, type V2Body, type V2Result } from "./request";

export type SupportChatConfiguration = V2Result<"GET /api/v2/admin/support-chat/configuration"> & {
  etag: string;
};
export type SupportChatUpdate = V2Body<"PUT /api/v2/admin/support-chat/configuration">;

function requireETag(value: string | null): string {
  if (!value || !value.startsWith('"') || !value.endsWith('"')) {
    throw new Error("Missing configuration validator");
  }
  return value;
}

export async function getSupportChatConfiguration(): Promise<SupportChatConfiguration> {
  let etag: string | null = null;
  const configuration = await v2("GET /api/v2/admin/support-chat/configuration", {
    onResponse: (response) => {
      etag = response.headers.get("ETag");
    },
  });
  return { ...configuration, etag: requireETag(etag) };
}

export async function saveSupportChatConfiguration(etag: string, body: SupportChatUpdate) {
  let savedETag: string | null = null;
  const { issued_worker_key, issued_admission_key, ...configuration } = await v2(
    "PUT /api/v2/admin/support-chat/configuration",
    {
      headers: { "If-Match": requireETag(etag) },
      body,
      retryAuthentication: false,
      onResponse: (response) => {
        savedETag = response.headers.get("ETag");
      },
    },
  );
  // One-time credentials stay out of the configuration query and mutation caches.
  return {
    configuration: { ...configuration, etag: requireETag(savedETag) },
    workerKey: issued_worker_key,
    admissionKey: issued_admission_key,
  };
}
