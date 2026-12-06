import { useEffect, useRef, useState, type CSSProperties } from "react";
import {
  ApiError,
  type TopologyBuiltin,
  type TopologyChanges,
  type TopologyIssue,
  type TopologyPlan,
  fetchTopologyBuiltins,
  planTopology,
} from "../api";
import { W, wMono, R, fs, tint } from "../tokens";

export interface TopologyDraft {
  yaml: string;
  fileName: string;
  baseDir: string;
  provision: boolean;
  verify: boolean;
  ignoreRemote: boolean;
}

export const emptyTopologyDraft: TopologyDraft = { yaml: "", fileName: "", baseDir: "", provision: true, verify: true, ignoreRemote: false };

export type TopologyCheck =
  | { kind: "idle" }
  | { kind: "checking" }
  | { kind: "ok"; plan: TopologyPlan; warnings: TopologyIssue[]; changes?: TopologyChanges }
  | { kind: "invalid"; issues: TopologyIssue[] }
  | { kind: "err"; message: string };

export function remoteHostIssue(check: TopologyCheck): TopologyIssue | undefined {
  return check.kind === "ok" ? check.warnings.find((i) => i.code === "remote") : undefined;
}

export function ignoresRemote(draft: TopologyDraft, check: TopologyCheck): boolean {
  return draft.ignoreRemote && remoteHostIssue(check) !== undefined;
}

const ABSOLUTE = /^(\/|[A-Za-z]:[\\/])/;

export function useTopologyCheck(draft: TopologyDraft, enabled: boolean, delayMs = 400, instance?: string): TopologyCheck {
  const [check, setCheck] = useState<TopologyCheck>({ kind: "idle" });
  useEffect(() => {
    if (!enabled || draft.yaml.trim() === "") {
      setCheck({ kind: "idle" });
      return;
    }
    const baseDir = draft.baseDir.trim();
    if (baseDir && !ABSOLUTE.test(baseDir)) {
      setCheck({ kind: "err", message: "The project folder must be an absolute path." });
      return;
    }
    let cancelled = false;
    setCheck({ kind: "checking" });
    const timer = setTimeout(() => {
      planTopology({ yaml: draft.yaml, ...(baseDir ? { base_dir: baseDir } : {}), ...(instance ? { instance } : {}) }).then(
        (r) => {
          if (cancelled) return;
          if (r.valid && r.plan) {
            setCheck({ kind: "ok", plan: r.plan, warnings: r.issues.filter((i) => i.severity !== "error"), ...(r.changes ? { changes: r.changes } : {}) });
          } else {
            setCheck({ kind: "invalid", issues: r.issues });
          }
        },
        (e: unknown) => {
          if (!cancelled) setCheck({ kind: "err", message: e instanceof ApiError ? e.message : "The file could not be checked." });
        },
      );
    }, delayMs);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [draft.yaml, draft.baseDir, enabled, delayMs, instance]);
  return check;
}

export function TopologyFields({
  draft,
  onChange,
  check,
}: {
  draft: TopologyDraft;
  onChange: (d: TopologyDraft) => void;
  check: TopologyCheck;
}) {
  const [builtins, setBuiltins] = useState<TopologyBuiltin[]>([]);
  const fileRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    let cancelled = false;
    fetchTopologyBuiltins().then(
      (r) => {
        if (!cancelled) setBuiltins(r.builtins);
      },
      () => undefined,
    );
    return () => {
      cancelled = true;
    };
  }, []);

  function openFile(file: File | undefined) {
    if (!file) return;
    file.text().then((yaml) => onChange({ ...draft, yaml, fileName: file.name }));
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
      <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 6, fontSize: fs.meta, color: W.text2 }}>
        <span>Start from</span>
        {builtins.map((b) => (
          <button key={b.name} type="button" style={chipStyle} onClick={() => onChange({ ...draft, yaml: b.yaml, fileName: `builtin:${b.name}` })}>
            {b.name}
          </button>
        ))}
        <button type="button" style={chipStyle} onClick={() => fileRef.current?.click()}>
          Open a file…
        </button>
        <input
          ref={fileRef}
          type="file"
          accept=".yaml,.yml,application/yaml,text/yaml"
          aria-label="Topology file"
          style={{ display: "none" }}
          onChange={(e) => {
            openFile(e.target.files?.[0]);
            e.target.value = "";
          }}
        />
        {draft.fileName && <span style={{ fontFamily: wMono, color: W.dim }}>{draft.fileName}</span>}
      </div>

      <textarea
        aria-label="Topology YAML"
        value={draft.yaml}
        onChange={(e) => onChange({ ...draft, yaml: e.target.value })}
        placeholder={"version: 1\nspliceVersion: 0.10.4\nvalidators:\n  - name: alpha"}
        spellCheck={false}
        rows={12}
        style={editorStyle}
      />

      <label style={{ display: "flex", flexDirection: "column", gap: 4, fontSize: fs.meta, color: W.text2 }}>
        <span style={{ fontWeight: 600, color: W.text }}>Project folder</span>
        <input
          value={draft.baseDir}
          onChange={(e) => onChange({ ...draft, baseDir: e.target.value })}
          placeholder="/path/to/the/folder/of/localnet.yaml"
          spellCheck={false}
          autoComplete="off"
          style={inputStyle}
        />
        <span style={{ color: W.dim, fontSize: fs.label }}>
          Absolute path on this machine. Packages listed by relative path are found from here.
        </span>
      </label>

      <CheckResult check={check} />

      {remoteHostIssue(check) && (
        <label style={optionStyle}>
          <input type="checkbox" checked={draft.ignoreRemote} onChange={(e) => onChange({ ...draft, ignoreRemote: e.target.checked })} />
          <span>Start it on this machine: this machine is the host in the file's remote block</span>
        </label>
      )}

      <label style={optionStyle}>
        <input type="checkbox" checked={draft.provision} onChange={(e) => onChange({ ...draft, provision: e.target.checked })} />
        <span>Provision the parties, users, wallets, funding and packages the file declares</span>
      </label>
      <label style={optionStyle}>
        <input type="checkbox" checked={draft.verify} onChange={(e) => onChange({ ...draft, verify: e.target.checked })} />
        <span>Verify the running instance against the file when it is up</span>
      </label>
    </div>
  );
}

