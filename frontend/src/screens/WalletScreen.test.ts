import { describe, expect, it } from "vitest";
import { walletValidators } from "./WalletScreen";
import type { ValidatorInfo } from "../api";

function validator(overrides: Partial<ValidatorInfo>): ValidatorInfo {
  return {
    name: "x",
    kind: "validator",
    builtin: false,
    default: false,
    ports: {},
    has_wallet_ui: false,
    has_ans: false,
    ...overrides,
  };
}

describe("walletValidators", () => {
  it("lists only validators with a wallet UI, keyed by their ui_port_key", () => {
    const wallets = walletValidators({
      names: ["app-provider", "alpha", "sv"],
      defaultValidator: "app-provider",
      loaded: true,
      validators: [
        validator({ name: "app-provider", has_wallet_ui: true, ui_port_key: "app_provider_ui" }),
        validator({ name: "alpha", ui_port_key: "alpha_ui" }),
        validator({ name: "sv", kind: "sv", has_wallet_ui: true, ui_port_key: "sv_ui" }),
      ],
    });
    expect(wallets).toEqual([
      { name: "app-provider", uiPortKey: "app_provider_ui" },
      { name: "sv", uiPortKey: "sv_ui" },
    ]);
  });

  it("falls back to the built-in UI port keys before the API answers", () => {
    const wallets = walletValidators({
      names: ["app-provider", "app-user", "sv"],
      defaultValidator: "app-provider",
      loaded: false,
      validators: [],
    });
    expect(wallets.map((w) => w.uiPortKey)).toEqual(["app_provider_ui", "app_user_ui", "sv_ui"]);
  });
});
