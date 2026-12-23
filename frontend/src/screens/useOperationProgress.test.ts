import { afterEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import {
  IDLE_OPERATION,
  applyOperationEvent,
  isInFlight,
  useOperationProgress,
} from "./useOperationProgress";
import type { OperationProgressEvent } from "../api";

describe("applyOperationEvent", () => {
  it("ignores events from other operations on the same instance stream", () => {
    const next = applyOperationEvent(IDLE_OPERATION, "snapshot", {
      operation: "up",
      kind: "step.started",
    });
    expect(next).toBe(IDLE_OPERATION);
  });

  it("labels the active step and reports a failure cause", () => {
    let s = applyOperationEvent(IDLE_OPERATION, "snapshot", {
      operation: "snapshot",
      kind: "step.started",
      step: "dump_database",
    });
    expect(s.label).toBe("Dumping Postgres");
    expect(isInFlight(s)).toBe(true);
    s = applyOperationEvent(s, "snapshot", {
      operation: "snapshot",
      kind: "step.failed",
      step: "dump_database",
      summary: "Dumping Postgres failed",
      cause: "dump database: pg_dumpall exit 1",
    });
    expect(s.failure).toBe("dump database: pg_dumpall exit 1");
    expect(isInFlight(s)).toBe(false);
  });

  it("labels the steps of an apply", () => {
    const labels = (["acquire_lock", "load_config", "plan", "provision", "verify"] as const).map(
      (step) => applyOperationEvent(IDLE_OPERATION, "apply", { operation: "apply", kind: "step.started", step }).label,
    );
    expect(labels).toEqual([
      "Acquiring instance lock",
      "Loading the LocalNet config",
      "Planning the LocalNet",
      "Provisioning parties, users, wallets and packages",
      "Verifying the instance against its LocalNet config",
    ]);
  });

  it("marks the operation done", () => {
    const s = applyOperationEvent(
      { ...IDLE_OPERATION, label: "Writing archive" },
      "snapshot",
      { operation: "snapshot", kind: "done" },
    );
    expect(s.done).toBe(true);
    expect(isInFlight(s)).toBe(false);
  });
});

class FakeEventSource {
  static last: FakeEventSource | null = null;
  url: string;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  closed = false;
  constructor(url: string) {
    this.url = url;
    FakeEventSource.last = this;
  }
  close() {
    this.closed = true;
  }
  emit(payload: OperationProgressEvent) {
    this.onmessage?.({ data: JSON.stringify(payload) } as MessageEvent);
  }
}

describe("useOperationProgress", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    FakeEventSource.last = null;
  });

  it("subscribes only while active and resets on the next activation", () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const { result, rerender } = renderHook(
      ({ active }) => useOperationProgress("pebble", "restore", active),
      { initialProps: { active: false } },
    );
    expect(FakeEventSource.last).toBeNull();

    rerender({ active: true });
    const es = FakeEventSource.last!;
    expect(es.url).toBe("/api/instances/pebble/events");
    act(() => {
      es.emit({ operation: "restore", kind: "step.started", step: "validate_archive" });
      es.emit({ operation: "restore", kind: "step.failed", step: "validate_archive", cause: "corrupt archive" });
    });
    expect(result.current.failure).toBe("corrupt archive");

    rerender({ active: false });
    expect(es.closed).toBe(true);
    expect(result.current.failure).toBe("corrupt archive");

    rerender({ active: true });
    expect(result.current).toEqual(IDLE_OPERATION);
  });

  it("stops claiming progress when the stream errors", () => {
    vi.stubGlobal("EventSource", FakeEventSource as unknown as typeof EventSource);
    const { result } = renderHook(() => useOperationProgress("pebble", "snapshot", true));
    const es = FakeEventSource.last!;
    act(() => {
      es.emit({ operation: "snapshot", kind: "step.started", step: "quiesce" });
    });
    expect(isInFlight(result.current)).toBe(true);
    act(() => es.onerror?.(new Event("error")));
    expect(isInFlight(result.current)).toBe(false);
  });
});
