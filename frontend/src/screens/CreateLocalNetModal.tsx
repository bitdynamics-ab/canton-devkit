import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  PreflightFailedError,
  STEP_LABELS,
  cancelInstanceUp,
  createInstance,
  fetchPreflight,
  fetchSpliceVersions,
  resumeInstance,
  type CreateInstanceAcceptedResponse,
  type CreateInstanceRequest,
  type PreflightCheck,
  type PreflightReport,
  type SpliceVersionEntry,
  type StepName,
} from "../api";
import { W, wMono, wSans, tint, R, fs } from "../tokens";
import { Button } from "../components/Button";
import { Dot, IcAlert, IcCheck, IcStop, IcX } from "../components/icons";
import { RadioGroup } from "../components/RadioGroup";
import {
  ConfigCommand,
  ConfigFields,
  NodesOnlyToggle,
  configCommand,
  configReady,
  configRequest,
  emptyConfigDraft,
  unusedName,
  useConfigCheck,
  type ConfigDraft,
  type ConfigState,
} from "./ConfigFields";
import { CliEquivalent, Field, OptionToggle, inputStyle } from "./CreateFormFields";
import { runProblem } from "./FailedRun";
import { remediationForCode, remediationForRefusedConfig, type Remediation } from "./remediation";
import {
  type ProgressState,
  type StepState,
  useCreateProgress,
  visibleSteps,
} from "./useCreateProgress";

const NAME_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;

interface Props {
  open: boolean;
  onClose: () => void;
  onCreated?: (name: string) => void;
  instanceNames?: string[];
}

type Source = "new" | "file";

const SOURCES = [
  ["new", "New LocalNet"],
  ["file", "From a config file"],
] as const;

type Stage =
  | { kind: "form"; refusal?: Remediation }
  | { kind: "submitting" }
  | { kind: "progress"; accepted: CreateInstanceAcceptedResponse }
  | { kind: "error"; message: string; remediation?: string[] };

