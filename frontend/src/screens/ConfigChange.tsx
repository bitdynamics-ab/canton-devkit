import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  type LocalNetConfigChanges,
  type LocalNetConfigExportResponse,
  type LocalNetConfigStatusResponse,
  type ProgressOperation,
  type ProvisionPhase,
  STEP_LABELS,
  STEP_ORDER,
  type StepName,
  applyConfig,
  cancelInstanceUp,
} from "../api";
import { Button } from "../components/Button";
import { type ConfirmOptions, confirmDialog } from "../components/ConfirmDialog";
import { Dot, IcDownload } from "../components/icons";
import { Card } from "../components/TableCard";
import { saveText } from "../saveText";
import { W, wMono, fs } from "../tokens";
import {
  ABSOLUTE,
  type ConfigCheck,
  ConfigCommand,
  type ConfigDraft,
  ConfigEditor,
  configReady,
  emptyConfigDraft,
  fileArgument,
  noteStyle,
  useConfigCheck,
} from "./ConfigFields";
import { CliEquivalent, inputStyle } from "./CreateFormFields";
import { FailedRun } from "./FailedRun";
import { type ProgressState, useCreateProgress, visibleSteps } from "./useCreateProgress";

export type ApplyAction = "apply" | "restart" | "recreate";

const OPERATIONS: ProgressOperation[] = ["apply", "up"];
const CONFIG_STEPS: StepName[] = ["load_config", "plan", "provision", "verify"];
const APPLIES_IN_PLACE = ["running", "paused", "stopped"];

const PHASES: Record<ProvisionPhase, string> = {
  parties: "only the parties",
  users: "only the users",
  wallets: "only the wallets",
  funding: "only the Amulet balances",
  packages: "only the packages",
  vetting: "only the packages and their vetting",
};

const LABELS: Record<ApplyAction, string> = {
  apply: "Apply",
  restart: "Apply and restart",
  recreate: "Delete data and start over",
};

export function applyActionFor(status: string, saved: boolean, check: ConfigCheck): ApplyAction {
  const compared = check.kind === "ok" ? check : null;
  if (compared?.changes?.class === "recreate" || compared?.warnings.some((w) => w.code === "instance")) return "recreate";
  const restarts = compared !== null && (!compared.changes || compared.changes.class === "restart");
  return saved && !restarts && APPLIES_IN_PLACE.includes(status) ? "apply" : "restart";
}

export function applyCommand(name: string, action: ApplyAction, file: string | null, phase = ""): string {
  const from = file ? ` --file ${file}` : "";
  if (action !== "apply") return `dpm localnet up ${name}${from} --${action === "restart" ? "apply-restart" : "recreate"}`;
  return `dpm localnet config apply ${name}${from}${phase ? ` --phase ${phase}` : ""}`;
}

function confirmation(name: string, action: ApplyAction, detail: string): ConfirmOptions | null {
  switch (action) {
    case "apply":
      return null;
    case "restart":
      return {
        title: `Restart ${name} with this file?`,
        body: `Stops ${name}, replaces its containers and starts it again. The ledger data is kept.`,
        detail,
        confirmLabel: LABELS.restart,
      };
    case "recreate":
      return {
        title: `Delete the ledger of ${name}?`,
        body: `Deletes the containers and Docker volumes of ${name}, and with them the ledger: every party, contract, token and Amulet balance on it. This cannot be undone. DevKit then creates ${name} again from this file, with new party IDs.`,
        detail,
        confirmLabel: LABELS.recreate,
        danger: true,
      };
  }
}

function effectOf(name: string, action: ApplyAction, status: string, saved: boolean): string {
  if (action === "recreate") return `Deletes everything on ${name}, ledger data included, and creates it again from this file.`;
  if (action === "restart" && saved && !APPLIES_IN_PLACE.includes(status)) {
    return `${name} is ${status}, so this replaces its containers instead of changing it while it runs. The ledger data is kept.`;
  }
  if (action === "restart") return `Replaces the containers of ${name} and keeps its ledger data.`;
  if (status === "running") return `Creates what is missing on ${name} and verifies it, without a restart.`;
  return `${status === "paused" ? "Resume" : "Start"} ${name} to apply this file.`;
}

