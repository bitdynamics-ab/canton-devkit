import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { CheckReport } from "../api";
import {
  CONFIG_PLAN,
  CONFIG_YAML,
  type FakeStream,
  accepted,
  configChanges,
  configStatus,
  declaredResult,
  exportedConfig,
  problem,
  stubApi,
  stubEvents,
  verifyReport,
} from "../test/localnetConfig";
import type { ConfigDraft } from "./ConfigFields";
import { ConfigPanel } from "./ConfigPanel";

const UNVETTED = "1 of 30 packages are not vetted on settlement";

const FRESH = verifyReport([
  declaredResult("declared.connection.alpha.settlement", "pass", "connected to settlement"),
  declaredResult("declared.party.alpha.issuer", "pass", "issuer::1220 on global, settlement"),
  declaredResult("declared.vetting.gate-assets.alpha.settlement", "fail", UNVETTED),
]);

function answers({
  file = exportedConfig() as unknown,
  status = configStatus() as unknown,
  verify = FRESH as CheckReport | Response,
} = {}) {
  return (url: string) => {
    if (url.endsWith("/config/export")) return file;
    if (url.endsWith("/config")) return status;
    if (url.includes("/config/verify")) return verify;
    if (url.endsWith("/config/apply")) return accepted();
    if (url === "/api/config/plan") return { schema_version: 2, valid: true, issues: [], plan: CONFIG_PLAN, changes: configChanges("none", "inferred") };
    return { schema_version: 2, builtins: [] };
  };
}

function Panel({ status = "running", onChanged = () => {} }: { status?: string; onChanged?: () => void }) {
  const [draft, setDraft] = useState<ConfigDraft | null>(null);
  return <ConfigPanel name="lab" status={status} draft={draft} onDraft={setDraft} onChanged={onChanged} />;
}

const mark = (id: string, label: string) => within(screen.getByTestId(id)).getByRole("img", { name: label });