export function CreateLocalNetModal({ open, onClose, onCreated, instanceNames = [] }: Props) {
  const [source, setSource] = useState<Source>("new");
  const [name, setName] = useState("");
  const [nameTyped, setNameTyped] = useState(false);
  const [config, setConfig] = useState<ConfigDraft>(emptyConfigDraft);
  const [startedRequest, setStartedRequest] = useState("");
  const [version, setVersion] = useState("");
  const [allowUncurated, setAllowUncurated] = useState(false);
  const [prometheus, setPrometheus] = useState(false);
  const [grafana, setGrafana] = useState(false);
  const [observabilityMode, setObservabilityMode] = useState("auto");
  const [portBase, setPortBase] = useState("");
  const [versions, setVersions] = useState<SpliceVersionEntry[]>([]);
  const [versionsLoading, setVersionsLoading] = useState(false);
  const [versionsError, setVersionsError] = useState<string | null>(null);
  const [stage, setStage] = useState<Stage>({ kind: "form" });
  // "blocked" (any FAIL) disables Create; WARN-only still allows submit.
  const [preflight, setPreflight] = useState<
    | { kind: "idle" }
    | { kind: "loading" }
    | { kind: "ok"; report: PreflightReport }
    | { kind: "blocked"; report: PreflightReport }
    | { kind: "err"; message: string }
  >({ kind: "idle" });
  const dialogRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const requestRef = useRef<AbortController | null>(null);

  const progress = useCreateProgress(
    stage.kind === "progress" ? stage.accepted.events_url : null,
  );
  const unfinished = stage.kind === "progress" && progress.banner.kind === "running";
  const lost = unfinished && source === "file" && progress.lost;
  const running = unfinished && !lost;
  const held = running || stage.kind === "submitting";

  const nameValid = NAME_RE.test(name);
  const nameExists = instanceNames.includes(name);
  const configState = useConfigCheck(
    config,
    nameExists ? unusedName(name, instanceNames) : nameTyped && nameValid ? name : "",
    open && source === "file" && stage.kind === "form",
  );
  const { check, nameInFile } = configState;
  const planned = source === "file" && check.kind === "ok" ? check.plan : null;
  const plannedEntry = versions.find((v) => v.tag === planned?.splice_version);
  const uncurated =
    planned !== null && versions.length > 0 && (!plannedEntry || plannedEntry.status === "available");

  function focusName() {
    requestAnimationFrame(() => inputRef.current?.focus());
  }

  function typeName(next: string) {
    setName(next);
    setNameTyped(true);
  }

  // Each open is a fresh form.
  useEffect(() => {
    if (open) {
      setSource("new");
      setName("");
      setNameTyped(false);
      setConfig(emptyConfigDraft);
      setStartedRequest("");
      setVersion("");
      setAllowUncurated(false);
      setPrometheus(false);
      setGrafana(false);
      setPortBase("");
      setStage({ kind: "form" });
      focusName();
      setVersionsLoading(true);
      setVersionsError(null);
      fetchSpliceVersions()
        .then((r) => {
          setVersions(r.versions);
          if (!version) {
            const latest = r.versions.find((v) => v.status === "latest");
            if (latest) setVersion(latest.tag);
          }
        })
        .catch((e) => {
          setVersions([]);
          setVersionsError(
            e instanceof ApiError ? e.message : "Couldn't load the version catalogue",
          );
        })
        .finally(() => setVersionsLoading(false));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => () => requestRef.current?.abort(), [open]);

  // Escape closes, but not mid-submit or while a bring-up is running.
  useEffect(() => {
    if (!open) return;
    function onKey(e: KeyboardEvent) {
      if (e.key !== "Escape" || held) return;
      onClose();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, held, onClose]);

  // Fire onCreated at most once per accepted instance; a fresh
  // callback identity each render would otherwise re-invoke it.
  const firedRef = useRef<string | null>(null);
  useEffect(() => {
    if (
      progress.banner.kind === "done" &&
      stage.kind === "progress" &&
      firedRef.current !== stage.accepted.instance
    ) {
      firedRef.current = stage.accepted.instance;
      onCreated?.(stage.accepted.instance);
    }
  }, [progress.banner.kind, stage, onCreated]);
  useEffect(() => {
    if (!open) firedRef.current = null;
  }, [open]);

  useEffect(() => {
    if (source !== "file" || nameTyped) return;
    setName(NAME_RE.test(nameInFile) ? nameInFile : "");
  }, [source, nameInFile, nameTyped]);

  const probed =
    source === "new" && !allowUncurated ? version : planned && !uncurated ? planned.splice_version : "";
  const minMemory = planned?.memory.min_bytes;
  const recommendedMemory = planned?.memory.recommended_bytes;

  // Probe requirements on version change (form stage only). Skipped for
  // uncurated tags; the cancelled flag keeps the latest result when the
  // user flips versions quickly.
  useEffect(() => {
    if (!open || stage.kind !== "form") return;
    if (!probed) {
      setPreflight({ kind: "idle" });
      return;
    }
    let cancelled = false;
    setPreflight({ kind: "loading" });
    fetchPreflight(
      probed,
      minMemory !== undefined && recommendedMemory !== undefined
        ? { min_bytes: minMemory, recommended_bytes: recommendedMemory }
        : undefined,
    )
      .then((report) => {
        if (cancelled) return;
        setPreflight(
          report.ok
            ? { kind: "ok", report }
            : { kind: "blocked", report },
        );
      })
      .catch((e) => {
        if (cancelled) return;
        setPreflight({
          kind: "err",
          message:
            e instanceof ApiError
              ? e.message
              : "could not check system requirements",
        });
      });
    return () => {
      cancelled = true;
    };
  }, [open, stage.kind, probed, minMemory, recommendedMemory]);

  // Stable Splice releases include Token Standard V2 from 0.6.11 onward.
  // This is informational only: no alpha protocol/profile is required.
  const v2Capable =
    versions.find((v) => v.tag === version)?.v2_capable ?? false;

  if (!open) return null;

  const preflightBlocks = preflight.kind === "blocked";
  const sourceReady =
    !preflightBlocks && (source === "new" || (configReady(config, configState) && !uncurated));

  const profiles = [
    ...(prometheus ? ["prometheus"] : []),
    ...(grafana ? ["grafana"] : []),
  ];
  const services = {
    ...(profiles.length ? { profiles } : {}),
    ...((prometheus || grafana) && observabilityMode !== "auto"
      ? { observability_mode: observabilityMode }
      : {}),
  };
  const configCreate: CreateInstanceRequest = { name, ...configRequest(config, configState), ...services };
  const startedBefore = JSON.stringify(configCreate) === startedRequest;
  const existing = source === "file" && nameExists && !startedBefore ? name : null;
  const canSubmit = nameValid && !existing && stage.kind === "form" && sourceReady;
  const fileCommand = [
    configCommand(name, config, configState),
    ...(uncurated ? ["--allow-uncurated"] : []),
    ...profiles.map((p) => `--profile ${p}`),
    ...(services.observability_mode ? [`--observability-mode ${observabilityMode}`] : []),
  ].join(" ");

  function chooseSource(next: Source) {
    setSource(next);
    setStage({ kind: "form" });
  }

  async function createFromConfig() {
    const request = new AbortController();
    requestRef.current = request;
    dialogRef.current?.focus();
    setStage({ kind: "submitting" });
    try {
      const accepted = await (startedBefore ? createAgain : createInstance)(configCreate);
      if (request.signal.aborted) return;
      setStartedRequest(JSON.stringify(configCreate));
      setStage({ kind: "progress", accepted });
    } catch (e) {
      if (request.signal.aborted) return;
      if (e instanceof PreflightFailedError) {
        setPreflight({ kind: "blocked", report: e.report });
        setStage({ kind: "form" });
      } else {
        setStage({ kind: "form", refusal: remediationForRefusedConfig(e, name, fileCommand) });
      }
      focusName();
    }
  }

  async function createAgain(request: CreateInstanceRequest) {
    try {
      return await createInstance(request);
    } catch (e) {
      if (!(e instanceof ApiError) || e.code !== "INSTANCE_EXISTS") throw e;
      return resumeInstance(request.name, request.skip_provision ? { skip_provision: true } : {});
    }
  }

  function backToForm() {
    setStage({ kind: "form" });
    focusName();
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!canSubmit) return;
    if (source === "file") {
      await createFromConfig();
      return;
    }
    setStage({ kind: "submitting" });
    try {
      const accepted = await createInstance({
        name,
        ...(version ? { version } : {}),
        ...(allowUncurated ? { allow_uncurated: true } : {}),
        ...services,
        ...(portBase.trim() ? { port_base: Number(portBase.trim()) } : {}),
      });
      setStage({ kind: "progress", accepted });
    } catch (e) {
      if (e instanceof PreflightFailedError) {
        // Server gate caught what the inline probe missed; show findings.
        setPreflight({ kind: "blocked", report: e.report });
        setStage({ kind: "form" });
        return;
      }
      const apiErr = e instanceof ApiError ? e : null;
      setStage({
        kind: "error",
        message: apiErr?.message ?? "failed to create instance",
        remediation: apiErr?.remediation,
      });
    }
  }

  async function cancelInFlight() {
    if (stage.kind !== "progress") return;
    try {
      await cancelInstanceUp(stage.accepted.instance);
      // SSE delivers kind=cancelled; the reducer flips the banner.
    } catch {
      // Cancel-after-finish 404s; not worth surfacing.
    }
  }

  return (
    <div
      ref={dialogRef}
      tabIndex={-1}
      role="dialog"
      aria-modal="true"
      aria-label="Create new LocalNet instance"
      onClick={() => {
        if (!held) onClose();
      }}
      style={overlayStyle}
    >
      <div onClick={(e) => e.stopPropagation()} style={modalStyle}>
        <ModalHeader stage={stage} progress={progress} name={name} lost={lost} />
        <div style={{ overflow: "auto", maxHeight: "70vh" }}>
          {stage.kind === "form" && (
            <>
              {stage.refusal && (
                <ErrorBody message={stage.refusal.title} remediation={stage.refusal.steps} />
              )}
              <div style={{ padding: "16px 20px 0" }}>
                <RadioGroup label="Start from" options={SOURCES} value={source} onChange={chooseSource} />
              </div>
            </>
          )}
          {stage.kind === "form" && source === "new" && (
            <FormBody
              inputRef={inputRef}
              name={name}
              setName={typeName}
              nameValid={nameValid || name.length === 0}
              version={version}
              setVersion={setVersion}
              versions={versions}
              versionsLoading={versionsLoading}
              versionsError={versionsError}
              allowUncurated={allowUncurated}
              setAllowUncurated={setAllowUncurated}
              prometheus={prometheus}
              setPrometheus={setPrometheus}
              grafana={grafana}
              setGrafana={setGrafana}
              observabilityMode={observabilityMode}
              setObservabilityMode={setObservabilityMode}
              v2Capable={v2Capable}
              portBase={portBase}
              setPortBase={setPortBase}
              preflight={preflight}
              onSubmit={submit}
            />
          )}
          {stage.kind === "form" && source === "file" && (
            <ConfigFormBody
              inputRef={inputRef}
              name={name}
              setName={(next) => {
                typeName(next);
                setStage({ kind: "form" });
              }}
              nameValid={nameValid || name.length === 0}
              existing={existing}
              config={config}
              changeConfig={(change) => {
                setConfig((current) => ({ ...current, ...change }));
                setStage({ kind: "form" });
              }}
              onOtherFile={() => {
                if (!inputRef.current?.value) setNameTyped(false);
              }}
              state={configState}
              uncurated={uncurated}
              preflight={preflight}
              prometheus={prometheus}
              setPrometheus={setPrometheus}
              grafana={grafana}
              setGrafana={setGrafana}
              observabilityMode={observabilityMode}
              setObservabilityMode={setObservabilityMode}
              command={fileCommand}
              onSubmit={submit}
            />
          )}
          {stage.kind === "submitting" && <SubmittingBody name={name} source={source} />}
          {stage.kind === "progress" && (
            <ProgressBody
              progress={progress}
              problem={source === "file" && runProblem(stage.accepted.instance, progress, fileCommand)}
            />
          )}
          {stage.kind === "error" && (
            <ErrorBody message={stage.message} remediation={stage.remediation} />
          )}
        </div>
        <ModalFooter
          stage={stage}
          running={running}
          canRetry={
            source === "file" &&
            stage.kind === "progress" &&
            (lost || progress.banner.kind === "failed" || progress.banner.kind === "cancelled")
          }
          canSubmit={canSubmit}
          onSubmit={submit}
          onCancelInFlight={cancelInFlight}
          onEdit={backToForm}
          onRetry={() => void createFromConfig()}
          onClose={onClose}
        />
      </div>
    </div>
  );
}

function failedTitle(name: string, step?: StepName): string {
  switch (step) {
    case "provision":
      return `${name} is up, but not fully set up`;
    case "verify":
      return `${name} is up, but does not match its file`;
    default:
      return `Failed to bring up ${name}`;
  }
}

function ModalHeader({
  stage,
  progress,
  name,
  lost,
}: {
  stage: Stage;
  progress: ProgressState;
  name: string;
  lost: boolean;
}) {
  let title = "Create LocalNet";
  let subtitle: string = "Spin up a Canton + Splice stack.";
  if (stage.kind === "progress") {
    title = `Bringing up · ${stage.accepted.instance}`;
    if (progress.banner.kind === "done") {
      title = `${stage.accepted.instance} is ready`;
      subtitle = "";
    } else if (progress.banner.kind === "failed") {
      title = failedTitle(stage.accepted.instance, progress.banner.step);
      subtitle = progress.banner.summary ?? "see step detail below";
    } else if (progress.banner.kind === "cancelled") {
      title = `Cancelled · ${stage.accepted.instance}`;
      subtitle = "the bring-up was cancelled before completion";
    } else {
      subtitle = lost ? "no progress from the server" : "bring-up in progress";
    }
  } else if (stage.kind === "submitting") {
    title = `Starting · ${name}`;
    subtitle = "validating + queuing…";
  } else if (stage.kind === "error") {
    title = "Couldn't start";
    subtitle = stage.message;
  }
  return (
    <header
      style={{
        padding: "16px 20px",
        borderBottom: `1px solid ${W.border}`,
      }}
    >
      <div style={{ fontWeight: 600, fontSize: fs.strong, color: W.text }}>{title}</div>
      {subtitle !== "" && (
        <div style={{ color: W.dim, fontSize: fs.lead, marginTop: 3 }}>{subtitle}</div>
      )}
    </header>
  );
}

function ModalFooter({
  stage,
  running,
  canRetry,
  canSubmit,
  onSubmit,
  onCancelInFlight,
  onEdit,
  onRetry,
  onClose,
}: {
  stage: Stage;
  running: boolean;
  canRetry: boolean;
  canSubmit: boolean;
  onSubmit: (e: React.FormEvent) => void;
  onCancelInFlight: () => void;
  onEdit: () => void;
  onRetry: () => void;
  onClose: () => void;
}) {
  return (
    <footer
      style={{
        padding: "10px 16px",
        borderTop: `1px solid ${W.border}`,
        display: "flex",
        justifyContent: "flex-end",
        gap: 8,
        alignItems: "center",
      }}
    >
      {running ? (
        <Button variant="secondary" size="md" onClick={onCancelInFlight}>
          Cancel
        </Button>
      ) : stage.kind === "form" ? (
        <>
          <Button variant="ghost" size="md" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            size="md"
            type="submit"
            onClick={onSubmit}
            disabled={!canSubmit}
          >
            Create LocalNet
          </Button>
        </>
      ) : canRetry ? (
        <>
          <Button variant="ghost" size="md" onClick={onClose}>
            Close
          </Button>
          <Button variant="secondary" size="md" onClick={onEdit}>
            Edit file
          </Button>
          <Button variant="primary" size="md" onClick={onRetry}>
            Try again
          </Button>
        </>
      ) : (
        <Button variant="primary" size="md" onClick={onClose}>
          Close
        </Button>
      )}
    </footer>
  );
}

type PreflightState =
  | { kind: "idle" }
  | { kind: "loading" }
  | { kind: "ok"; report: PreflightReport }
  | { kind: "blocked"; report: PreflightReport }
  | { kind: "err"; message: string };

interface NameFieldProps {
  inputRef: React.RefObject<HTMLInputElement>;
  name: string;
  setName: (s: string) => void;
  nameValid: boolean;
  existing?: string | null;
}

function NameField({ inputRef, name, setName, nameValid, existing }: NameFieldProps) {
  return (
    <Field
      label="Name"
      hint="lowercase DNS label · 1–63 chars · can't start/end with hyphen"
      error={
        !nameValid && name.length > 0
          ? "must be lowercase a-z / 0-9 / hyphen"
          : existing && <span role="alert">instance {existing} already exists, pick another name</span>
      }
    >
      <input
        ref={inputRef}
        value={name}
        onChange={(e) => setName(e.target.value)}
        placeholder="e.g. demo, pr-841, hubble"
        style={inputStyle}
        autoComplete="off"
        spellCheck={false}
      />
    </Field>
  );
}

interface ObservabilityOptionsProps {
  prometheus: boolean;
  setPrometheus: (b: boolean) => void;
  grafana: boolean;
  setGrafana: (b: boolean) => void;
  observabilityMode: string;
  setObservabilityMode: (s: string) => void;
}

function ObservabilityOptions({
  prometheus,
  setPrometheus,
  grafana,
  setGrafana,
  observabilityMode,
  setObservabilityMode,
}: ObservabilityOptionsProps) {
  return (
    <>
      <OptionToggle label="Enable Prometheus" badge="metrics scrape" checked={prometheus} onChange={setPrometheus}>
        Scrapes Canton + Splice JMX / admin metrics on a loopback-
        only host port. Adds ~150 MB image + ~100 MB RAM. Required
        for the Metrics screen's live charts (throughput, latency,
        ACS, errors). Equivalent to{" "}
        <code style={{ fontFamily: wMono }}>--profile prometheus</code>{" "}
        on the CLI.
      </OptionToggle>

      <OptionToggle
        label="Enable Grafana"
        badge="dashboards"
        checked={grafana}
        onChange={setGrafana}
        warning={
          grafana && !prometheus && (
            <>
              Grafana without Prometheus: the bundled dashboards will
              have no data source. Enable Prometheus too, or wire
              Grafana to an external scrape source manually after
              bring-up.
            </>
          )
        }
      >
        Provisioned with the canton-localnet dashboard on a loopback-
        only host port. Adds ~250 MB image + ~200 MB RAM. Equivalent
        to{" "}
        <code style={{ fontFamily: wMono }}>--profile grafana</code>{" "}
        on the CLI.
      </OptionToggle>

      {(prometheus || grafana) && (
        <Field
          label="Sidecar stack"
          hint="auto skips the per-instance overlay when the host-shared stack is reachable"
        >
          <select
            value={observabilityMode}
            onChange={(e) => setObservabilityMode(e.target.value)}
            style={inputStyle}
          >
            <option value="auto">auto — shared when reachable (recommended)</option>
            <option value="shared">shared — always the host-shared stack</option>
            <option value="per-instance">
              per-instance — dedicated Prometheus + Grafana
            </option>
          </select>
        </Field>
      )}
    </>
  );
}

interface ConfigFormBodyProps extends NameFieldProps, ObservabilityOptionsProps {
  existing: string | null;
  config: ConfigDraft;
  changeConfig: (change: Partial<ConfigDraft>) => void;
  onOtherFile: () => void;
  state: ConfigState;
  uncurated: boolean;
  preflight: PreflightState;
  command: string;
  onSubmit: (e: React.FormEvent) => void;
}

function ConfigFormBody({
  inputRef,
  name,
  setName,
  nameValid,
  existing,
  config,
  changeConfig,
  onOtherFile,
  state,
  uncurated,
  preflight,
  command,
  onSubmit,
  ...observability
}: ConfigFormBodyProps) {
  return (
    <form onSubmit={onSubmit} style={{ padding: "16px 20px", display: "flex", flexDirection: "column", gap: 14 }}>
      <NameField inputRef={inputRef} name={name} setName={setName} nameValid={nameValid} existing={existing} />

      <ConfigFields draft={config} onChange={changeConfig} onOtherFile={onOtherFile} state={state} />

      {uncurated && (
        <div role="alert" style={{ color: W.err, fontSize: fs.label, lineHeight: 1.5 }}>
          The Splice version of the file is not in the DevKit catalogue. Set{" "}
          <code style={{ fontFamily: wMono }}>spliceVersion</code> to one that{" "}
          <code style={{ fontFamily: wMono }}>dpm localnet versions</code> shows as latest or supported, or run the
          command below.
        </div>
      )}

      <PreflightPanel state={preflight} subject="this LocalNet" />

      <ObservabilityOptions {...observability} />

      <NodesOnlyToggle draft={config} onChange={changeConfig} />

      <ConfigCommand command={command} draft={config} state={state} existing={existing} />
    </form>
  );
}

interface FormBodyProps extends NameFieldProps, ObservabilityOptionsProps {
  version: string;
  setVersion: (s: string) => void;
  versions: SpliceVersionEntry[];
  versionsLoading: boolean;
  versionsError: string | null;
  allowUncurated: boolean;
  setAllowUncurated: (b: boolean) => void;
  v2Capable: boolean;
  portBase: string;
  setPortBase: (s: string) => void;
  preflight: PreflightState;
  onSubmit: (e: React.FormEvent) => void;
}

function FormBody({
  inputRef,
  name,
  setName,
  nameValid,
  version,
  setVersion,
  versions,
  versionsLoading,
  versionsError,
  allowUncurated,
  setAllowUncurated,
  prometheus,
  setPrometheus,
  grafana,
  setGrafana,
  observabilityMode,
  setObservabilityMode,
  v2Capable,
  portBase,
  setPortBase,
  preflight,
  onSubmit,
}: FormBodyProps) {
  return (
    <form onSubmit={onSubmit} style={{ padding: "16px 20px", display: "flex", flexDirection: "column", gap: 14 }}>
      <NameField inputRef={inputRef} name={name} setName={setName} nameValid={nameValid} />

      <Field label="Splice version" hint="choose from the curated catalogue">
        <VersionPicker
          versions={versions}
          selected={version}
          onSelect={setVersion}
          loading={versionsLoading}
          error={versionsError}
        />
      </Field>

      <PreflightPanel state={preflight} />

      <ObservabilityOptions
        prometheus={prometheus}
        setPrometheus={setPrometheus}
        grafana={grafana}
        setGrafana={setGrafana}
        observabilityMode={observabilityMode}
        setObservabilityMode={setObservabilityMode}
      />

      {v2Capable && (
        <div
          role="status"
          aria-label="Token Standard V2 included"
          style={{
            display: "flex",
            alignItems: "flex-start",
            gap: 10,
            padding: "10px 12px",
            background: W.surface2,
            borderRadius: 4,
            border: `1px solid ${W.border}`,
          }}
        >
          <div style={{ flex: 1, fontSize: fs.meta, color: W.text2 }}>
            <strong style={{ color: W.text }}>Token Standard V2</strong>
            <span
              style={{
                marginLeft: 8,
                fontSize: fs.micro,
                padding: "1px 6px",
                borderRadius: 2,
                background: `${tint(W.brand, 10)}`,
                color: W.brand,
                fontFamily: wMono,
              }}
            >
              included
            </span>
            <div style={{ color: W.dim, fontSize: fs.label, marginTop: 3, lineHeight: 1.5 }}>
              Included in Splice 0.6.11 and newer. Create, mint, and exercise
              V2 instruments without an extra profile or alpha protocol.
            </div>
          </div>
        </div>
      )}

      <details style={{ marginTop: 4 }}>
        <summary
          style={{
            cursor: "pointer",
            color: W.text2,
            fontSize: fs.meta,
            fontWeight: 600,
            padding: "6px 0",
          }}
        >
          Advanced · uncurated versions
        </summary>
        <label
          style={{
            display: "flex",
            alignItems: "center",
            gap: 8,
            marginTop: 8,
            padding: "8px 12px",
            background: W.surface2,
            borderRadius: 4,
          }}
        >
          <input
            type="checkbox"
            checked={allowUncurated}
            onChange={(e) => setAllowUncurated(e.target.checked)}
          />
          <div style={{ flex: 1, fontSize: fs.meta, color: W.text2 }}>
            <strong>Allow uncurated Splice tags</strong>
            <div style={{ color: W.dim, fontSize: fs.label, marginTop: 2 }}>
              Resolve <code style={{ fontFamily: wMono }}>--version</code>{" "}
              upstream when not in the catalogue. DevKit hasn't reviewed
              those bits. Experiments only.
            </div>
          </div>
        </label>
        <label
          style={{
            display: "flex",
            alignItems: "center",
            gap: 8,
            marginTop: 8,
            padding: "8px 12px",
            background: W.surface2,
            borderRadius: 4,
          }}
        >
          <input
            type="number"
            min={1024}
            placeholder="auto"
            value={portBase}
            onChange={(e) => setPortBase(e.target.value)}
            style={{
              width: 88,
              fontFamily: wMono,
              fontVariantNumeric: "tabular-nums",
              fontSize: fs.meta,
              padding: "4px 6px",
              background: W.surface,
              color: W.text,
              border: `1px solid ${W.border}`,
              borderRadius: R.control,
            }}
          />
          <div style={{ flex: 1, fontSize: fs.meta, color: W.text2 }}>
            <strong>Fixed port base</strong>
            <div style={{ color: W.dim, fontSize: fs.label, marginTop: 2 }}>
              Pin deterministic host ports from this base (
              <code style={{ fontFamily: wMono }}>--port-base</code>) for
              reproducible multi-instance / CI layouts. Empty = auto-allocate.
            </div>
          </div>
        </label>
      </details>

      <CliEquivalent>
        dpm localnet up --name {name || "<name>"} --version{" "}
        {version || "latest"}
        {prometheus ? " --profile prometheus" : ""}
        {grafana ? " --profile grafana" : ""}
        {portBase.trim() ? ` --port-base ${portBase.trim()}` : ""}
      </CliEquivalent>
    </form>
  );
}

function SubmittingBody({ name, source }: { name: string; source: Source }) {
  return (
    <div
      style={{
        padding: "32px 24px",
        textAlign: "center",
        color: W.dim,
        fontSize: fs.data,
        overflowWrap: "anywhere",
      }}
    >
      <div style={{ marginBottom: 8 }}>
        Validating + queuing <strong style={{ color: W.text }}>{name}</strong>…
      </div>
      <div style={{ color: W.faint, fontSize: fs.label }}>
        {source === "new"
          ? "Server will hand back an events URL we'll subscribe to next."
          : `Closing this form does not stop the server: if it accepts the file, All instances shows ${name}.`}
      </div>
    </div>
  );
}

function ProgressBody({
  progress,
  problem,
}: {
  progress: ProgressState;
  problem: React.ReactNode;
}) {
  return (
    <div style={{ padding: "12px 18px" }}>
      {problem ? (
        <div style={{ background: W.errBg, border: `1px solid ${W.errBorder}`, borderRadius: R.control, padding: "8px 12px", fontSize: fs.meta }}>
          {problem}
        </div>
      ) : (
        <BannerStripe banner={progress.banner} />
      )}
      {progress.warnings.map((m, i) => (
        <div
          key={i}
          style={{
            background: `${tint(W.warn, 10)}`,
            border: `1px solid ${tint(W.warn, 27)}`,
            color: W.warn,
            borderRadius: 2,
            padding: "6px 10px",
            fontSize: fs.label,
            margin: "6px 0",
          }}
        >
          <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
            <IcAlert size={12} /> {m}
          </span>
        </div>
      ))}
      <div style={{ marginTop: 8 }}>
        {visibleSteps(progress.perStep).map((step) => (
          <StepRow
            key={step}
            label={STEP_LABELS[step]}
            state={progress.perStep[step]}
          />
        ))}
      </div>
      {progress.terminal.length > 0 && (
        <details open style={{ marginTop: 14 }}>
          <summary style={{ cursor: "pointer", color: W.dim, fontSize: fs.label }}>
            Terminal output · {progress.terminal.length} line(s)
          </summary>
          <pre
            style={{
              margin: "8px 0 0",
              background: W.bg,
              border: `1px solid ${W.border}`,
              borderRadius: 2,
              padding: "10px 12px",
              fontFamily: wMono,
              fontSize: fs.micro,
              color: W.text2,
              maxHeight: 180,
              overflow: "auto",
              lineHeight: 1.55,
            }}
          >
            {progress.terminal.map((l, i) => (
              <div
                key={i}
                style={{ color: l.stream === "stderr" ? W.warn : W.text2 }}
              >
                {l.text}
              </div>
            ))}
          </pre>
        </details>
      )}
    </div>
  );
}

function ErrorBody({
  message,
  remediation,
}: {
  message: string;
  remediation?: string[];
}) {
  return (
    <div
      role="alert"
      style={{
        padding: "20px 22px",
        background: `${tint(W.err, 6)}`,
        color: W.text,
      }}
    >
      <strong style={{ color: W.err }}>{message}</strong>
      {remediation && remediation.length > 0 && (
        <ul
          style={{
            marginTop: 10,
            paddingLeft: 18,
            color: W.text2,
            fontSize: fs.meta,
            lineHeight: 1.6,
          }}
        >
          {remediation.map((r, i) => (
            <li key={i}>{r}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

function BannerStripe({ banner }: { banner: ProgressState["banner"] }) {
  if (banner.kind === "running") {
    return null;
  }
  if (banner.kind === "done") {
    return null;
  }
  if (banner.kind === "failed") {
    const remediation = remediationForCode(banner.errorCode);
    return (
      <div
        style={{
          padding: "10px 14px",
          background: `${tint(W.err, 6)}`,
          color: W.err,
          border: `1px solid ${W.err}`,
          borderRadius: 2,
          fontSize: fs.meta,
        }}
      >
        <strong
          style={{ display: "inline-flex", alignItems: "center", gap: 6 }}
        >
          <IcX size={12} /> {banner.summary ?? "failed"}
        </strong>
        {banner.cause && (
          <div style={{ color: W.text2, marginTop: 4, fontFamily: wMono, fontSize: fs.label }}>
            {banner.cause}
          </div>
        )}
        {remediation && (
          <div
            style={{
              marginTop: 8,
              padding: "8px 10px",
              background: tint(W.warn, 8),
              borderRadius: R.control,
              color: W.text2,
              fontSize: fs.label,
            }}
          >
            <strong style={{ color: W.warn }}>{remediation.title}</strong>
            <ul style={{ margin: "4px 0 0", paddingLeft: 18, lineHeight: 1.55 }}>
              {remediation.steps.map((s, i) => (
                <li key={i}>{s}</li>
              ))}
            </ul>
          </div>
        )}
      </div>
    );
  }
  return (
    <div
      style={{
        padding: "10px 14px",
        background: `${tint(W.warn, 10)}`,
        color: W.warn,
        border: `1px solid ${W.warn}`,
        borderRadius: 2,
        fontSize: fs.meta,
      }}
    >
      <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
        <IcStop size={12} /> Cancelled{banner.reason ? `. ${banner.reason}` : ""}
      </span>
    </div>
  );
}

function StepRow({ label, state }: { label: string; state: StepState }) {
  const icon = (() => {
    switch (state.status) {
      case "done":
        return <IcCheck size={12} style={{ color: W.ok }} />;
      case "active":
        return <Dot color={W.brand} pulse />;
      case "fail":
        return <IcX size={12} style={{ color: W.err }} />;
      default:
        return <Dot color={W.faint} />;
    }
  })();
  const color =
    state.status === "fail"
      ? W.err
      : state.status === "active"
      ? W.text
      : state.status === "done"
      ? W.text
      : W.text2;
  return (
    <div
      style={{
        display: "flex",
        gap: 10,
        padding: "6px 4px",
        borderBottom: `1px solid ${W.border}`,
        fontSize: fs.meta,
      }}
    >
      <span
        style={{
          width: 14,
          display: "inline-flex",
          alignItems: "center",
          justifyContent: "center",
          height: 18,
          flexShrink: 0,
        }}
      >
        {icon}
      </span>
      <div style={{ flex: 1, minWidth: 0 }}>
        <div style={{ color }}>{label}</div>
        {(state.detail || state.summary) && (
          <div
            style={{
              color: state.status === "fail" ? W.err : W.dim,
              fontSize: fs.label,
              fontFamily: wMono,
              marginTop: 2,
            }}
          >
            {state.summary ?? state.detail}
          </div>
        )}
        {state.percent !== undefined && state.status === "active" && (
          <div
            style={{
              marginTop: 4,
              height: 4,
              background: W.surface2,
              borderRadius: 2,
              overflow: "hidden",
            }}
          >
            <div
              style={{
                width: `${state.percent}%`,
                height: "100%",
                background: W.brand,
                transition: "width 0.2s",
              }}
            />
          </div>
        )}
      </div>
    </div>
  );
}

// Always a <select>, never free text: a textbox would route arbitrary
// tags to the upstream-resolution path the curated dropdown prevents.
// Sorted "latest" first, then descending semver.
export function VersionPicker({
  versions,
  selected,
  onSelect,
  loading = false,
  error = null,
}: {
  versions: SpliceVersionEntry[];
  selected: string;
  onSelect: (tag: string) => void;
  loading?: boolean;
  error?: string | null;
}) {
  if (versions.length === 0) {
    let placeholder = "No curated versions available";
    if (loading) placeholder = "Loading curated versions…";
    else if (error) placeholder = `Couldn't load versions: ${error}`;
    return (
      <select
        disabled
        value=""
        style={selectStyle}
        aria-label="Splice version"
        aria-busy={loading || undefined}
      >
        <option value="">{placeholder}</option>
      </select>
    );
  }

  // Curated = the launch-ready catalogue (latest / supported / the pinned
  // token-standard build). Those become segmented pills. "available" tags are
  // known upstream but not adopted locally, so they'd overflow a pill row and
  // stay in a compact "N more" select — nothing is hidden, the common case is
  // one click.
  const curated = versions
    .filter((v) => isCurated(v.status))
    .sort((a, b) => {
      if (a.status === "latest" && b.status !== "latest") return -1;
      if (b.status === "latest" && a.status !== "latest") return 1;
      return compareSpliceTags(b.tag, a.tag);
    });
  const others = versions
    .filter((v) => !isCurated(v.status))
    .sort((a, b) => compareSpliceTags(b.tag, a.tag));
  const selectedEntry = versions.find((v) => v.tag === selected);
  const selectedIsOther = selectedEntry != null && !isCurated(selectedEntry.status);

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
      <div
        role="radiogroup"
        aria-label="Splice version"
        style={{ display: "flex", flexWrap: "wrap", gap: 6 }}
      >
        {curated.map((v) => {
          const on = v.tag === selected;
          return (
            <button
              key={v.tag}
              type="button"
              role="radio"
              aria-checked={on}
              onClick={() => onSelect(v.tag)}
              style={versionPill(on)}
            >
              {v.tag}
              {v.status === "latest" && (
                <span style={{ fontSize: fs.micro, opacity: 0.85 }}>latest</span>
              )}
            </button>
          );
        })}
        {others.length > 0 && (
          <select
            value={selectedIsOther ? selected : ""}
            onChange={(e) => e.target.value && onSelect(e.target.value)}
            aria-label={`${others.length} more Splice versions`}
            style={{
              ...versionPill(selectedIsOther),
              appearance: "auto",
              paddingRight: 6,
            }}
          >
            <option value="">＋ {others.length} more…</option>
            {others.map((v) => (
              <option key={v.tag} value={v.tag}>
                {v.tag}
              </option>
            ))}
          </select>
        )}
      </div>
      {selectedEntry && (
        <div style={{ fontSize: fs.label, color: W.dim, fontFamily: wMono }}>
          {VERSION_STATUS_LABEL[selectedEntry.status]} · sha{" "}
          {selectedEntry.commit.slice(0, 7)}
          {selectedEntry.note ? ` · ${selectedEntry.note}` : ""}
        </div>
      )}
    </div>
  );
}

// The launch-ready catalogue the pills surface; everything else is an
// upstream tag not yet adopted locally.
function isCurated(status: SpliceVersionEntry["status"]): boolean {
  return (
    status === "latest" || status === "supported" || status === "catalogued-only"
  );
}

const VERSION_STATUS_LABEL: Record<SpliceVersionEntry["status"], string> = {
  latest: "latest curated",
  supported: "supported",
  "catalogued-only": "catalogued only",
  available: "available · run add-splice-version to adopt",
  drifted: "drifted from upstream",
};

function versionPill(on: boolean): React.CSSProperties {
  return {
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    padding: "5px 12px",
    borderRadius: R.control,
    border: `1px solid ${on ? W.brand : W.border}`,
    background: on ? W.brand : W.surface,
    color: on ? W.onAccent : W.text,
    fontFamily: wMono,
    fontSize: fs.meta,
    fontWeight: on ? 600 : 500,
    fontVariantNumeric: "tabular-nums",
    cursor: "pointer",
  };
}

// Semver-aware ordering (negative ⇒ a older than b) so a release
// outranks its own pre-release; plain localeCompare sorts "0.6.4-rc.1"
// after "0.6.4". Non-semver tags fall back to numeric localeCompare.
export function compareSpliceTags(a: string, b: string): number {
  const pa = parseSemverTag(a);
  const pb = parseSemverTag(b);
  if (!pa || !pb) {
    return a.localeCompare(b, undefined, { numeric: true });
  }
  for (let i = 0; i < 3; i++) {
    if (pa.core[i] !== pb.core[i]) return pa.core[i] - pb.core[i];
  }
  // Same x.y.z: a release is newer than any pre-release.
  if (pa.pre === null && pb.pre === null) return 0;
  if (pa.pre === null) return 1;
  if (pb.pre === null) return -1;
  return comparePrerelease(pa.pre, pb.pre);
}

function parseSemverTag(tag: string): { core: [number, number, number]; pre: string | null } | null {
  const m = /^v?(\d+)\.(\d+)\.(\d+)(?:-(.+))?$/.exec(tag);
  if (!m) return null;
  return { core: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] ?? null };
}

// Semver pre-release precedence: dot-separated identifiers left-to-right,
// numeric ranked below alphanumeric, shorter run loses when otherwise equal.
function comparePrerelease(a: string, b: string): number {
  const as = a.split(".");
  const bs = b.split(".");
  const n = Math.max(as.length, bs.length);
  for (let i = 0; i < n; i++) {
    if (as[i] === undefined) return -1;
    if (bs[i] === undefined) return 1;
    const aNum = /^\d+$/.test(as[i]);
    const bNum = /^\d+$/.test(bs[i]);
    if (aNum && bNum) {
      const d = Number(as[i]) - Number(bs[i]);
      if (d !== 0) return d;
    } else if (aNum !== bNum) {
      return aNum ? -1 : 1; // numeric identifiers have lower precedence
    } else {
      const c = as[i].localeCompare(bs[i]);
      if (c !== 0) return c;
    }
  }
  return 0;
}

// Inlined, not spread from inputStyle (declared below): referencing it
// here would hit the ES-module TDZ. appearance:"auto" keeps the native
// dropdown caret some browsers drop with a custom border/background.
const selectStyle: React.CSSProperties = {
  width: "100%",
  background: W.bg,
  color: W.text,
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
  padding: "7px 10px",
  fontSize: fs.data,
  fontFamily: wMono,
  fontVariantNumeric: "tabular-nums",
  outline: "none",
  cursor: "pointer",
  appearance: "auto",
};

function PreflightPanel({ state, subject = "this version" }: { state: PreflightState; subject?: string }) {
  if (state.kind === "idle") return null;
  if (state.kind === "loading") {
    return (
      <div
        style={{
          padding: "8px 12px",
          background: W.surface2,
          color: W.dim,
          border: `1px solid ${W.border}`,
          borderRadius: 2,
          fontSize: fs.label,
          fontFamily: wMono,
        }}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
          <Dot color={W.dim} pulse /> checking system requirements (docker
          memory · disk · daemon)…
        </span>
      </div>
    );
  }
  if (state.kind === "err") {
    return (
      <div
        style={{
          padding: "8px 12px",
          background: W.surface2,
          color: W.dim,
          border: `1px solid ${W.border}`,
          borderRadius: 2,
          fontSize: fs.label,
        }}
      >
        Pre-flight probe couldn't reach the server ({state.message}). The
        server-side gate still runs on submit.
      </div>
    );
  }
  const allChecks: { section: string; check: PreflightCheck }[] = [];
  for (const sec of state.report.sections) {
    for (const c of sec.checks) {
      allChecks.push({ section: sec.title, check: c });
    }
  }
  const fails = allChecks.filter((c) => c.check.result === "fail");
  const warns = allChecks.filter((c) => c.check.result === "warn");
  const blocked = state.kind === "blocked";
  const accent = blocked ? W.err : warns.length > 0 ? W.warn : W.ok;
  const headingIcon = blocked ? (
    <IcX size={12} />
  ) : warns.length > 0 ? (
    <IcAlert size={12} />
  ) : (
    <IcCheck size={12} />
  );
  const heading = blocked
    ? `Host doesn't meet ${subject}'s requirements`
    : warns.length > 0
    ? "Host meets minimums. Raise resources for headroom."
    : `Host is ready for ${subject}`;
  if (!blocked && warns.length === 0) {
    return (
      <div
        style={{
          padding: "6px 10px",
          background: `${tint(W.ok, 8)}`,
          color: W.ok,
          border: `1px solid ${tint(W.ok, 27)}`,
          borderRadius: 2,
          fontSize: fs.label,
          fontFamily: wMono,
        }}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
          {headingIcon} {heading} · {state.report.summary}
        </span>
      </div>
    );
  }
  return (
    <div
      role={blocked ? "alert" : undefined}
      style={{
        padding: "10px 12px",
        background: tint(accent, 6),
        border: `1px solid ${accent}`,
        borderRadius: R.control,
        fontSize: fs.meta,
      }}
    >
      <div
        style={{
          color: accent,
          fontWeight: 600,
          marginBottom: 6,
          display: "flex",
          alignItems: "center",
          gap: 6,
        }}
      >
        {headingIcon} {heading}
      </div>
      {state.report.summary && (
        <div style={{ color: W.text2, marginBottom: 8, fontSize: fs.label }}>
          {state.report.summary}
        </div>
      )}
      {[...fails, ...warns].map(({ section, check }, i) => (
        <div
          key={`${section}-${check.label}-${i}`}
          style={{
            marginTop: 6,
            padding: "6px 8px",
            background: W.bg,
            border: `1px solid ${W.border}`,
            borderRadius: 2,
          }}
        >
          <div style={{ fontFamily: wMono, fontSize: fs.label }}>
            <span
              style={{
                color: check.result === "fail" ? W.err : W.warn,
                fontWeight: 600,
                marginRight: 6,
                display: "inline-flex",
                alignItems: "center",
                gap: 6,
              }}
            >
              {check.result === "fail" ? (
                <IcX size={12} />
              ) : (
                <IcAlert size={12} />
              )}{" "}
              {check.label}
            </span>
            <span style={{ color: W.dim }}>· {section}</span>
          </div>
          {check.detail && (
            <div
              style={{
                color: W.text2,
                fontSize: fs.label,
                marginTop: 3,
                fontFamily: wMono,
              }}
            >
              {check.detail}
            </div>
          )}
          {check.remediation && check.remediation.length > 0 && (
            <ul
              style={{
                margin: "4px 0 0 0",
                paddingLeft: 18,
                color: W.text2,
                fontSize: fs.label,
                lineHeight: 1.5,
              }}
            >
              {check.remediation.map((r: string, j: number) => (
                <li key={j}>{r}</li>
              ))}
            </ul>
          )}
        </div>
      ))}
    </div>
  );
}

const overlayStyle: React.CSSProperties = {
  position: "fixed",
  inset: 0,
  background: "rgba(0,0,0,0.6)",
  display: "flex",
  alignItems: "flex-start",
  justifyContent: "center",
  paddingTop: "8vh",
  zIndex: 100,
  fontFamily: wSans,
};

const modalStyle: React.CSSProperties = {
  width: "min(680px, 92vw)",
  background: W.surface,
  border: `1px solid ${W.border}`,
  borderRadius: R.dialog,
  boxShadow: "0 10px 32px rgba(0,0,0,0.24)",
  overflow: "hidden",
};
