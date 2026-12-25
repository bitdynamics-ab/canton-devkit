import { describe, expect, it } from "vitest";
import { VALIDATOR_PALETTE, W, validatorColor } from "./tokens";

describe("validatorColor", () => {
  it("pins the built-in validators to their existing colours", () => {
    expect(validatorColor("app-user")).toBe(W.brand);
    expect(validatorColor("app-provider")).toBe(W.teal);
    expect(validatorColor("sv")).toBe(W.warn);
  });

  it("colours generated validators by their order, skipping built-ins", () => {
    const order = ["app-provider", "alpha", "sv", "beta", "gamma", "delta", "epsilon"];
    expect(validatorColor("alpha", order)).toBe(VALIDATOR_PALETTE[0]);
    expect(validatorColor("beta", order)).toBe(VALIDATOR_PALETTE[1]);
    expect(validatorColor("epsilon", order)).toBe(VALIDATOR_PALETTE[4 % VALIDATOR_PALETTE.length]);
  });

  it("gives an unknown validator the first palette colour", () => {
    expect(validatorColor("zeta", [])).toBe(VALIDATOR_PALETTE[0]);
  });

  it("keeps generated colours apart from the built-in ones", () => {
    for (const c of VALIDATOR_PALETTE) {
      expect([W.brand, W.teal, W.warn]).not.toContain(c);
    }
  });
});
