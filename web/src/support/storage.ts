export const MATRIX_SESSION_KEY = "silo-support-chat:session";
export const MATRIX_PENDING_KEY = "silo-support-chat:pending";
const listeners = new Set<() => void>();
let generation = 0;

export function supportChatGeneration(): number {
  return generation;
}

export function forgetSupportChat(): void {
  generation += 1;
  try {
    sessionStorage.removeItem(MATRIX_SESSION_KEY);
    sessionStorage.removeItem(MATRIX_PENDING_KEY);
  } catch {
    // Browser storage may be unavailable; live clients must still stop.
  }
  for (const listener of listeners) {
    try {
      listener();
    } catch {
      /* Credential cleanup must not prevent Silo sign-out. */
    }
  }
}

export function onSupportChatForgotten(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}
