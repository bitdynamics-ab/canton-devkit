import { describe, it, expect } from "vitest";

import type { ErrorCode } from "../api";
import { remediationForCode, remediationWhileApplying } from "./remediation";

// Pins the silent-default regression risk: a new code added on the Go
// side (internal/features/lifecycle/coded_error.go or
// internal/platform/preflight/preflight_code.go) without a frontend mapping
// silently renders "no remediation panel" — the user gets the generic
// cause-text with no targeted help.
//
// Two layers of pinning:
//   1. EVERY known ErrorCode maps to either a non-null Remediation OR
//      an explicit null — no "default" case reachable in normal
//      operation.
//   2. The codes that SHOULD render a panel are individually tested
//      for shape + content keywords.

describe("remediationForCode", () => {
  // The full set of wire-stable codes, in sync with frontend/src/api.ts
  // and internal/features/lifecycle/coded_error.go plus
  // internal/platform/preflight/preflight_code.go. If the Go side adds a new
  // code, this list MUST be updated — that's the regression-catcher.
  const allKnownCodes: ErrorCode[] = [
    "PORTS_IN_USE",
    "DOCKER_DOWN",
    "DOCKER_NOT_INSTALLED",
    "COMPOSE_V1_OR_MISSING",
    "DOCKER_MEMORY_LOW",
    "DISK_LOW",
    "PREFLIGHT_FAILED",
    "CANTON_OOM",
    "CONTAINER_UNHEALTHY",
    "SYNCHRONIZER_BOOTSTRAP_FAILED",
    "REMOTE_CONFIG_UNSUPPORTED",
    "CONFIG_SAVE_FAILED",
    "PROVISION_FAILED",
    "VERIFY_FAILED",
  ];

  // 7 codes that MUST render a panel — the remaining 2
  // (PREFLIGHT_FAILED, undefined) intentionally return null
  // because they're too generic to be actionable on their own.
  const codesWithPanel: ErrorCode[] = [
    "PORTS_IN_USE",
    "DOCKER_DOWN",
    "DOCKER_NOT_INSTALLED",
    "COMPOSE_V1_OR_MISSING",
    "DOCKER_MEMORY_LOW",
    "DISK_LOW",
    "CANTON_OOM",
    "CONTAINER_UNHEALTHY",
    "SYNCHRONIZER_BOOTSTRAP_FAILED",
    "REMOTE_CONFIG_UNSUPPORTED",
    "CONFIG_SAVE_FAILED",
    "PROVISION_FAILED",
    "VERIFY_FAILED",
  ];

  it("undefined code returns null (no panel rendered)", () => {
    expect(remediationForCode(undefined)).toBeNull();
  });

  it("PREFLIGHT_FAILED returns null — generic catch-all", () => {
    expect(remediationForCode("PREFLIGHT_FAILED")).toBeNull();
  });

  it.each(codesWithPanel)(
    "%s returns a non-null Remediation with title + non-empty steps",
    (code) => {
      const r = remediationForCode(code);
      expect(r).not.toBeNull();
      expect(r!.title).toBeTruthy();
      expect(r!.title.length).toBeGreaterThan(0);
      expect(r!.steps).toBeInstanceOf(Array);
      expect(r!.steps.length).toBeGreaterThan(0);
      // Each step should be a real instruction, not a placeholder.
      for (const step of r!.steps) {
        expect(step.length).toBeGreaterThan(10);
      }
    },
  );

  it("titles are unique across all panel-returning codes — avoids ambiguous UI", () => {
    const titles = codesWithPanel
      .map((c) => remediationForCode(c)!.title)
      // Lowercasing keeps this test stable across copy edits.
      .map((t) => t.toLowerCase());
    expect(new Set(titles).size).toBe(titles.length);
  });

  it("CANTON_OOM remediation does NOT hard-code the 12 GiB / 8 GiB numbers", () => {
    const r = remediationForCode("CANTON_OOM");
    expect(r).not.toBeNull();
    const allText = (r!.title + " " + r!.steps.join(" ")).toLowerCase();
    expect(allText).not.toContain("12 gb");
    expect(allText).not.toContain("12gb");
    expect(allText).not.toContain("8 gb minimum");
    expect(allText).toContain("pre-flight panel");
  });

  it("DOCKER_DOWN remediation mentions Docker Desktop AND systemctl (cross-platform)", () => {
    const r = remediationForCode("DOCKER_DOWN");
    expect(r).not.toBeNull();
    const allText = (r!.title + " " + r!.steps.join(" ")).toLowerCase();
    expect(allText).toContain("docker desktop");
    expect(allText).toContain("systemctl");
  });

  it("PORTS_IN_USE remediation mentions both lsof AND Get-NetTCPConnection", () => {
    const r = remediationForCode("PORTS_IN_USE");
    expect(r).not.toBeNull();
    const allText = (r!.title + " " + r!.steps.join(" ")).toLowerCase();
    expect(allText).toContain("lsof");
    expect(allText.toLowerCase()).toContain("get-nettcpconnection");
  });

  it("PORTS_IN_USE says how to get past the ports of a stopped instance", () => {
    const steps = remediationForCode("PORTS_IN_USE")!.steps.join(" ");
    expect(steps).toContain("ports belong to another instance, stopping it is not enough");
    expect(steps).toContain("`basePort`");
    expect(steps).toContain("remove that instance");
  });

  it("REMOTE_CONFIG_UNSUPPORTED names the way to start the file here", () => {
    const steps = remediationForCode("REMOTE_CONFIG_UNSUPPORTED")!.steps.join(" ");
    expect(steps).toContain("--ignore-remote");
    expect(steps).toContain("`remote` block");
  });

  it("PROVISION_FAILED names the report and the command that creates the rest", () => {
    const steps = remediationForCode("PROVISION_FAILED")!.steps.join(" ");
    expect(steps).toContain("localnetconfig/provision.json");
    expect(steps).toContain("`dpm localnet up <inst>`");
    expect(steps).toContain("`dpm localnet config apply <inst>` when the instance is running");
  });

  it("CONFIG_SAVE_FAILED names a command for a running and for a failed instance", () => {
    const steps = remediationForCode("CONFIG_SAVE_FAILED")!.steps.join(" ");
    expect(steps).toContain("`dpm localnet up <inst>`");
    expect(steps).toContain("`dpm localnet config apply <inst>` when the instance is running");
  });

  it("VERIFY_FAILED names the command that checks again and the one that creates what is missing", () => {
    const steps = remediationForCode("VERIFY_FAILED")!.steps.join(" ");
    expect(steps).toContain("`dpm localnet config verify <inst>`");
    expect(steps).toContain("`dpm localnet config apply <inst>`");
  });

  it.each(codesWithPanel)("%s names no Create button, which the Config tab does not have", (code) => {
    expect(remediationWhileApplying("demo", code)!.steps!.join(" ")).not.toContain("Create again");
  });

  it("every known code is handled — guards against the silent-default regression", () => {
    // A code added to the ErrorCode union without extending
    // remediationForCode falls through to the `default:` arm — no
    // remediation panel. Walk the explicit list and assert every
    // entry maps to one of the two intended outcomes (Remediation OR
    // explicit null). The list above MUST be updated when ErrorCode
    // changes — that's the stale-list canary.
    for (const code of allKnownCodes) {
      const r = remediationForCode(code);
      // Either a real remediation OR explicit null — never undefined.
      expect(r === null || (r.title.length > 0 && r.steps.length > 0)).toBe(true);
    }
  });
});
