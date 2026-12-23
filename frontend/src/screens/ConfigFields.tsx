import { useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from "react";
import {
  ApiError,
  type LocalNetConfigBuiltin,
  type LocalNetConfigChanges,
  type LocalNetConfigIssue,
  type LocalNetConfigPlan,
  fetchConfigBuiltins,
  planConfig,
} from "../api";
import { Button } from "../components/Button";
import { FileDropZone } from "../components/FileDropZone";
import { shellArgument } from "../shellArgument";
import { W, wMono, R, fs, tint } from "../tokens";
import { CliEquivalent, Field, OptionToggle, inputStyle } from "./CreateFormFields";
import { withExistingInstance } from "./remediation";

const MAX_CONFIG_BYTES = 256 * 1024;
const CHECK_DELAY_MS = 400;
export const ABSOLUTE = /^(\/|[A-Za-z]:[\\/])/;
const OWN_PACKAGES = /(?:^|[{,])\s*["']?packages["']?\s*:(?!\s*["']?project\b)/m;
const OWN_NAME = /^["']?name["']?[ \t]*:[ \t]*(["']?)([a-z0-9-]+)\1[ \t]*(?:#.*)?$/m;

export interface ConfigDraft {
  yaml: string;
  file: { name: string; yaml: string } | null;
  baseDir: string;
  ignoreRemote: boolean;
  nodesOnly: boolean;
}

export const emptyConfigDraft: ConfigDraft = {
  yaml: "",
  file: null,
  baseDir: "",
  ignoreRemote: false,
  nodesOnly: false,
};

export type ConfigCheck =
  | { kind: "idle" }
  | { kind: "checking" }
  | {
      kind: "ok";
      plan: LocalNetConfigPlan;
      warnings: LocalNetConfigIssue[];
      remote?: LocalNetConfigIssue;
      changes?: LocalNetConfigChanges;
    }
  | { kind: "invalid"; issues: LocalNetConfigIssue[] }
  | { kind: "folder" }
  | { kind: "err"; message: string };

export interface ConfigState {
  builtins: LocalNetConfigBuiltin[];
  check: ConfigCheck;
  nameInFile: string;
  relativePath: string;
  checkAgain: () => void;
  checkOther: () => void;
}

function isRemote(issue: LocalNetConfigIssue): boolean {
  return issue.code === "remote" && issue.severity === "warning";
}

function useBuiltins(enabled: boolean): LocalNetConfigBuiltin[] {
  const [builtins, setBuiltins] = useState<LocalNetConfigBuiltin[]>([]);
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    fetchConfigBuiltins().then(
      (r) => {
        if (!cancelled) setBuiltins(r.builtins);
      },
      () => undefined,
    );
    return () => {
      cancelled = true;
    };
  }, [enabled]);
  return builtins;
}

export function unusedName(name: string, taken: string[]): string {
  const stem = name.slice(0, 50);
  let n = 2;
  while (taken.includes(`${stem}-${n}`)) n++;
  return `${stem}-${n}`;
}