describe("ConfigPanel", () => {
  let streams: FakeStream[];
  beforeEach(() => {
    streams = stubEvents();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("shows the file, the plan and the last verify without running the checks", async () => {
    const last = verifyReport([declaredResult("declared.connection.alpha.settlement", "pass", "connected to settlement")]);
    const calls = stubApi(answers({ status: configStatus({ last_verify: last }) }));
    render(<Panel />);

    expect(await screen.findByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML);
    expect(screen.getByText("/Users/dev/lab/localnet.yaml")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Applied to lab" })).toBeInTheDocument();
    const verify = screen.getByRole("region", { name: "Verify against the LocalNet config" });
    expect(verify).toHaveTextContent(`1 passed · last run ${new Date("2026-12-06T10:00:00Z").toLocaleString()}`);
    expect(mark("connection-alpha-settlement", "met")).toBeInTheDocument();
    expect(mark("connection-beta-settlement", "not declared")).toBeInTheDocument();
    expect(mark("vetting-gate-assets-alpha-global", "declared, not verified")).toBeInTheDocument();
    expect(screen.queryByTestId("vetting-gate-assets-beta-settlement")).toBeNull();
    expect(screen.getByRole("row", { name: /issuer-app alpha issuer CanReadAs/ })).toBeInTheDocument();
    expect(screen.getByRole("row", { name: /alpha 21501 21502 21575 auto/ })).toBeInTheDocument();
    expect(calls.map((c) => c.url)).toEqual(["/api/instances/lab/config/export", "/api/instances/lab/config"]);
  });

  it("verifies again and marks each declared cell with the result", async () => {
    const calls = stubApi(answers());
    render(<Panel />);
    expect(await screen.findByText("Not run yet")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Verify" }));
    expect(await screen.findByText(UNVETTED)).toBeInTheDocument();
    expect(mark("vetting-gate-assets-alpha-settlement", "not met")).toBeInTheDocument();
    expect(mark("connection-alpha-settlement", "met")).toBeInTheDocument();
    expect(screen.getByText("dpm localnet config verify lab")).toBeInTheDocument();

    await userEvent.click(screen.getByLabelText("Fail on vetting the file does not declare"));
    await userEvent.click(screen.getByLabelText("Fail when a party holds less than its declared amulets"));
    expect(screen.getByText("dpm localnet config verify --strict-balances --strict-vetting lab")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Verify again" }));
    const verifies = () => calls.filter((c) => c.url === "/api/instances/lab/config/verify").map((c) => c.body);
    await waitFor(() => expect(verifies()).toEqual([{}, { strict_balances: true, strict_vetting: true }]));
  });

  it("downloads the verify report as JUnit XML with the same strictness", async () => {
    const calls = stubApi(answers({ verify: new Response("<testsuites/>") }));
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: () => "blob:verify", revokeObjectURL: vi.fn() }));
    const names: string[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      names.push(this.download);
    });
    render(<Panel />);
    await userEvent.click(await screen.findByLabelText("Fail on vetting the file does not declare"));
    await userEvent.click(screen.getByRole("button", { name: "JUnit" }));
    await waitFor(() => expect(names).toEqual(["lab-config-verify.xml"]));
    expect(calls).toContainEqual({ url: "/api/instances/lab/config/verify?format=junit", method: "POST", body: { strict_vetting: true } });
  });

  it("lists the rights on parties and tells an empty field from a skipped check", async () => {
    const plan = {
      ...CONFIG_PLAN,
      parties: [{ node: "beta", hint: "holder", synchronizers: ["global"] }],
      users: [
        { node: "alpha", id: "ops", rights: ["CanReadAs"], parties: [{ hint: "issuer", rights: ["CanActAs", "CanReadAs"] }] },
        { node: "beta", id: "viewer", rights: [], parties: [{ hint: "holder", rights: ["CanActAs"] }] },
        { node: "beta", id: "guest", rights: [], parties: [] },
      ],
    };
    const last = verifyReport([declaredResult("declared.party.beta.holder", "skip", "beta is not reachable")]);
    stubApi(answers({ status: configStatus({ plan, last_verify: last }) }));
    render(<Panel />);
    expect(await screen.findByRole("row", { name: /ops alpha none CanReadAs, issuer: CanActAs, CanReadAs/ })).toBeInTheDocument();
    expect(screen.getByRole("row", { name: /viewer beta none holder: CanActAs/ })).toBeInTheDocument();
    expect(screen.getByRole("row", { name: /guest beta none none/ })).toBeInTheDocument();
    const holder = screen.getByRole("row", { name: /holder beta global skipped none/ });
    expect(within(holder).getByRole("img", { name: "skipped" })).toHaveTextContent("–");
    expect(screen.getAllByText(/– skipped/)).toHaveLength(1);
  });

  it("marks a vetting that the file does not declare only when verify warns", async () => {
    const id = "declared.vetting.gate-assets.beta.global";
    const plan = { ...CONFIG_PLAN, vetting: CONFIG_PLAN.vetting.filter((c) => c.node !== "beta") };
    const verified = (status: "pass" | "warn", message: string) =>
      stubApi(answers({ status: configStatus({ plan, last_verify: verifyReport([declaredResult(id, status, message)]) }) }));

    verified("pass", "not vetted on global, as declared");
    const { unmount } = render(<Panel />);
    await screen.findByTestId("vetting-gate-assets-beta-global");
    expect(mark("vetting-gate-assets-beta-global", "not declared")).toHaveAttribute("title", "not vetted on global, as declared");
    unmount();

    verified("warn", "vetted on global, which the file does not declare");
    render(<Panel />);
    await screen.findByTestId("vetting-gate-assets-beta-global");
    expect(mark("vetting-gate-assets-beta-global", "warning")).toBeInTheDocument();
  });

  it.each([
    ["stopped", "Start lab to verify it."],
    ["paused", "Resume lab to verify it."],
  ])("does not verify a %s instance", async (status, advice) => {
    stubApi(answers({ status: configStatus({ status, last_verify: FRESH }) }));
    render(<Panel status={status} />);
    expect(await screen.findByText(advice)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Verify again" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "JUnit" })).toBeDisabled();
    expect(mark("vetting-gate-assets-alpha-settlement", "not met")).toBeInTheDocument();
  });

  it("offers a plain instance the exported file as a start", async () => {
    const calls = stubApi(answers({ file: exportedConfig("inferred") }));
    render(<Panel />);
    expect(await screen.findByText(/lab was not created from a LocalNet config\. The file below describes it as it runs\./)).toBeInTheDocument();
    expect(screen.getByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML);
    expect(screen.getByRole("button", { name: "Download" })).toBeEnabled();
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply and restart" })).toBeEnabled());
    expect(screen.queryByText("Applied to lab")).toBeNull();
    expect(calls.map((c) => c.url)).not.toContain("/api/instances/lab/config");
  });

  it("says that an instance on an unsupported Splice version has no file", async () => {
    const reason = "lab: no LocalNet config can describe the instance: spliceVersion: 0.8.4 cannot be used with LocalNet config files";
    const calls = stubApi(answers({ file: problem(409, "INSTANCE_EXISTS", reason) }));
    render(<Panel />);
    expect(await screen.findByText(/lab was not created from a LocalNet config, and it cannot get one\. To use one, create a new instance/)).toBeInTheDocument();
    expect(screen.getByText(reason)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText(/applied plan/)).toBeNull();
    expect(calls.map((c) => c.url)).toEqual(["/api/instances/lab/config/export"]);
  });

  it("shows the file and starts over when the applied plan is lost", async () => {
    const lost = "the plan is not compared with instance lab: instance lab was created from a LocalNet config, but its saved plan is missing";
    const calls = stubApi((url) => {
      if (url !== "/api/config/plan") return answers({ status: problem(500, "INTERNAL", "read the LocalNet config") })(url);
      const issues = [{ path: "", line: 0, column: 0, severity: "warning", code: "instance", message: lost }];
      return { schema_version: 2, valid: true, issues, plan: CONFIG_PLAN };
    });
    render(<Panel />);
    expect(await screen.findByText("The applied plan could not be read. The output of `dpm localnet ui` says why.")).toBeInTheDocument();
    expect(screen.getByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML);
    expect(await screen.findByText(`warning: ${lost}`)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete data and start over" })).toBeEnabled();
    expect(screen.getByText("dpm localnet up lab --recreate")).toBeInTheDocument();
    expect(calls).toContainEqual({ url: "/api/config/plan", method: "POST", body: { yaml: CONFIG_YAML, instance: "lab" } });
  });

  it("says how to finish an up that did not finish", async () => {
    stubApi((url) => {
      if (url === "/api/config/plan") return { schema_version: 2, valid: true, issues: [], plan: CONFIG_PLAN };
      return answers({ status: problem(409, "INSTANCE_EXISTS", "lab: no up has finished with the LocalNet config of the instance yet") })(url);
    });
    render(<Panel status="failed" />);
    expect(await screen.findByText("No up has finished with this file on lab yet. Apply it below, or run `dpm localnet up lab`, to finish it.")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply and restart" })).toBeEnabled());
  });

  it("says when the file cannot be read, and still shows the plan", async () => {
    stubApi((url) => (url.endsWith("/config/export") ? problem(500, "INTERNAL", "export the LocalNet config") : answers()(url)));
    const { unmount } = render(<Panel />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The LocalNet config could not be read. The output of `dpm localnet ui` says why.");
    expect(screen.getByRole("button", { name: "Verify" })).toBeEnabled();
    unmount();

    stubApi(() => problem(500, "INTERNAL", "read the LocalNet config"));
    render(<Panel />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The LocalNet config could not be read.");
    expect(screen.queryByText(/The applied plan could not be read/)).toBeNull();
  });

  it("reads the config again when reading it failed", async () => {
    let down = ["/config/export", "/config"];
    const lost = () => problem(500, "INTERNAL", "read the LocalNet config");
    stubApi((url) => (down.some((path) => url.endsWith(path)) ? lost() : answers()(url)));
    render(<Panel />);
    expect(await screen.findByRole("alert")).toHaveTextContent("The LocalNet config could not be read. The output of `dpm localnet ui` says why.");

    down = ["/config"];
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("The applied plan could not be read. The output of `dpm localnet ui` says why.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();

    down = [];
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { name: "Applied to lab" })).toBeInTheDocument();
    expect(screen.getByLabelText("LocalNet config YAML")).toHaveValue(CONFIG_YAML);
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("shows the new plan and verify when an apply ends", async () => {
    let applied = false;
    const plan = { ...CONFIG_PLAN, parties: [...CONFIG_PLAN.parties, { node: "beta", hint: "bob", synchronizers: ["global"] }] };
    const edited = `${CONFIG_YAML}    parties: [bob]\n`;
    const calls = stubApi((url) =>
      applied
        ? answers({
            file: exportedConfig("saved", edited),
            status: configStatus({ plan, last_verify: verifyReport([declaredResult("declared.party.beta.bob", "pass", "bob::1220 on global")]) }),
          })(url)
        : answers()(url),
    );
    const onChanged = vi.fn();
    render(<Panel onChanged={onChanged} />);
    fireEvent.change(await screen.findByLabelText("LocalNet config YAML"), { target: { value: edited } });
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply" })).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(streams).toHaveLength(2));
    applied = true;
    streams[1].emit({ kind: "done", detail: "Applied the LocalNet config to lab and verified it" });

    expect(await screen.findByRole("row", { name: /bob beta global met/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Apply again" })).toBeEnabled();
    expect(screen.getByText("Applied the LocalNet config to lab and verified it.")).toBeInTheDocument();
    expect(onChanged).toHaveBeenCalledTimes(1);
    expect(calls.filter((c) => c.url.endsWith("/config/apply"))).toHaveLength(1);
  });

  it("shows the newer copy when the file changes again after an apply", async () => {
    let saved = CONFIG_YAML;
    stubApi((url) => (url.endsWith("/config/export") ? exportedConfig("saved", saved) : answers()(url)));
    const { rerender } = render(<Panel />);
    const editor = () => screen.findByLabelText("LocalNet config YAML");
    const first = `${CONFIG_YAML}    parties: [bob]\n`;
    fireEvent.change(await editor(), { target: { value: first } });
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply" })).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(streams).toHaveLength(2));
    saved = first;
    streams[1].emit({ kind: "done", detail: "Applied the LocalNet config to lab and verified it" });
    await screen.findByRole("button", { name: "Apply again" });

    saved = `${CONFIG_YAML}    parties: [bob, carol]\n`;
    rerender(<Panel status="partial" />);
    await waitFor(async () => expect(await editor()).toHaveValue(saved));
    expect(screen.queryByRole("button", { name: "Discard changes" })).toBeNull();
  });

  it("compares an edit again when the apply that ran meanwhile has ended", async () => {
    const first = `${CONFIG_YAML}    parties: [bob]\n`;
    let saved = CONFIG_YAML;
    stubApi((url) => {
      if (url.endsWith("/config/export")) return exportedConfig("saved", saved);
      if (url !== "/api/config/plan") return answers()(url);
      return { schema_version: 2, valid: true, issues: [], plan: CONFIG_PLAN, changes: configChanges(saved === first ? "recreate" : "none") };
    });
    render(<Panel />);
    const editor = await screen.findByLabelText("LocalNet config YAML");
    fireEvent.change(editor, { target: { value: first } });
    await screen.findByText("No changes against lab.");
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(streams).toHaveLength(2));
    fireEvent.change(editor, { target: { value: `${CONFIG_YAML}# back\n` } });
    await screen.findByText("No changes against lab.");

    saved = first;
    streams[1].emit({ kind: "done", detail: "Applied the LocalNet config to lab and verified it" });
    expect(await screen.findByRole("button", { name: "Delete data and start over" })).toBeEnabled();
    expect(screen.queryByText("No changes against lab.")).toBeNull();
  });
});
