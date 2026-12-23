import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { LocalNetConfigExportResponse, LocalNetConfigPlanResponse, LocalNetConfigStatusResponse } from "../api";
import { ConfirmHost } from "../components/ConfirmDialog";
import {
  CONFIG_PLAN,
  CONFIG_YAML,
  type FakeStream,
  accepted,
  configChanges,
  configStatus,
  exportedConfig,
  problem,
  stubApi,
  stubEvents,
} from "../test/localnetConfig";
import { ConfigChange, applyActionFor, applyCommand } from "./ConfigChange";
import type { ConfigCheck, ConfigDraft } from "./ConfigFields";

const EDITED = `${CONFIG_YAML}    parties: [bob]\n`;

function planned(change: Partial<LocalNetConfigPlanResponse> = {}): LocalNetConfigPlanResponse {
  return { schema_version: 2, valid: true, issues: [], plan: CONFIG_PLAN, changes: configChanges("provision"), ...change };
}

function stub(plan: LocalNetConfigPlanResponse = planned(), apply: () => Response = accepted) {
  const calls = stubApi((url) => {
    if (url === "/api/config/plan") return plan;
    if (url === "/api/config/builtins") return { schema_version: 2, builtins: [] };
    if (url.endsWith("/config/apply")) return apply();
    return {};
  });
  return {
    planRequests: () => calls.filter((c) => c.url === "/api/config/plan").map((c) => c.body),
    applied: () => calls.filter((c) => c.url === "/api/instances/lab/config/apply").map((c) => c.body),
    calls,
  };
}

function Tab({
  status = "running",
  file = exportedConfig(),
  applied = configStatus(),
  onChanged = () => {},
}: {
  status?: string;
  file?: LocalNetConfigExportResponse;
  applied?: LocalNetConfigStatusResponse | null;
  onChanged?: () => void;
}) {
  const [draft, setDraft] = useState<ConfigDraft | null>(null);
  return (
    <>
      <ConfigChange name="lab" status={status} file={file} applied={applied ?? undefined} draft={draft} onDraft={setDraft} onChanged={onChanged} />
      <ConfirmHost />
    </>
  );
}

const editor = () => screen.getByLabelText("LocalNet config YAML");
const edit = (yaml = EDITED) => fireEvent.change(editor(), { target: { value: yaml } });

const checked = (change: Partial<Extract<ConfigCheck, { kind: "ok" }>>): ConfigCheck => ({ kind: "ok", plan: CONFIG_PLAN, warnings: [], ...change });
const compared = (cls: Parameters<typeof configChanges>[0]) => checked({ changes: configChanges(cls) });

describe("applyActionFor", () => {
  it("picks the action that the changes and the instance need", () => {
    expect(applyActionFor("running", true, { kind: "idle" })).toBe("apply");
    expect(applyActionFor("running", true, compared("none"))).toBe("apply");
    expect(applyActionFor("running", true, compared("provision"))).toBe("apply");
    expect(applyActionFor("stopped", true, compared("provision"))).toBe("apply");
    expect(applyActionFor("running", true, compared("restart"))).toBe("restart");
    expect(applyActionFor("running", true, compared("recreate"))).toBe("recreate");
    expect(applyActionFor("partial", true, { kind: "idle" })).toBe("restart");
    expect(applyActionFor("failed", true, compared("provision"))).toBe("restart");
  });

  it("restarts a plain instance and one whose up did not finish", () => {
    expect(applyActionFor("running", false, compared("provision"))).toBe("restart");
    expect(applyActionFor("running", true, checked({}))).toBe("restart");
    expect(applyActionFor("running", false, compared("recreate"))).toBe("recreate");
  });

  it("starts over when the saved plan is lost", () => {
    const warnings = [{ path: "", line: 0, column: 0, severity: "warning" as const, code: "instance", message: "its saved plan is missing" }];
    expect(applyActionFor("running", true, checked({ warnings }))).toBe("recreate");
  });
});