export function useConfigCheck(draft: ConfigDraft, instance: string, enabled: boolean): ConfigState {
  const builtins = useBuiltins(enabled);
  const [check, setCheck] = useState<ConfigCheck>({ kind: "idle" });
  const [plannedName, setPlannedName] = useState("");
  const [relativePath, setRelativePath] = useState("");
  const [round, setRound] = useState(0);
  const answered = useRef<{ yaml: string; baseDir: string; instance: string } | null>(null);
  const { yaml } = draft;
  const baseDir = draft.baseDir.trim();

  useEffect(() => {
    if (yaml.trim() === "") {
      answered.current = null;
      setCheck((c) => (c.kind === "idle" ? c : { kind: "idle" }));
      setRelativePath("");
      return;
    }
    if (!enabled) return;
    const last = answered.current;
    const sameText = last?.yaml === yaml && last.baseDir === baseDir;
    if (sameText && last.instance === instance) return;
    const fail = (failure: ConfigCheck) => {
      answered.current = null;
      setCheck(failure);
    };
    if (baseDir && !ABSOLUTE.test(baseDir)) {
      fail({ kind: "folder" });
      return;
    }
    if (!sameText) {
      answered.current = null;
      setCheck({ kind: "checking" });
    }
    let cancelled = false;
    const timer = setTimeout(() => {
      planConfig({ yaml, ...(baseDir ? { base_dir: baseDir } : {}), ...(instance ? { instance } : {}) }).then(
        ({ valid, plan, issues, changes }) => {
          if (cancelled) return;
          answered.current = { yaml, baseDir, instance };
          if (!valid || !plan) {
            setCheck({ kind: "invalid", issues });
            return;
          }
          setCheck({
            kind: "ok",
            plan,
            warnings: issues.filter((i) => !isRemote(i)),
            remote: issues.find(isRemote),
            changes,
          });
          if (!instance) setPlannedName(plan.instance ?? "");
          if (!baseDir) setRelativePath(plan.packages.find((p) => !ABSOLUTE.test(p.path))?.path ?? "");
        },
        (e: unknown) => {
          if (cancelled) return;
          fail({ kind: "err", message: e instanceof ApiError ? e.message : "The file could not be checked." });
        },
      );
    }, CHECK_DELAY_MS);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [yaml, baseDir, instance, enabled, round]);

  function checkAgain() {
    answered.current = null;
    setRound((n) => n + 1);
  }

  function checkOther() {
    setPlannedName("");
    setRelativePath("");
    checkAgain();
  }

  return {
    builtins,
    check,
    nameInFile: OWN_NAME.exec(yaml)?.[2] ?? plannedName,
    relativePath,
    checkAgain,
    checkOther,
  };
}

export function configReady(draft: ConfigDraft, { check, relativePath }: ConfigState): boolean {
  return (
    check.kind === "ok" &&
    (!check.remote || draft.ignoreRemote) &&
    (relativePath === "" || draft.baseDir.trim() !== "")
  );
}

export function configRequest(draft: ConfigDraft, { check }: ConfigState) {
  const baseDir = draft.baseDir.trim();
  return {
    config_yaml: draft.yaml,
    ...(baseDir ? { config_base_dir: baseDir } : {}),
    ...(check.kind === "ok" && check.remote ? { ignore_remote: true } : {}),
    ...(draft.nodesOnly ? { skip_provision: true } : {}),
  };
}

function fileOf({ file, baseDir }: ConfigDraft): string {
  const name = file?.name ?? "localnet.yaml";
  const dir = baseDir.trim() || ".";
  const separator = dir.includes("\\") ? "\\" : "/";
  return dir.endsWith(separator) ? dir + name : dir + separator + name;
}

function builtinOf({ yaml }: ConfigDraft, { builtins }: ConfigState): string | undefined {
  return builtins.find((b) => b.yaml === yaml)?.name;
}

export function fileArgument(draft: ConfigDraft, state: ConfigState): string {
  return draft.yaml.trim() ? (builtinOf(draft, state) ?? shellArgument(fileOf(draft))) : "<file>";
}

export function configCommand(name: string, draft: ConfigDraft, state: ConfigState): string {
  return [
    `dpm localnet up ${name.trim() || "<name>"} --file ${fileArgument(draft, state)}`,
    ...(state.check.kind === "ok" && state.check.remote ? ["--ignore-remote"] : []),
    ...(draft.nodesOnly ? ["--skip-provision"] : []),
  ].join(" ");
}

function commandNotes(draft: ConfigDraft, state: ConfigState, existing: string | null): string[] {
  const { check } = state;
  const notes: string[] = [];
  if (draft.yaml.trim() && draft.file?.yaml !== draft.yaml && !builtinOf(draft, state)) {
    notes.push(`Save the text above as ${fileOf(draft)} first.`);
  }
  const first = check.kind === "ok" ? check.plan.packages[0] : undefined;
  if (first?.source === "project" && !OWN_PACKAGES.test(draft.yaml)) {
    notes.push(`Run it in ${first.path}: the package is the Daml project of the folder it runs in.`);
  }
  if (existing) notes.push(withExistingInstance(existing, "this command"));
  return notes;
}

export function ConfigCommand({
  command,
  draft,
  state,
  existing,
}: {
  command: string;
  draft: ConfigDraft;
  state: ConfigState;
  existing: string | null;
}) {
  const notes = commandNotes(draft, state, existing);
  return (
    <div>
      <CliEquivalent>{command}</CliEquivalent>
      {notes.map((note) => (
        <div key={note} style={{ color: W.dim, fontSize: fs.label, marginTop: 4, overflowWrap: "anywhere" }}>
          {note}
        </div>
      ))}
    </div>
  );
}

export function ConfigEditor({
  draft,
  state,
  label,
  hint,
  fixFirst,
  offerBuiltins = false,
  onChange,
  onLoad,
  children,
}: {
  draft: ConfigDraft;
  state: ConfigState;
  label: string;
  hint: ReactNode;
  fixFirst: string;
  offerBuiltins?: boolean;
  onChange: (change: Partial<ConfigDraft>) => void;
  onLoad: (loaded: Pick<ConfigDraft, "yaml" | "file">) => void;
  children?: ReactNode;
}) {
  const [fileProblem, setFileProblem] = useState<string | null>(null);
  const problem = useId();
  const resultRef = useRef<HTMLDivElement>(null);
  const reads = useRef(0);
  const { check, relativePath } = state;
  const builtins = offerBuiltins ? state.builtins : [];
  const file = draft.file?.name;

  useEffect(
    () => () => {
      reads.current++;
    },
    [],
  );

  function load(yaml: string, name?: string) {
    reads.current++;
    setFileProblem(null);
    onLoad({ yaml, file: name ? { name, yaml } : null });
    state.checkOther();
  }

  function edit(yaml: string) {
    reads.current++;
    setFileProblem(null);
    onChange({ yaml });
  }

  function openFile(chosen: File) {
    const read = ++reads.current;
    if (chosen.size > MAX_CONFIG_BYTES) {
      setFileProblem(`${chosen.name} is ${Math.ceil(chosen.size / 1024)} KiB; LocalNet config files are limited to 256 KiB.`);
      return;
    }
    chosen.text().then(
      (yaml) => {
        if (read !== reads.current) return;
        if (yaml.trim()) load(yaml, chosen.name);
        else setFileProblem(`${chosen.name} is empty.`);
      },
      () => {
        if (read === reads.current) setFileProblem(`${chosen.name} could not be read. Choose it again.`);
      },
    );
  }

  function checkAgain() {
    resultRef.current?.focus();
    state.checkAgain();
  }

  return (
    <>
      <Field
        as="div"
        label={label}
        hint={hint}
        error={fileProblem && <span role="alert">{fileProblem}</span>}
      >
        <FileDropZone
          label={file ? `${file} is chosen, drop or choose another config file` : "Drop a config file here or click to choose"}
          accept=".yaml,.yml,application/yaml,text/yaml"
          onFile={openFile}
        >
          <div style={{ color: W.text2, marginBottom: 4, fontSize: fs.meta, fontFamily: file ? wMono : undefined, overflowWrap: "anywhere" }}>
            {file ?? "Drop a localnet.yaml here or click to choose"}
          </div>
          <div style={{ fontSize: fs.label, color: W.dim }}>
            {file ? "drop another file or click to replace it" : draft.yaml.trim() ? "it replaces the text below" : "or paste its text below"}
          </div>
        </FileDropZone>
        {builtins.length > 0 && (
          <div
            role="group"
            aria-label="Built-in configs"
            style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 6, marginTop: 8, fontSize: fs.meta, color: W.dim }}
          >
            <span>Built-in configs</span>
            {builtins.map((b) => (
              <Button key={b.name} onClick={() => load(b.yaml)}>
                {b.name}
              </Button>
            ))}
          </div>
        )}
        <textarea
          aria-label="LocalNet config YAML"
          aria-invalid={check.kind === "invalid" || undefined}
          aria-describedby={check.kind === "invalid" ? problem : undefined}
          value={draft.yaml}
          onChange={(e) => edit(e.target.value)}
          placeholder={"version: 1\nvalidators:\n  - name: alpha"}
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          rows={12}
          style={editorStyle}
        />
      </Field>

      {(relativePath !== "" || draft.baseDir !== "") && (
        <Field
          label="Folder of the file"
          hint="an absolute path on the machine that runs DevKit · relative paths in the file start from it"
          error={
            relativePath !== "" && draft.baseDir.trim() === "" && (
              <span role="alert">
                {relativePath} is a relative path, and the browser does not tell DevKit where the file is. Enter the
                folder of the file.
              </span>
            )
          }
        >
          <input
            value={draft.baseDir}
            onChange={(e) => onChange({ baseDir: e.target.value })}
            placeholder="/path/to/the/folder/of/localnet.yaml"
            style={inputStyle}
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
      )}

      {check.kind !== "idle" && (
        <div ref={resultRef} tabIndex={-1} style={{ outline: "none" }}>
          <CheckResult check={check} fixFirst={fixFirst} problemId={problem} onAgain={checkAgain}>
            {children}
          </CheckResult>
        </div>
      )}
    </>
  );
}

