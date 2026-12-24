import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConfirmHost } from "../components/ConfirmDialog";
import { BackupRestore as Card } from "./BackupRestore";

function BackupRestore({ instanceName }: { instanceName: string }) {
  return (
    <>
      <Card instanceName={instanceName} />
      <ConfirmHost />
    </>
  );
}

const confirmRestore = () =>
  userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete and restore" }));

// BackupRestore — UI parity for `localnet snapshot` /
// `localnet restore`. These tests pin three contracts:
//
//   1. Download dispatches a POST form (not a GET nav), so the
//      browser keeps the SPA mounted and surfaces the file via the
//      downloads bar.
//   2. Restore upload posts multipart with the expected field names
//      (`file`, `name`, optionally `force`) — the field names are a
//      wire contract the Go handler reads back, so a frontend rename
//      would break parity silently.
//   3. The success/error/uploading states render the announced ARIA
//      roles so screen readers + tests can target them.

describe("BackupRestore card", () => {
  beforeEach(() => {
    // Clean up any iframes left over from previous tests so we get
    // a deterministic "first call creates the iframe" assertion.
    document
      .querySelectorAll('iframe[name="_dpm_dl"]')
      .forEach((n) => n.remove());
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders the download button labeled for the current instance", () => {
    render(<BackupRestore instanceName="pebble" />);
    expect(
      screen.getByRole("button", { name: /download snapshot/i }),
    ).toBeTruthy();
    // The "mirrors CLI" hint surfaces the exact CLI command so the
    // user can see the equivalence without leaving the page.
    expect(
      screen.getByText(
        /dpm localnet snapshot --name pebble --to \.\/pebble\.tgz/,
      ),
    ).toBeTruthy();
  });

  it("dispatches a POST form to /api/instances/:name/snapshot on download", async () => {
    // Spy HTMLFormElement.prototype.submit because jsdom doesn't
    // actually navigate; we just want to assert the form is built
    // correctly. Spying on the prototype lets us read the
    // dispatching form's action/method right before submit.
    const submitSpy = vi
      .spyOn(HTMLFormElement.prototype, "submit")
      .mockImplementation(function (this: HTMLFormElement) {
        // capture for assertion outside the spy
        (window as any).__lastForm = {
          method: this.method,
          action: this.action,
          target: this.target,
        };
      });

    render(<BackupRestore instanceName="pebble" />);
    await userEvent.click(
      screen.getByRole("button", { name: /download snapshot/i }),
    );
    expect(submitSpy).toHaveBeenCalled();
    const f = (window as any).__lastForm;
    expect(f.method.toLowerCase()).toBe("post");
    expect(f.action).toMatch(/\/api\/instances\/pebble\/snapshot$/);
    // Target a hidden iframe so the SPA stays mounted; if a future
    // refactor drops this, the page would navigate away on download.
    expect(f.target).toBe("_dpm_dl");
    // Iframe must exist after the first download so subsequent
    // downloads reuse it (no leaks).
    expect(document.querySelector('iframe[name="_dpm_dl"]')).not.toBeNull();
  });

  it("surfaces a download-failure banner when the server returns an error instead of a file", async () => {
    // The hidden-iframe download must not swallow server errors
    // (instance gone, docker failure, 5xx): the iframe navigates to the
    // JSON error body and fires `load`; the card must show an alert.
    vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(
      function (this: HTMLFormElement) {
        const frame = document.querySelector(
          'iframe[name="_dpm_dl"]',
        ) as HTMLIFrameElement;
        frame.dispatchEvent(new Event("load"));
      },
    );
    render(<BackupRestore instanceName="ghost" />);
    await userEvent.click(
      screen.getByRole("button", { name: /download snapshot/i }),
    );
    await waitFor(() => {
      const alert = screen.getByRole("alert");
      expect(alert.textContent).toMatch(/download failed/i);
    });
  });

  it("shows the server's live snapshot step and keeps the button busy until done", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(() => {});
    const sources: { onmessage: ((ev: MessageEvent) => void) | null; close: () => void }[] = [];
    vi.stubGlobal(
      "EventSource",
      class {
        onmessage: ((ev: MessageEvent) => void) | null = null;
        onerror: ((ev: Event) => void) | null = null;
        constructor() {
          sources.push(this);
        }
        close() {}
      } as unknown as typeof EventSource,
    );
    const emit = (payload: object) =>
      act(() => {
        sources[sources.length - 1].onmessage?.({ data: JSON.stringify(payload) } as MessageEvent);
      });
    try {
      render(<BackupRestore instanceName="pebble" />);
      await userEvent.click(screen.getByRole("button", { name: /download snapshot/i }));
      emit({ operation: "snapshot", kind: "step.started", step: "dump_database" });
      expect(screen.getByRole("button", { name: /dumping postgres…/i })).toBeTruthy();

      await act(async () => {
        vi.advanceTimersByTime(2000);
      });
      expect(screen.getByRole("button", { name: /dumping postgres…/i })).toBeTruthy();

      emit({ operation: "snapshot", kind: "done" });
      await waitFor(() => {
        expect(screen.getByRole("button", { name: /download snapshot/i })).toBeTruthy();
      });
    } finally {
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  });

  it("shows the server's failure cause instead of the generic restore error", async () => {
    const sources: { onmessage: ((ev: MessageEvent) => void) | null }[] = [];
    vi.stubGlobal(
      "EventSource",
      class {
        onmessage: ((ev: MessageEvent) => void) | null = null;
        onerror: ((ev: Event) => void) | null = null;
        constructor() {
          sources.push(this);
        }
        close() {}
      } as unknown as typeof EventSource,
    );
    let xhr: XMLHttpRequest | null = null;
    vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(function (this: XMLHttpRequest) {
      xhr = this;
    });
    try {
      render(<BackupRestore instanceName="pebble" />);
      const input = document.querySelector('input[type="file"]') as HTMLInputElement;
      await userEvent.upload(input, new File([new Uint8Array([0])], "snap.tgz"));
      await confirmRestore();
      act(() => {
        sources[sources.length - 1].onmessage?.({
          data: JSON.stringify({
            operation: "restore",
            kind: "step.failed",
            step: "validate_archive",
            cause: 'instance "pebble" is running — run `localnet down pebble` first',
          }),
        } as MessageEvent);
      });
      act(() => {
        Object.defineProperty(xhr!, "status", { value: 400 });
        Object.defineProperty(xhr!, "responseText", {
          value: JSON.stringify({ code: "INVALID_REQUEST", error: "restore failed" }),
        });
        xhr!.dispatchEvent(new ProgressEvent("load"));
      });
      await waitFor(() => {
        expect(screen.getByRole("alert").textContent).toMatch(/is running — run `localnet down pebble` first/);
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("posts multipart with file + name fields when restoring (no --force by default)", async () => {
    const fd: FormData[] = [];
    const sendSpy = vi
      .spyOn(XMLHttpRequest.prototype, "send")
      .mockImplementation(function (this: XMLHttpRequest, body) {
        fd.push(body as FormData);
        // Simulate a 200 response with a JSON body so the
        // promise resolves and the "success" state renders.
        Object.defineProperty(this, "status", { value: 200 });
        Object.defineProperty(this, "responseText", {
          value: JSON.stringify({ name: "pebble", restored: true }),
        });
        this.dispatchEvent(new ProgressEvent("load"));
      });

    render(<BackupRestore instanceName="pebble" />);
    const file = new File(
      [new Uint8Array([0x1f, 0x8b, 0x08])], // gzip magic bytes
      "pebble.tgz",
      { type: "application/gzip" },
    );
    const dropZone = screen.getByLabelText(/drop snapshot file/i);
    // Trigger via the hidden file input (drop event is fiddly under
    // jsdom — click+input is the documented testing-library path
    // for file uploads).
    const input = dropZone.parentElement?.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await userEvent.upload(input, file);
    await confirmRestore();

    expect(sendSpy).toHaveBeenCalledTimes(1);
    const captured = fd[0];
    expect(captured.get("name")).toBe("pebble");
    expect(captured.get("file")).toBeInstanceOf(File);
    // Without the user checking --force, the field must be
    // absent so the server takes its safe default.
    expect(captured.get("force")).toBeNull();

    // Success state surfaces the announced status role.
    await waitFor(() => {
      expect(screen.getByRole("status")).toBeTruthy();
    });
  });

  it("includes force=true when the --force checkbox is checked", async () => {
    const fd: FormData[] = [];
    vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(
      function (this: XMLHttpRequest, body) {
        fd.push(body as FormData);
        Object.defineProperty(this, "status", { value: 200 });
        Object.defineProperty(this, "responseText", {
          value: JSON.stringify({ name: "pebble", restored: true }),
        });
        this.dispatchEvent(new ProgressEvent("load"));
      },
    );

    render(<BackupRestore instanceName="pebble" />);
    await userEvent.click(
      screen.getByLabelText(/force restore on version or topology mismatch/i),
    );
    const file = new File([new Uint8Array([0x1f, 0x8b])], "p.tgz");
    const input = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await userEvent.upload(input, file);
    await confirmRestore();
    expect(fd[0].get("force")).toBe("true");
  });

  it("surfaces a 4xx error via role=alert with the server message", async () => {
    vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(
      function (this: XMLHttpRequest) {
        Object.defineProperty(this, "status", { value: 400 });
        Object.defineProperty(this, "responseText", {
          value: JSON.stringify({
            code: "INVALID_REQUEST",
            error: "invalid instance name",
          }),
        });
        this.dispatchEvent(new ProgressEvent("load"));
      },
    );

    render(<BackupRestore instanceName="pebble" />);
    const file = new File([new Uint8Array([0])], "bogus.tgz");
    const input = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await userEvent.upload(input, file);
    await confirmRestore();
    await waitFor(() => {
      const alert = screen.getByRole("alert");
      expect(alert.textContent).toMatch(/invalid instance name/i);
    });
  });

  it.each([
    ["restored", /Bring it up via dpm localnet up --name pebble\. It now has the LocalNet config of the snapshot\.$/],
    ["removed", /The snapshot has no LocalNet config, so the instance no longer has one\.$/],
    [undefined, /Bring it up via dpm localnet up --name pebble\.$/],
  ])("says what the restore did with the LocalNet config: %s", async (config, says) => {
    vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(function (this: XMLHttpRequest) {
      Object.defineProperty(this, "status", { value: 200 });
      Object.defineProperty(this, "responseText", {
        value: JSON.stringify({ name: "pebble", restored: true, config }),
      });
      this.dispatchEvent(new ProgressEvent("load"));
    });
    render(<BackupRestore instanceName="pebble" />);
    const input = document.querySelector('input[type="file"]') as HTMLInputElement;
    await userEvent.upload(input, new File([new Uint8Array([0])], "snap.tgz"));
    await confirmRestore();
    await waitFor(() => expect(screen.getByRole("status").textContent).toMatch(says));
  });

  it("restores nothing until the user agrees that the databases and the config are replaced", async () => {
    const send = vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(() => {});
    render(<BackupRestore instanceName="pebble" />);
    const input = document.querySelector('input[type="file"]') as HTMLInputElement;
    await userEvent.upload(input, new File([new Uint8Array([0x1f])], "snap.tgz"));

    const dialog = screen.getByRole("dialog");
    expect(dialog.textContent).toMatch(/Deletes every database of pebble, also the ones the snapshot does not have/);
    expect(dialog.textContent).toMatch(/pebble then has the LocalNet config of the snapshot, or none if the snapshot has none/);
    expect(dialog.textContent).toMatch(/This cannot be undone/);
    expect(dialog.textContent).toMatch(/dpm localnet restore --name pebble --from snap\.tgz/);
    expect(send).not.toHaveBeenCalled();
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(send).not.toHaveBeenCalled();
    expect(screen.queryByRole("status")).toBeNull();
    expect(input.value).toBe("");

    await userEvent.upload(input, new File([new Uint8Array([0x1f])], "snap.tgz"));
    await confirmRestore();
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("resyncs target name when the parent switches instances", async () => {
    // useState only honors its initial value on first mount, so
    // switching instances must update the input explicitly.
    const { rerender } = render(<BackupRestore instanceName="dev" />);
    const input = screen.getByLabelText(
      /restore target instance name/i,
    ) as HTMLInputElement;
    expect(input.value).toBe("dev");

    rerender(<BackupRestore instanceName="pebble" />);
    expect(input.value).toBe("pebble");
  });

  it("lets the user override the target instance name before restoring", async () => {
    const fd: FormData[] = [];
    vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(
      function (this: XMLHttpRequest, body) {
        fd.push(body as FormData);
        Object.defineProperty(this, "status", { value: 200 });
        Object.defineProperty(this, "responseText", {
          value: JSON.stringify({ name: "pebble-clone", restored: true }),
        });
        this.dispatchEvent(new ProgressEvent("load"));
      },
    );

    render(<BackupRestore instanceName="pebble" />);
    const nameInput = screen.getByLabelText(/restore target instance name/i);
    await userEvent.clear(nameInput);
    await userEvent.type(nameInput, "pebble-clone");
    const file = new File([new Uint8Array([0])], "x.tgz");
    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    await userEvent.upload(fileInput, file);
    await confirmRestore();
    expect(fd[0].get("name")).toBe("pebble-clone");
  });
});
