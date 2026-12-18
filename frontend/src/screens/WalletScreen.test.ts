import { describe, expect, it } from "vitest";
import { walletParticipants } from "./WalletScreen";
import type { ParticipantInfo } from "../api";

function participant(overrides: Partial<ParticipantInfo>): ParticipantInfo {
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

describe("walletParticipants", () => {
  it("lists only participants with a wallet UI, keyed by their ui_port_key", () => {
    const wallets = walletParticipants({
      names: ["app-provider", "alpha", "sv"],
      defaultParticipant: "app-provider",
      loaded: true,
      participants: [
        participant({ name: "app-provider", has_wallet_ui: true, ui_port_key: "app_provider_ui" }),
        participant({ name: "alpha", ui_port_key: "alpha_ui" }),
        participant({ name: "sv", kind: "sv", has_wallet_ui: true, ui_port_key: "sv_ui" }),
      ],
    });
    expect(wallets).toEqual([
      { name: "app-provider", uiPortKey: "app_provider_ui" },
      { name: "sv", uiPortKey: "sv_ui" },
    ]);
  });

  it("falls back to the built-in UI port keys before the API answers", () => {
    const wallets = walletParticipants({
      names: ["app-provider", "app-user", "sv"],
      defaultParticipant: "app-provider",
      loaded: false,
      participants: [],
    });
    expect(wallets.map((w) => w.uiPortKey)).toEqual(["app_provider_ui", "app_user_ui", "sv_ui"]);
  });
});
