import { describe, expect, it } from "vitest";
import { PARTICIPANT_PALETTE, W, participantColor } from "./tokens";

describe("participantColor", () => {
  it("pins the built-in participants to their existing colours", () => {
    expect(participantColor("app-user")).toBe(W.brand);
    expect(participantColor("app-provider")).toBe(W.teal);
    expect(participantColor("sv")).toBe(W.warn);
  });

  it("colours generated participants by their order, skipping built-ins", () => {
    const order = ["app-provider", "alpha", "sv", "beta", "gamma", "delta", "epsilon"];
    expect(participantColor("alpha", order)).toBe(PARTICIPANT_PALETTE[0]);
    expect(participantColor("beta", order)).toBe(PARTICIPANT_PALETTE[1]);
    expect(participantColor("epsilon", order)).toBe(PARTICIPANT_PALETTE[4 % PARTICIPANT_PALETTE.length]);
  });

  it("gives an unknown participant the first palette colour", () => {
    expect(participantColor("zeta", [])).toBe(PARTICIPANT_PALETTE[0]);
  });

  it("keeps generated colours apart from the built-in ones", () => {
    for (const c of PARTICIPANT_PALETTE) {
      expect([W.brand, W.teal, W.warn]).not.toContain(c);
    }
  });
});
