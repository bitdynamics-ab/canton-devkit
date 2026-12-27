import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ConfirmHost } from "../components/ConfirmDialog";
import { CreatingPanel } from "./CreatingPanel";

class SilentEventSource {
  addEventListener() {}
  removeEventListener() {}
  close() {}
}

async function renderStalled(refusal: { status: number; code: string }) {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.stubGlobal("EventSource", SilentEventSource);
  const deletes: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      if (init?.method !== "DELETE") return Promise.resolve(new Response("{}", { status: 200 }));
      deletes.push(url);
      return Promise.resolve(
        url.endsWith("?force=true")
          ? new Response(null, { status: 204 })
          : new Response(JSON.stringify({ code: refusal.code, error: "demo was not removed" }), {
              status: refusal.status,
            }),
      );
    }),
  );
  render(
    <>
      <CreatingPanel name="demo" onRefresh={() => {}} />
      <ConfirmHost />
    </>,
  );
  await act(() => vi.advanceTimersByTimeAsync(6000));
  fireEvent.click(await screen.findByRole("button", { name: /^Remove instance$/ }));
  return deletes;
}

describe("CreatingPanel — remove a stalled instance", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it.each([
    { status: 409, code: "INSTANCE_RUNNING" },
    { status: 503, code: "DOCKER_PROBE_FAILED" },
  ])("asks before forcing after $code", async (refusal) => {
    const deletes = await renderStalled(refusal);
    const dialog = await screen.findByRole("dialog");
    expect(deletes).toEqual(["/api/instances/demo"]);
    fireEvent.click(within(dialog).getByRole("button", { name: /^stop and remove$/i }));
    await waitFor(() =>
      expect(deletes).toEqual(["/api/instances/demo", "/api/instances/demo?force=true"]),
    );
  });

  it("keeps the instance when the user cancels", async () => {
    const deletes = await renderStalled({ status: 409, code: "INSTANCE_RUNNING" });
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: /cancel/i }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(deletes).toEqual(["/api/instances/demo"]);
  });
});
