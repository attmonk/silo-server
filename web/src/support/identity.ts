// matrix-js-sdk 45.2.0 exposes identity lookup but no public wrapper for
// OtherUserIdentity.verify(). Keep the Rust bridge isolated and fail closed
// when the SDK changes. Never export a signing key or set local device trust.
type Identity = {
  masterKey: string;
  verify(): Promise<unknown>;
  free(): void;
};
type Bridge = {
  getOlmMachineOrThrow(): {
    userId: { constructor: new (id: string) => unknown; free(): void };
    getIdentity(id: unknown): Promise<Identity | undefined>;
  };
  outgoingRequestProcessor: { makeOutgoingRequest(request: unknown): Promise<unknown> };
};

export function masterPublicKey(record: unknown, user: string) {
  const key = record as { user_id?: string; usage?: string[]; keys?: Record<string, string> };
  const entries = Object.entries(key?.keys ?? {});
  const [id, value] = entries[0] ?? [];
  if (
    key?.user_id !== user ||
    key.usage?.length !== 1 ||
    key.usage[0] !== "master" ||
    entries.length !== 1 ||
    !value ||
    id !== "ed25519:" + value ||
    !/^[A-Za-z0-9+/]{43}$/.test(value)
  )
    throw Error("Invalid public identity");
  return value;
}

export async function signVerifiedBot(
  crypto: unknown,
  bot: string,
  expected: string,
  active: () => void,
) {
  const bridge = crypto as Bridge;
  const machine = bridge.getOlmMachineOrThrow();
  const own = machine.userId;
  const User = own.constructor;
  own.free();
  const identity = await machine.getIdentity(new User(bot));
  if (!identity) throw Error("Missing bot identity");
  try {
    if (masterPublicKey(JSON.parse(identity.masterKey), bot) !== expected)
      throw Error("Bot identity changed");
    active();
    const request = await identity.verify();
    active();
    await bridge.outgoingRequestProcessor.makeOutgoingRequest(request);
  } finally {
    identity.free();
  }
}
