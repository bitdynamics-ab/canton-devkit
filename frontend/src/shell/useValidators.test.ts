import { afterEach, describe, expect, it, vi } from "vitest";
import { renderHook, waitFor } from "@testing-library/react";
import { choose, useValidators } from "./useValidators";
import type { ValidatorsResponse } from "../api";

const topology: ValidatorsResponse = {
  schema_version: 2,
  instance: "demo",
  default_validator: "alpha",
  validators: [
    {
      name: "alpha",
      kind: "validator",
      builtin: false,
      default: true,
      ports: { ledger: 5101 },
      ui_port_key: "alpha_ui",
      has_wallet_ui: false,
      has_ans: false,
    },
    {
      name: "sv",
      kind: "sv",
      builtin: true,
      default: false,
      ports: {},
      ui_port_key: "sv_ui",
      ui_port: 4480,
      has_wallet_ui: true,
      has_ans: false,
    },
  ],
};

function stubFetch(respond: (url: string) => Promise<Response>) {
  const spy = vi.fn().mockImplementation((url: string) => respond(url));
  vi.stubGlobal("fetch", spy);
  return spy;
}

function json(body: unknown, status = 200) {
  return Promise.resolve(
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }),
  );
}

describe("useValidators", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("starts from the built-ins and switches to the instance topology", async () => {
    const spy = stubFetch(() => json(topology));
    const { result } = renderHook(() => useValidators("demo"));

    expect(result.current.names).toEqual(["app-provider", "app-user", "sv"]);
    expect(result.current.loaded).toBe(false);

    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.names).toEqual(["alpha", "sv"]);
    expect(result.current.defaultValidator).toBe("alpha");
    expect(result.current.validators[1].ui_port_key).toBe("sv_ui");
    expect(spy).toHaveBeenCalledWith("/api/instances/demo/validators", expect.anything());
  });

  it("keeps the built-ins when the API fails or answers without validators", async () => {
    stubFetch(() => json({ code: "NOT_FOUND", error: "nope" }, 404));
    const failed = renderHook(() => useValidators("demo"));
    await waitFor(() => expect(failed.result.current.loaded).toBe(true));
    expect(failed.result.current.names).toEqual(["app-provider", "app-user", "sv"]);
    expect(failed.result.current.defaultValidator).toBe("app-provider");

    stubFetch(() => json({ schema_version: 2, instances: [] }));
    const empty = renderHook(() => useValidators("demo"));
    await waitFor(() => expect(empty.result.current.loaded).toBe(true));
    expect(empty.result.current.names).toEqual(["app-provider", "app-user", "sv"]);
  });

  it("does not fetch without an instance", () => {
    const spy = stubFetch(() => json(topology));
    const { result } = renderHook(() => useValidators(null));
    expect(result.current.names).toEqual(["app-provider", "app-user", "sv"]);
    expect(spy).not.toHaveBeenCalled();
  });
});

describe("choose", () => {
  const state = { names: ["alpha", "sv"], defaultValidator: "alpha" };

  it("keeps a known pick", () => {
    expect(choose(state, "sv")).toBe("sv");
  });

  it("falls back to the default for a missing or stale pick", () => {
    expect(choose(state, null)).toBe("alpha");
    expect(choose(state, "app-user")).toBe("alpha");
  });

  it("falls back to the first name when the default is not offered", () => {
    expect(choose({ names: ["sv"], defaultValidator: "alpha" }, null)).toBe("sv");
  });
});