export function ConfigFields({
  draft,
  onChange,
  onOtherFile,
  state,
}: {
  draft: ConfigDraft;
  onChange: (change: Partial<ConfigDraft>) => void;
  onOtherFile: () => void;
  state: ConfigState;
}) {
  const { check } = state;
  return (
    <>
      <ConfigEditor
        draft={draft}
        state={state}
        label="LocalNet config"
        hint="the file decides the Splice version, the validators, the synchronizers and what is created on them"
        fixFirst="Fix the file before creating the instance"
        offerBuiltins
        onChange={onChange}
        onLoad={(loaded) => {
          onOtherFile();
          onChange({ ...loaded, baseDir: "", ignoreRemote: false });
        }}
      />

      {check.kind === "ok" && check.remote && (
        <OptionToggle
          label="Start it on this machine"
          badge="remote block"
          checked={draft.ignoreRemote}
          onChange={(ignoreRemote) => onChange({ ignoreRemote })}
          warning={
            !draft.ignoreRemote &&
            "DevKit creates this LocalNet once you tick this, or once you take the remote block out of the file."
          }
        >
          The <code style={{ fontFamily: wMono }}>remote</code> block of the file
          {check.remote.line > 0 && ` (line ${check.remote.line})`} names another host. DevKit starts a LocalNet on
          this machine only and does not connect to that host. Ticked, it ignores the block and starts the LocalNet
          here, and the instance keeps that choice. Equivalent to{" "}
          <code style={{ fontFamily: wMono }}>--ignore-remote</code> on the CLI.
        </OptionToggle>
      )}
    </>
  );
}