function appliesConfig(saved: boolean, { perStep, terminal }: ProgressState): boolean {
  const seen = (step: StepName) => perStep[step].status !== "pending";
  return CONFIG_STEPS.some(seen) || (saved && (STEP_ORDER.some(seen) || terminal.length > 0));
}

function knownFolder(relativePath: string, { source = "", plan }: LocalNetConfigStatusResponse): string {
  if (ABSOLUTE.test(source)) return source.replace(/[\\/][^\\/]*$/, "") || "/";
  const tail = relativePath.replace(/^\.[\\/]/, "");
  const saved = plan.packages.find((p) => p.path.endsWith(tail) && /[\\/]/.test(p.path.charAt(p.path.length - tail.length - 1)));
  return saved ? saved.path.slice(0, -tail.length - 1) || "/" : "";
}

function sourceOf({ source }: LocalNetConfigStatusResponse): string {
  if (!source) return "from the Web UI";
  return source.startsWith("builtin:") ? `built-in config ${source.slice("builtin:".length)}` : source;
}

function refusal(name: string, e: unknown): string {
  if (!(e instanceof ApiError)) return "The request did not reach the server. Check that `dpm localnet ui` is still running, then try again.";
  if (e.code === "INTERNAL") return `The request failed on the server (${e.message}). The output of \`dpm localnet ui\` says why.`;
  if (e.code === "INSTANCE_CREATING") return `${e.message}. Try again once the operation on ${name} is done.`;
  if (!e.remediation?.length) return e.message;
  return `${e.message}: ${e.remediation.join(" ")}`;
}