describe("applyCommand", () => {
  it("names the command of each action", () => {
    expect(applyCommand("lab", "apply", null)).toBe("dpm localnet config apply lab");
    expect(applyCommand("lab", "apply", null, "funding")).toBe("dpm localnet config apply lab --phase funding");
    expect(applyCommand("lab", "apply", "./localnet.yaml")).toBe("dpm localnet config apply lab --file ./localnet.yaml");
    expect(applyCommand("lab", "restart", null)).toBe("dpm localnet up lab --apply-restart");
    expect(applyCommand("lab", "recreate", "./localnet.yaml")).toBe("dpm localnet up lab --file ./localnet.yaml --recreate");
  });
});

describe("ConfigChange", () => {
  let streams: FakeStream[];
  const stream = () => streams[streams.length - 1];
  beforeEach(() => {
    streams = stubEvents();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("lists what the edited file changes and applies it while the instance runs", async () => {
    const { planRequests, applied } = stub();
    const onChanged = vi.fn();
    const { rerender } = render(<Tab onChanged={onChanged} />);
    expect(editor()).toHaveValue(CONFIG_YAML);
    expect(screen.getByText("/Users/dev/lab/localnet.yaml")).toBeInTheDocument();
    edit();

    const changes = await screen.findByRole("list", { name: "Changes" });
    expect(changes).toHaveTextContent("validators.beta.parties.bob: adds party bob · while it runs");
    expect(planRequests()).toEqual([{ yaml: EDITED, instance: "lab" }]);
    expect(screen.queryByLabelText("What to apply")).toBeNull();
    expect(screen.getByText("dpm localnet config apply lab --file ./localnet.yaml")).toBeInTheDocument();
    expect(screen.getByText("Save the text above as ./localnet.yaml first.")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(applied()).toEqual([{ yaml: EDITED }]));
    await waitFor(() => expect(streams).toHaveLength(2));
    expect(streams[0].closed).toBe(true);
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();

    stream().emit({ kind: "step.started", step: "provision" }, { kind: "step.progress", step: "provision", detail: "parties: bob on beta" });
    expect(screen.getByText("Provision parties, users, wallets and packages…")).toBeInTheDocument();
    expect(screen.getByText("parties: bob on beta")).toBeInTheDocument();
    expect(onChanged).not.toHaveBeenCalled();

    stream().emit({ kind: "step.finished", step: "provision" }, { kind: "done", detail: "Applied the LocalNet config to lab and verified it" });
    expect(onChanged).toHaveBeenCalledTimes(1);
    rerender(<Tab onChanged={onChanged} file={exportedConfig("saved", EDITED)} />);
    expect(screen.getByText("Applied the LocalNet config to lab and verified it.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Discard changes" })).toBeNull();
  });

  it("starts relative paths from the folder of the instance's file", async () => {
    const plan = planned({ plan: { ...CONFIG_PLAN, packages: [{ ...CONFIG_PLAN.packages[0], path: "gate-assets" }] } });
    const { planRequests, applied } = stub(plan);
    render(<Tab />);
    edit();
    expect(await screen.findByDisplayValue("/Users/dev/lab")).toBeInTheDocument();
    await waitFor(() => expect(planRequests()).toContainEqual({ yaml: EDITED, instance: "lab", base_dir: "/Users/dev/lab" }));
    await screen.findByRole("list", { name: "Changes" });
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(applied()).toEqual([{ yaml: EDITED, base_dir: "/Users/dev/lab" }]));
  });

  it("asks for the folder of a file that comes from elsewhere", async () => {
    const plan = planned({ plan: { ...CONFIG_PLAN, packages: [{ ...CONFIG_PLAN.packages[0], path: "./gate-assets" }] } });
    const { planRequests, applied } = stub(plan);
    render(<Tab />);
    edit();
    expect(await screen.findByLabelText(/^Folder of the file/)).toHaveValue("/Users/dev/lab");

    const other = `${CONFIG_YAML}packages:\n  - project: ./gate-assets\n`;
    const drop = () => userEvent.upload(document.querySelector('input[type="file"]') as HTMLInputElement, new File([other], "other.yaml"));
    await drop();
    await waitFor(() => expect(planRequests()).toContainEqual({ yaml: other, instance: "lab" }));
    expect(await screen.findByText(/^\.\/gate-assets is a relative path/)).toBeInTheDocument();
    expect(screen.getByLabelText(/^Folder of the file/)).toHaveValue("");
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText(/^Folder of the file/), { target: { value: "/other" } });
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply" })).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(applied()).toEqual([{ yaml: other, base_dir: "/other" }]));

    await drop();
    expect(await screen.findByText(/^\.\/gate-assets is a relative path/)).toBeInTheDocument();
  });

  it("finds that folder in the applied plan when the file came from the Web UI", async () => {
    stub(planned({ plan: { ...CONFIG_PLAN, packages: [{ ...CONFIG_PLAN.packages[0], path: "gate-assets" }] } }));
    render(<Tab applied={configStatus({ source: undefined })} />);
    expect(screen.getByText("from the Web UI")).toBeInTheDocument();
    edit();
    expect(await screen.findByDisplayValue("/Users/dev/lab")).toBeInTheDocument();
  });

  it("says why an apply failed, what to do, and keeps the edited text", async () => {
    stub();
    render(<Tab />);
    edit();
    await screen.findByRole("list", { name: "Changes" });
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(streams).toHaveLength(2));
    stream().emit({ kind: "step.failed", step: "provision", summary: "Provisioning failed", cause: "users: user ops on beta: create", error_code: "PROVISION_FAILED" });

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("lab is up, but applying its LocalNet config failed: users: user ops on beta: create");
    expect(alert).toHaveTextContent("Then apply the file again. That creates only what is missing and keeps the ledger data.");
    expect(editor()).toHaveValue(EDITED);
    expect(screen.getByRole("button", { name: "Apply" })).toBeEnabled();
  });

  it("says that a refused file was not applied", async () => {
    stub();
    render(<Tab />);
    stream().emit(
      { kind: "step.started", step: "load_config" },
      { kind: "step.failed", step: "plan", summary: "Cannot apply", cause: "these changes need a new ledger" },
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Could not apply the LocalNet config to lab: these changes need a new ledger");
  });

  it.each([
    ["stopped", "Start lab to apply this file."],
    ["paused", "Resume lab to apply this file."],
  ])("does not apply in place while the instance is %s", async (status, advice) => {
    stub();
    render(<Tab status={status} />);
    expect(screen.getByRole("button", { name: "Apply again" })).toBeDisabled();
    edit();
    await screen.findByRole("list", { name: "Changes" });
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(screen.getByText(advice)).toBeInTheDocument();
  });

  it("restarts the instance only after the user confirms", async () => {
    const { applied } = stub(planned({ changes: configChanges("restart") }));
    render(<Tab />);
    edit();
    await userEvent.click(await screen.findByRole("button", { name: "Apply and restart" }));
    const dialog = screen.getByRole("dialog", { name: "Restart lab with this file?" });
    expect(dialog).toHaveTextContent("The ledger data is kept.");
    expect(dialog).toHaveTextContent("dpm localnet up lab --file ./localnet.yaml --apply-restart");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(applied()).toEqual([]);

    await userEvent.click(screen.getByRole("button", { name: "Apply and restart" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Apply and restart" }));
    await waitFor(() => expect(applied()).toEqual([{ yaml: EDITED, apply_restart: true }]));
  });

  it("says that the ledger is deleted and asks before it starts over", async () => {
    const { applied } = stub(planned({ changes: configChanges("recreate") }));
    render(<Tab />);
    edit();
    const button = await screen.findByRole("button", { name: "Delete data and start over" });
    expect(screen.queryByRole("button", { name: /recreate/i })).toBeNull();
    await userEvent.click(button);
    const dialog = screen.getByRole("dialog", { name: "Delete the ledger of lab?" });
    expect(dialog).toHaveTextContent("Deletes the containers and Docker volumes of lab, and with them the ledger: every party, contract, token and Amulet balance on it. This cannot be undone.");
    expect(dialog).toHaveTextContent("dpm localnet up lab --file ./localnet.yaml --recreate");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(applied()).toEqual([]);

    await userEvent.click(button);
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete data and start over" }));
    await waitFor(() => expect(applied()).toEqual([{ yaml: EDITED, recreate: true }]));
  });

  it("keeps the ledger when Enter lands on Cancel", async () => {
    const { applied } = stub(planned({ changes: configChanges("recreate") }));
    render(<Tab />);
    edit();
    (await screen.findByRole("button", { name: "Delete data and start over" })).focus();
    await userEvent.keyboard("{Enter}");
    expect(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" })).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(applied()).toEqual([]);
  });

  it("keeps the action and its command while the next text is compared", async () => {
    let plan = planned({ changes: configChanges("recreate") });
    stubApi((url) => (url === "/api/config/plan" ? plan : { schema_version: 2, builtins: [] }));
    render(<Tab />);
    edit();
    expect(screen.queryByText(/^dpm localnet/)).toBeNull();
    expect(screen.queryByText(/^Deletes everything on lab/)).toBeNull();
    expect(await screen.findByRole("button", { name: "Delete data and start over" })).toBeEnabled();

    const command = "dpm localnet up lab --file ./localnet.yaml --recreate";
    edit(`${EDITED}# more\n`);
    expect(screen.getByRole("button", { name: "Delete data and start over" })).toBeDisabled();
    expect(screen.getByText(command)).toBeInTheDocument();

    plan = { schema_version: 2, valid: false, issues: [{ path: "", line: 1, column: 1, severity: "error", code: "syntax", message: "not YAML" }] };
    edit("version: [\n");
    await screen.findByText(/not YAML/);
    expect(screen.getByRole("button", { name: "Delete data and start over" })).toBeDisabled();
    expect(screen.queryByText(/^dpm localnet/)).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
    expect(screen.getByText("dpm localnet config apply lab")).toBeInTheDocument();
  });

  it("runs one part of the saved copy again", async () => {
    const { applied, planRequests } = stub();
    render(<Tab />);
    expect(screen.getByText("dpm localnet config apply lab")).toBeInTheDocument();
    expect(screen.getByLabelText("What to apply").style.outline).toBe("");
    await userEvent.selectOptions(screen.getByLabelText("What to apply"), "funding");
    expect(screen.getByText("dpm localnet config apply lab --phase funding")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Apply again" }));
    await waitFor(() => expect(applied()).toEqual([{ phase: "funding" }]));
    expect(planRequests()).toEqual([]);
  });

  it("starts a partial instance again from its saved copy", async () => {
    const { applied } = stub();
    render(<Tab status="partial" />);
    expect(screen.queryByLabelText("What to apply")).toBeNull();
    expect(screen.getByText("dpm localnet up lab --apply-restart")).toBeInTheDocument();
    expect(screen.getByText("lab is partial, so this replaces its containers instead of changing it while it runs. The ledger data is kept.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Apply and restart" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Apply and restart" }));
    await waitFor(() => expect(applied()).toEqual([{ apply_restart: true }]));
  });

  it("compares the saved copy when the applied plan cannot be read", async () => {
    const path = "./gate-assets";
    const issues = [{ path: "remote", line: 2, column: 1, severity: "warning" as const, code: "remote", message: "the LocalNet runs on vps" }];
    const { applied, planRequests } = stub(planned({ changes: configChanges("none"), issues, plan: { ...CONFIG_PLAN, packages: [{ ...CONFIG_PLAN.packages[0], path }] } }));
    render(<Tab applied={null} />);
    expect(screen.getByRole("button", { name: "Apply again" })).toBeDisabled();
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled());
    expect(planRequests()).toEqual([{ yaml: CONFIG_YAML, instance: "lab" }]);
    expect(screen.queryByLabelText(/^Folder of the file/)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText("No changes against lab.")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Apply again" }));
    await waitFor(() => expect(applied()).toEqual([{}]));
  });

  it("moves a plain instance to the exported file with a restart", async () => {
    const { applied, planRequests } = stub(planned({ changes: configChanges("none", "inferred") }));
    render(<Tab file={exportedConfig("inferred")} applied={null} />);
    expect(await screen.findByText("No changes against lab.")).toBeInTheDocument();
    expect(planRequests()).toEqual([{ yaml: CONFIG_YAML, instance: "lab" }]);
    expect(screen.queryByLabelText("What to apply")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Apply and restart" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Apply and restart" }));
    await waitFor(() => expect(applied()).toEqual([{ yaml: CONFIG_YAML, apply_restart: true }]));
  });

  it("does not apply a file that has problems or a remote block", async () => {
    const issue = { path: "remote.host", line: 3, column: 3, severity: "warning" as const, code: "remote", message: "up runs here only" };
    stub(planned({ issues: [issue] }));
    const { unmount } = render(<Tab />);
    edit();
    expect(await screen.findByRole("alert")).toHaveTextContent("The remote block of the file (line 3) names another host, but lab runs on this machine.");
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    unmount();

    stub(planned({ valid: false, plan: undefined, changes: undefined, issues: [{ ...issue, severity: "error", code: "x", message: "no such validator" }] }));
    render(<Tab />);
    edit();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Fix the file before applying it");
    expect(alert).toHaveTextContent("line 3:3 error: remote.host: no such validator");
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
  });

  it("shows the job that still runs after a reload, and cancels it", async () => {
    const { calls } = stub();
    render(<Tab />);
    expect(streams.map((s) => s.url)).toEqual([expect.stringMatching(/^\/api\/instances\/lab\/events/)]);
    stream().emit(
      { kind: "step.started", step: "acquire_lock" },
      { kind: "step.finished", step: "acquire_lock" },
      { kind: "step.started", step: "load_config" },
      { kind: "step.finished", step: "load_config" },
      { kind: "warn", message: "the source of package gate-assets is gone" },
      { kind: "step.started", step: "verify" },
    );
    expect(screen.getByText("Verify the instance against its LocalNet config…")).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "Warnings" })).toHaveTextContent("the source of package gate-assets is gone");
    expect(screen.getByRole("button", { name: "Apply again" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(calls).toContainEqual({ url: "/api/instances/lab/up", method: "DELETE" });
    stream().emit({ kind: "cancelled", reason: "user", operation: "up" });
    expect(screen.getByRole("alert")).toHaveTextContent("Applying the LocalNet config to lab was cancelled. Apply it again to finish.");
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
  });

  const output = Array.from({ length: 120 }, (_, i) => ({ kind: "output", stream: "stdout", text: `Container ${i} Started`, operation: "up" }));

  it("shows a long restart whose first events are gone from the replay", () => {
    stub();
    const onChanged = vi.fn();
    render(<Tab onChanged={onChanged} />);
    stream().emit(...output);
    expect(screen.getByText("Applying the LocalNet config…")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply again" })).toBeDisabled();

    stream().emit({ kind: "step.finished", step: "wait_healthy", operation: "up" }, { kind: "step.started", step: "verify", operation: "up" });
    expect(screen.getByText("Verify the instance against its LocalNet config…")).toBeInTheDocument();
    stream().emit({ kind: "step.failed", step: "verify", cause: "2 of 9 checks failed", error_code: "VERIFY_FAILED", operation: "up" });
    expect(screen.getByRole("alert")).toHaveTextContent("lab is up, but it did not pass the check against its LocalNet config: 2 of 9 checks failed");
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("says what a restart did, also when the instance is stopped later", () => {
    stub();
    const { rerender } = render(<Tab />);
    stream().emit({ kind: "step.started", step: "load_config", operation: "up" }, { kind: "done", operation: "up" });
    expect(screen.getByRole("status")).toHaveTextContent("Applied the LocalNet config and started lab.");
    rerender(<Tab status="stopped" />);
    expect(screen.getByRole("status")).toHaveTextContent("Applied the LocalNet config and started lab.");
  });

  it("says why a long restart failed before it reached the LocalNet config", () => {
    stub();
    render(<Tab status="failed" />);
    stream().emit(
      ...output,
      { kind: "step.started", step: "wait_healthy", operation: "up" },
      { kind: "step.failed", step: "wait_healthy", cause: "canton is restarting", error_code: "CANTON_OOM", operation: "up" },
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Could not apply the LocalNet config to lab: canton is restarting");
    expect(screen.getByRole("alert")).toHaveTextContent("Canton was OOM-killed by the kernel");
  });

  it("does not take a cancelled snapshot for a cancelled apply", () => {
    stub();
    render(<Tab />);
    stream().emit({ kind: "step.started", step: "dump_database", operation: "snapshot" }, { kind: "cancelled", reason: "user", operation: "up" });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
  });

  it("asks for the new state once the containers are replaced", () => {
    stub();
    const onChanged = vi.fn();
    render(<Tab onChanged={onChanged} />);
    stream().emit({ kind: "step.started", step: "load_config", operation: "up" }, { kind: "step.started", step: "persist_state", operation: "up" });
    expect(onChanged).not.toHaveBeenCalled();
    stream().emit({ kind: "step.finished", step: "persist_state", operation: "up" });
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("does not show a bring-up without a LocalNet config or another operation as an apply", () => {
    stub();
    const onChanged = vi.fn();
    render(<Tab file={exportedConfig("inferred")} applied={null} onChanged={onChanged} />);
    stream().emit(
      { kind: "step.started", step: "resolve_version", operation: "up" },
      { kind: "step.failed", step: "pull_images", cause: "pull access denied", operation: "up" },
      { kind: "step.started", step: "load_config", operation: "snapshot" },
    );
    expect(screen.queryByText(/pull access denied/)).toBeNull();
    expect(onChanged).not.toHaveBeenCalled();
  });

  it("shows why the server refused the file until the text changes", async () => {
    stub(planned(), () => problem(409, "INSTANCE_BUSY", "instance lab is busy", ["retry once the in-flight operation finishes"]));
    render(<Tab />);
    await userEvent.click(screen.getByRole("button", { name: "Apply again" }));
    expect(await screen.findByText("instance lab is busy: retry once the in-flight operation finishes")).toBeInTheDocument();
    expect(streams).toHaveLength(1);
    edit();
    expect(screen.queryByText(/instance lab is busy/)).toBeNull();
  });

  it.each([
    [problem(409, "INSTANCE_CREATING", "instance lab has another operation running", ["wait or cancel"]), "instance lab has another operation running. Try again once the operation on lab is done."],
    [problem(500, "INTERNAL", "apply the LocalNet config"), "The request failed on the server (apply the LocalNet config). The output of `dpm localnet ui` says why."],
  ])("says what to do after a refusal without advice of its own", async (answer, message) => {
    stub(planned(), () => answer);
    render(<Tab />);
    await userEvent.click(screen.getByRole("button", { name: "Apply again" }));
    expect(await screen.findByText(message)).toBeInTheDocument();
  });

  it("moves the focus from the button to the run and its outcome", async () => {
    stub();
    render(<Tab />);
    screen.getByRole("button", { name: "Apply again" }).focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(streams).toHaveLength(2));
    const run = screen.getByText("Applying the LocalNet config…").closest('[tabindex="-1"]');
    expect(run).toHaveFocus();

    screen.getByRole("button", { name: "Cancel" }).focus();
    await userEvent.keyboard("{Enter}");
    stream().emit({ kind: "cancelled", reason: "user" });
    expect(screen.getByRole("alert")).toHaveTextContent("Applying the LocalNet config to lab was cancelled.");
    expect(run).toHaveFocus();
  });

  it("leaves the focus where the user put it during the request", async () => {
    let answer = (_: Response) => {};
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((resolve) => (answer = resolve))));
    render(<Tab />);
    await userEvent.click(screen.getByRole("button", { name: "Apply again" }));
    editor().focus();
    answer(accepted());
    expect(await screen.findByText("Applying the LocalNet config…")).toBeInTheDocument();
    expect(editor()).toHaveFocus();
  });

  it("names a dropped file that has the text of the saved copy", async () => {
    stub();
    render(<Tab />);
    expect(screen.getByText("it replaces the text below")).toBeInTheDocument();
    await userEvent.upload(document.querySelector('input[type="file"]') as HTMLInputElement, new File([CONFIG_YAML], "lab.yaml"));
    expect(await screen.findByText("lab.yaml")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
    expect(screen.getByText("dpm localnet config apply lab")).toBeInTheDocument();
  });

  it("goes back to the saved copy", async () => {
    stub();
    render(<Tab />);
    edit();
    await userEvent.click(screen.getByRole("button", { name: "Discard changes" }));
    expect(editor()).toHaveValue(CONFIG_YAML);
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
  });

  it("downloads the text as it is shown", async () => {
    stub();
    const blobs: Blob[] = [];
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: (b: Blob) => `blob:${blobs.push(b)}`, revokeObjectURL: vi.fn() }));
    const names: string[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      names.push(this.download);
    });
    render(<Tab />);
    await userEvent.click(screen.getByRole("button", { name: "Download" }));
    edit();
    await userEvent.click(screen.getByRole("button", { name: "Download" }));
    expect(names).toEqual(["localnet.yaml", "localnet.yaml"]);
    expect(blobs.map((b) => b.size)).toEqual([CONFIG_YAML.length, EDITED.length]);
  });
});