export function NodesOnlyToggle({
  draft,
  onChange,
}: {
  draft: ConfigDraft;
  onChange: (change: Partial<ConfigDraft>) => void;
}) {
  return (
    <OptionToggle
      label="Start the nodes only"
      badge="no provisioning"
      checked={draft.nodesOnly}
      onChange={(nodesOnly) => onChange({ nodesOnly })}
    >
      Leaves out the parties, users, wallets, Amulet balances and packages of the file. The next{" "}
      <code style={{ fontFamily: wMono }}>dpm localnet up</code> creates them. Equivalent to{" "}
      <code style={{ fontFamily: wMono }}>--skip-provision</code> on the CLI.
    </OptionToggle>
  );
}

function CheckResult({
  check,
  fixFirst,
  problemId,
  onAgain,
  children,
}: {
  check: Exclude<ConfigCheck, { kind: "idle" }>;
  fixFirst: string;
  problemId: string;
  onAgain: () => void;
  children?: ReactNode;
}) {
  switch (check.kind) {
    case "checking":
      return <div style={{ ...noteStyle(W.border), color: W.dim }}>Checking the file…</div>;
    case "folder":
      return (
        <div style={{ ...noteStyle(W.errBorder), background: W.errBg }}>
          <div role="alert" style={{ color: W.err }}>
            The folder of the file must be an absolute path.
          </div>
        </div>
      );
    case "err":
      return (
        <div style={{ ...noteStyle(W.errBorder), background: W.errBg }}>
          <div role="alert" style={{ color: W.err }}>
            {check.message}
          </div>
          <CheckAgain onClick={onAgain} />
        </div>
      );
    case "invalid":
      return (
        <div style={{ ...noteStyle(W.errBorder), background: W.errBg }}>
          <div id={problemId} role="alert">
            <div style={{ color: W.err, fontWeight: 600, marginBottom: 4 }}>{fixFirst}</div>
            <IssueList issues={check.issues} />
          </div>
          <CheckAgain onClick={onAgain} />
        </div>
      );
    case "ok":
      return (
        <div role="status" style={{ ...noteStyle(W.okBorder), background: tint(W.ok, 6) }}>
          <PlanSummary plan={check.plan} />
          {check.warnings.length > 0 && (
            <div style={{ marginTop: 8 }}>
              <IssueList issues={check.warnings} />
            </div>
          )}
          {children}
        </div>
      );
  }
}

function CheckAgain({ onClick }: { onClick: () => void }) {
  return (
    <div style={{ marginTop: 8 }}>
      <Button onClick={onClick}>Check again</Button>
    </div>
  );
}