function CheckResult({ check }: { check: TopologyCheck }) {
  switch (check.kind) {
    case "idle":
      return null;
    case "checking":
      return <div style={{ ...noteStyle, color: W.dim }}>Checking the file…</div>;
    case "err":
      return (
        <div role="alert" style={{ ...noteStyle, color: W.err, borderColor: W.errBorder, background: W.errBg }}>
          {check.message}
        </div>
      );
    case "invalid":
      return (
        <div role="alert" style={{ ...noteStyle, borderColor: W.errBorder, background: W.errBg }}>
          <div style={{ color: W.err, fontWeight: 600, marginBottom: 4 }}>Fix the file before creating the instance</div>
          <IssueList issues={check.issues} />
        </div>
      );
    case "ok":
      return (
        <div role="status" style={{ ...noteStyle, borderColor: W.okBorder, background: tint(W.ok, 6) }}>
          <PlanSummary plan={check.plan} />
          {check.warnings.length > 0 && <IssueList issues={check.warnings} />}
        </div>
      );
  }
}

export function IssueList({ issues }: { issues: TopologyIssue[] }) {
  return (
    <ul style={{ margin: 0, padding: 0, listStyle: "none", display: "flex", flexDirection: "column", gap: 2 }}>
      {issues.map((i) => (
        <li key={`${i.line}:${i.column}:${i.code}:${i.message}`} style={{ fontSize: fs.label, color: i.severity === "error" ? W.err : W.warn }}>
          {i.line > 0 && (
            <>
              <span style={{ fontFamily: wMono }}>
                {i.line}:{i.column}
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

function gb(bytes: number): string {
  return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
}

function count(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

export function PlanSummary({ plan }: { plan: TopologyPlan }) {
  const validators = plan.nodes.filter((n) => n.kind === "validator");
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 2, fontSize: fs.meta, color: W.text2 }}>
      <span style={{ color: W.text }}>
        Splice {plan.splice_version} · {count(validators.length, "validator", "validators")} (
        {validators.map((n) => n.name).join(", ")}) · {count(plan.synchronizers.length, "synchronizer", "synchronizers")} (
        {plan.synchronizers.map((s) => s.alias).join(", ")})
      </span>
      <span>
        {count(plan.parties.length, "party", "parties")} · {count(plan.users.length, "user", "users")} ·{" "}
        {count(plan.packages.length, "package", "packages")} · needs {gb(plan.memory.min_bytes)} of Docker memory,{" "}
        {gb(plan.memory.recommended_bytes)} recommended
      </span>
    </div>
  );
}

export function topologyCliFlags(draft: TopologyDraft): string {
  const source = draft.fileName.startsWith("builtin:") ? draft.fileName.slice("builtin:".length) : draft.fileName || "<file>";
  return ` --topology ${source}${draft.provision ? "" : " --skip-provision"}${draft.verify ? "" : " --skip-verify"}${draft.ignoreRemote ? " --ignore-remote" : ""}`;
}

const chipStyle: CSSProperties = {
  appearance: "none",
  background: W.surface2,
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
  padding: "3px 9px",
  fontFamily: wMono,
  fontSize: fs.meta,
  color: W.brandText,
  cursor: "pointer",
};

const editorStyle: CSSProperties = {
  width: "100%",
  boxSizing: "border-box",
  resize: "vertical",
  fontFamily: wMono,
  fontSize: fs.meta,
  lineHeight: 1.5,
  padding: "8px 10px",
  background: W.inset,
  color: W.text,
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
  tabSize: 2,
};

const inputStyle: CSSProperties = {
  fontFamily: wMono,
  fontSize: fs.meta,
  padding: "6px 8px",
  background: W.surface,
  color: W.text,
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
};

const noteStyle: CSSProperties = {
  padding: "8px 10px",
  border: `1px solid ${W.border}`,
  borderRadius: R.control,
  fontSize: fs.meta,
};

const optionStyle: CSSProperties = {
  display: "flex",
  alignItems: "center",
  gap: 8,
  fontSize: fs.meta,
  color: W.text2,
};
