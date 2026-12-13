import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { VerificationPhase } from "matrix-js-sdk/lib/crypto-api";
import { DeviceVerification } from "./DeviceVerification";
import type { SupportMatrixClient } from "./client";

afterEach(cleanup);

test("shows all seven SAS emoji in order alongside numbers without auto-confirming", async () => {
  const confirm = vi.fn();
  const names = ["Dog", "Cat", "Dog", "Tree", "Gift", "Fish", "Ball"];
  const verifier = {
    on: vi.fn(),
    off: vi.fn(),
    verify: () => Promise.resolve(),
    getShowSasCallbacks: () => ({
      sas: { emoji: names.map((name) => ["⭐", name]), decimal: [1234, 5678, 2345] },
      confirm,
    }),
  };
  const request = { phase: VerificationPhase.Started, verifier, on: vi.fn(), off: vi.fn() };
  const client = { verify: async () => request } as unknown as SupportMatrixClient;
  render(<DeviceVerification client={client} onClose={() => {}} />);
  expect((await screen.findAllByRole("listitem")).map((el) => el.textContent)).toEqual(
    names.map((name) => "⭐" + name),
  );
  expect(screen.getByText("1234 · 5678 · 2345")).toBeTruthy();
  expect(confirm).not.toHaveBeenCalled();
});