function IssueList({ issues }: { issues: LocalNetConfigIssue[] }) {
  return (
    <ul style={{ margin: 0, padding: 0, listStyle: "none", display: "flex", flexDirection: "column", gap: 2 }}>
      {issues.map((i) => (
        <li
          key={`${i.line}:${i.column}:${i.path}:${i.code}:${i.message}`}
          style={{ fontSize: fs.label, color: i.severity === "error" ? W.err : W.warn, overflowWrap: "anywhere", whiteSpace: "pre-wrap" }}
        >
          {i.line > 0 && (
            <>
              <span style={{ fontFamily: wMono }}>
                line {i.line}:{i.column}
              </span>{" "}
            </>
          )}
          {i.severity}: {i.path ? `${i.path}: ` : ""}
          {i.message}
        </li>
      ))}
    </ul>
  );
}

interface OnNode {
  node: string;
  name: string;
}

function distinct(items: OnNode[]): OnNode[] {
  return items.filter((a, at) => items.findIndex((b) => b.node === a.node && b.name === a.name) === at);
}

function partiesOf(plan: LocalNetConfigPlan): OnNode[] {
  return distinct([
    ...plan.parties.map((p) => ({ node: p.node, name: p.hint })),
    ...plan.users.flatMap((u) =>
      [u.primary_party ?? "", ...u.parties.map((p) => p.hint)]
        .filter((hint) => hint !== "")
        .map((name) => ({ node: u.node, name })),
    ),
  ]);
}

function walletsOf(plan: LocalNetConfigPlan): OnNode[] {
  const holders = plan.users.filter((u) => u.primary_party);
  return distinct([
    ...holders.map((u) => ({ node: u.node, name: u.id })),
    ...plan.parties
      .filter((p) => p.amulets && !holders.some((u) => u.node === p.node && u.primary_party === p.hint))
      .map((p) => ({ node: p.node, name: p.hint })),
  ]);
}

function gigabytes(bytes: number): string {
  return `${(Math.ceil(bytes / 1e8) / 10).toFixed(1)} GB`;
}

function counted(names: string[]): string {
  return names.length === 0 ? "none" : `${names.length} · ${names.join(", ")}`;
}

function onNodes(items: OnNode[]): string {
  return counted(items.map(({ node, name }) => `${name} on ${node}`));
}

function memoryOf({ memory }: LocalNetConfigPlan): string {
  const least = Math.max(memory.min_bytes, memory.base_min_bytes);
  const recommended = Math.max(memory.recommended_bytes, memory.base_recommended_bytes);
  return `Docker needs at least ${gigabytes(least)}, ${gigabytes(recommended)} recommended`;
}

function PlanSummary({ plan }: { plan: LocalNetConfigPlan }) {
  const rows: [string, string][] = [
    ["Splice", plan.splice_version],
    ["Validators", counted(plan.nodes.filter((n) => n.kind === "validator").map((n) => n.name))],
    ["Synchronizers", counted(plan.synchronizers.map((s) => s.alias))],
    ["Parties", onNodes(partiesOf(plan))],
    ["Users", onNodes(plan.users.map((u) => ({ node: u.node, name: u.id })))],
    ["Wallets", onNodes(walletsOf(plan))],
    ["Packages", counted(plan.packages.map((p) => p.name))],
    ["Memory", memoryOf(plan)],
  ];
  return (
    <dl style={{ margin: 0, display: "grid", gridTemplateColumns: "auto minmax(0, 1fr)", columnGap: 12, rowGap: 2 }}>
      {rows.map(([term, value]) => (
        <Row key={term} term={term}>
          {value}
        </Row>
      ))}
    </dl>
  );
}

function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <>
      <dt style={{ color: W.dim }}>{term}</dt>
      <dd style={{ margin: 0, color: W.text, overflowWrap: "anywhere" }}>{children}</dd>
    </>
  );
}

const editorStyle: CSSProperties = {
  display: "block",
  width: "100%",
  boxSizing: "border-box",
  marginTop: 8,
  resize: "vertical",
  overflow: "auto",
  whiteSpace: "pre",
  fontFamily: wMono,
  fontSize: fs.meta,
  lineHeight: 1.5,
  padding: "8px 10px",
  background: W.bg,
  color: W.text,
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
  tabSize: 2,
};

export const noteStyle = (borderColor: string): CSSProperties => ({
  padding: "8px 10px",
  border: `1px solid ${borderColor}`,
  borderRadius: R.control,
  fontSize: fs.meta,
});