export function ConfigChange({
  name,
  status,
  file,
  applied,
  draft,
  onDraft,
  onChanged,
}: {
  name: string;
  status: string;
  file: LocalNetConfigExportResponse;
  applied?: LocalNetConfigStatusResponse;
  draft: ConfigDraft | null;
  onDraft: (draft: ConfigDraft | null) => void;
  onChanged: () => void;
}) {
  const saved = file.basis === "saved";
  const edited = draft !== null && draft.yaml !== file.yaml;
  const [copyOf, setCopyOf] = useState<ConfigDraft["file"]>(null);
  const shown: ConfigDraft = edited ? draft : { ...emptyConfigDraft, yaml: file.yaml, file: copyOf?.yaml === file.yaml ? copyOf : null };
  useEffect(() => {
    if (!draft || edited) return;
    setCopyOf(draft.file);
    onDraft(null);
  }, [draft, edited]);
  const sends = edited || !saved;
  const compares = sends || !applied;
  const check = useConfigCheck(compares ? shown : emptyConfigDraft, name, compares);
  const [phase, setPhase] = useState<ProvisionPhase | "">("");
  const [submitting, setSubmitting] = useState(false);
  const [refused, setRefused] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const outcome = useRef<HTMLDivElement>(null);
  const takesFocus = useRef(false);
  const progress = useCreateProgress(`/api/instances/${encodeURIComponent(name)}/events#${attempt}`, OPERATIONS);
  const followed = attempt > 0 || appliesConfig(saved, progress);
  const busy = submitting || (followed && progress.banner.kind === "running" && !progress.lost);

  const notify = useRef(onChanged);
  notify.current = onChanged;
  const end = followed && progress.banner.kind !== "running" ? progress.banner : null;
  useEffect(() => {
    if (end) notify.current();
  }, [end]);
  const replacesContainers = followed && progress.perStep.persist_state.status === "done";
  useEffect(() => {
    if (replacesContainers) notify.current();
  }, [replacesContainers]);

  useEffect(() => {
    if (!takesFocus.current || !outcome.current) return;
    takesFocus.current = false;
    if (document.activeElement?.matches("body, :disabled")) outcome.current.focus();
  });

  const comparedWith = useRef(file);
  useEffect(() => {
    if (comparedWith.current === file) return;
    comparedWith.current = file;
    if (compares) check.checkAgain();
  }, [file]);

  const { relativePath } = check;
  useEffect(() => {
    const baseDir = applied && relativePath && !shown.file && !shown.baseDir ? knownFolder(relativePath, applied) : "";
    if (baseDir) edit({ ...shown, baseDir });
  }, [relativePath]);

  const compared = check.check.kind === "ok" ? check.check : null;
  const decided = !compares || compared !== null;
  const known = useRef<ApplyAction | null>(null);
  if (decided) known.current = compared && applyActionFor(status, saved, compared);
  const action = known.current ?? applyActionFor(status, saved, check.check);
  const settled = decided || (check.check.kind === "checking" && known.current !== null);
  const only = sends || action !== "apply" ? "" : phase;
  const command = applyCommand(name, action, sends ? fileArgument(shown, check) : null, only);
  const canApply = !busy && decided && (action !== "apply" || status === "running") && (!sends || configReady(shown, check));

  function edit(next: ConfigDraft | null) {
    setRefused(null);
    onDraft(next);
  }

  async function apply() {
    const question = confirmation(name, action, command);
    if (question && !(await confirmDialog(question))) return;
    const baseDir = shown.baseDir.trim();
    takesFocus.current = true;
    setSubmitting(true);
    setRefused(null);
    try {
      await applyConfig(name, {
        ...(sends ? { yaml: shown.yaml } : {}),
        ...(sends && baseDir ? { base_dir: baseDir } : {}),
        ...(only ? { phase: only } : {}),
        ...(action === "restart" ? { apply_restart: true } : {}),
        ...(action === "recreate" ? { recreate: true } : {}),
      });
      setAttempt((n) => n + 1);
    } catch (e) {
      setRefused(refusal(name, e));
    } finally {
      setSubmitting(false);
    }
  }

  function cancel() {
    outcome.current?.focus();
    void cancelInstanceUp(name).catch((e: unknown) => setRefused(refusal(name, e)));
  }

  const showsRun = followed && !submitting && (busy || !(refused || (edited && end?.kind === "done")));
  return (
    <Card
      title="LocalNet config"
      hint={applied && <span style={{ overflowWrap: "anywhere" }}>{sourceOf(applied)}</span>}
      actions={
        <Button icon={<IcDownload size={12} />} onClick={() => saveText(shown.file?.name ?? "localnet.yaml", "application/yaml", shown.yaml)}>
          Download
        </Button>
      }
    >
      <div style={{ display: "flex", flexDirection: "column", gap: 12, padding: "4px 14px 14px" }}>
        <ConfigEditor
          draft={shown}
          state={sends ? check : { ...check, relativePath: "" }}
          label="File"
          hint={
            saved
              ? `the copy that DevKit keeps with ${name} · applying a change saves this text as the copy and leaves the file on your disk as it is`
              : `applying this text turns ${name} into an instance with a LocalNet config`
          }
          fixFirst="Fix the file before applying it"
          onChange={(change) => edit({ ...shown, file: edited ? shown.file : null, ...change })}
          onLoad={(loaded) => edit({ ...shown, ...loaded, baseDir: "" })}
        >
          {sends && compared && <ChangeList name={name} changes={compared.changes} />}
        </ConfigEditor>

        {sends && compared?.remote && (
          <div role="alert" style={{ ...noteStyle(W.warnBorder), background: W.warnBg, color: W.warn }}>
            The <code style={{ fontFamily: wMono }}>remote</code> block of the file
            {compared.remote.line > 0 && ` (line ${compared.remote.line})`} names another host, but {name} runs on this
            machine. Take the block out of the text to apply it.
          </div>
        )}

        {(showsRun || refused) && (
          <div ref={outcome} tabIndex={-1} style={{ outline: "none", display: "flex", flexDirection: "column", gap: 12 }}>
            {showsRun && <RunStatus name={name} progress={progress} />}
            {refused && (
              <div role="alert" style={{ ...noteStyle(W.errBorder), background: W.errBg, color: W.err, whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
                {refused}
              </div>
            )}
          </div>
        )}

        <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 8, fontSize: fs.meta, color: W.text2 }}>
          {!sends && action === "apply" && (
            <select
              aria-label="What to apply"
              value={phase}
              onChange={(e) => setPhase(e.target.value as ProvisionPhase | "")}
              style={{ ...inputStyle, width: "auto", fontSize: fs.meta, padding: "5px 8px" }}
            >
              <option value="">everything in the file</option>
              {Object.entries(PHASES).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
          )}
          <Button
            variant={action === "recreate" ? "danger" : edited ? "primary" : "secondary"}
            disabled={!canApply}
            onClick={() => void apply()}
          >
            {sends || action !== "apply" ? LABELS[action] : "Apply again"}
          </Button>
          {edited && (
            <Button variant="ghost" disabled={busy} onClick={() => edit(null)}>
              Discard changes
            </Button>
          )}
          {followed && busy && !submitting && (
            <Button onClick={cancel}>Cancel</Button>
          )}
          {settled && <span style={{ flex: "1 1 220px" }}>{effectOf(name, action, status, saved)}</span>}
        </div>

        {settled && (sends ? <ConfigCommand command={command} draft={shown} state={check} existing={null} /> : <CliEquivalent>{command}</CliEquivalent>)}
      </div>
    </Card>
  );
}

function ChangeList({ name, changes }: { name: string; changes?: LocalNetConfigChanges }) {
  const heading = !changes
    ? `There is no saved plan of ${name} to compare the file with.`
    : changes.items.length === 0
      ? `No changes against ${name}.`
      : changes.class === "none"
        ? `Differences from ${name} that need no action`
        : `Changes against ${name}`;
  return (
    <div style={{ marginTop: 8, paddingTop: 8, borderTop: `1px solid ${W.border}`, color: W.text2 }}>
      <div>{heading}</div>
      {changes && changes.items.length > 0 && (
        <ul aria-label="Changes" style={{ margin: "4px 0 0", padding: 0, listStyle: "none", display: "flex", flexDirection: "column", gap: 2 }}>
          {changes.items.map((i) => (
            <li key={`${i.class}:${i.path}:${i.reason}`} style={{ fontSize: fs.label, overflowWrap: "anywhere" }}>
              <span style={{ fontFamily: wMono }}>{i.path}</span>: {i.reason}{" "}
              <span style={{ color: NEEDS[i.class].color }}>· {NEEDS[i.class].label}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

const NEEDS: Record<LocalNetConfigChanges["class"], { label: string; color: string }> = {
  none: { label: "no action", color: W.dim },
  provision: { label: "while it runs", color: W.ok },
  restart: { label: "needs a restart", color: W.warn },
  recreate: { label: "needs a new ledger", color: W.err },
};

function RunStatus({ name, progress }: { name: string; progress: ProgressState }) {
  const { banner, lost, perStep, warnings } = progress;
  return (
    <>
      <RunEnd name={name} progress={progress} />
      {banner.kind === "running" && !lost && (
        <div role="status" style={{ ...noteStyle(W.border), display: "flex", alignItems: "center", flexWrap: "wrap", gap: "2px 8px", color: W.text }}>
          <Dot color={W.brand} pulse />
          <ActiveStep perStep={perStep} />
        </div>
      )}
      {warnings.length > 0 && (
        <ul aria-label="Warnings" style={{ ...noteStyle(W.warnBorder), margin: 0, listStyle: "none", background: W.warnBg, color: W.warn, overflowWrap: "anywhere" }}>
          {warnings.map((message, i) => (
            <li key={i}>{message}</li>
          ))}
        </ul>
      )}
    </>
  );
}

function RunEnd({ name, progress }: { name: string; progress: ProgressState }) {
  const { banner, lost } = progress;
  switch (banner.kind) {
    case "done":
      return (
        <div role="status" style={{ ...noteStyle(W.okBorder), background: W.okBg, color: W.text }}>
          {banner.detail || `Applied the LocalNet config and started ${name}`}.
        </div>
      );
    case "failed":
    case "cancelled":
      return (
        <div style={{ ...noteStyle(W.errBorder), background: W.errBg }}>
          <FailedRun name={name} progress={progress} applying />
        </div>
      );
    case "running":
      return lost ? (
        <div role="alert" style={{ ...noteStyle(W.errBorder), background: W.errBg, color: W.err }}>
          The progress was lost, and the file may still be on its way to {name}. Reload the page to see how it ended.
        </div>
      ) : null;
  }
}

function ActiveStep({ perStep }: { perStep: ProgressState["perStep"] }) {
  const step = visibleSteps(perStep).find((s) => perStep[s].status === "active");
  const detail = step && perStep[step].detail;
  return (
    <>
      <span>{step ? STEP_LABELS[step] : "Applying the LocalNet config"}…</span>
      {detail && <span style={{ fontFamily: wMono, fontSize: fs.label, color: W.dim, overflowWrap: "anywhere" }}>{detail}</span>}
    </>
  );
}
