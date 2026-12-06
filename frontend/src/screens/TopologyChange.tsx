import { useEffect, useRef, useState, type CSSProperties } from "react";
import { ApiError, type TopologyChanges, applyTopology, exportTopology } from "../api";
import { Button } from "../components/Button";
import { W, wMono, R, fs } from "../tokens";
import { IssueList, PlanSummary, emptyTopologyDraft, useTopologyCheck, type TopologyCheck, type TopologyDraft } from "./TopologyFields";
import { useCreateProgress, type ProgressState } from "./useCreateProgress";

export type ApplyAction = "apply" | "restart" | "recreate";

export const PROVISION_PHASES = ["parties", "users", "wallets", "funding", "packages", "vetting"] as const;

export function applyActionFor(changes: TopologyChanges): ApplyAction {
  if (changes.class === "recreate") return "recreate";
  if (changes.basis === "inferred" || changes.class === "restart") return "restart";
  return "apply";
}

export function applyCommand(name: string, action: ApplyAction, phase = ""): string {
  switch (action) {
    case "apply":
      return `dpm localnet topology apply ${name} -f <file>${phase ? ` --phase ${phase}` : ""}`;
    case "restart":
      return `dpm localnet up ${name} -f <file> --apply-restart`;
    case "recreate":
      return `dpm localnet up ${name} -f <file> --recreate`;
  }
}

function folderOf(source?: string): string {
  if (!source || !/^(\/|[A-Za-z]:[\\/])/.test(source)) return "";
  return source.replace(/[\\/][^\\/]*$/, "") || "/";
}

function message(e: unknown): string {
  return e instanceof ApiError ? e.message : String(e);
}

function saveFile(name: string, yaml: string) {
  const url = URL.createObjectURL(new Blob([yaml], { type: "application/yaml" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = `${name}.yaml`;
  a.click();
  URL.revokeObjectURL(url);
}

export function TopologyChange({
  name,
  running,
  source,
  topology = false,
  onApplied,
}: {
  name: string;
  running: boolean;
  source?: string;
  topology?: boolean;
  onApplied: () => void;
}) {
  const [draft, setDraft] = useState<TopologyDraft | null>(null);
  const [phase, setPhase] = useState("");
  const [error, setError] = useState<string>();
  const [confirmed, setConfirmed] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [eventsUrl, setEventsUrl] = useState<string | null>(null);
  const check = useTopologyCheck(draft ?? emptyTopologyDraft, draft !== null, 400, name);
  const progress = useCreateProgress(eventsUrl);
  const reported = useRef<string | null>(null);

  useEffect(() => {
    if (progress.banner.kind === "done" && eventsUrl && reported.current !== eventsUrl) {
      reported.current = eventsUrl;
      onApplied();
    }
  }, [progress.banner.kind, eventsUrl, onApplied]);

  const changes = check.kind === "ok" ? check.changes : undefined;
  const action = changes ? applyActionFor(changes) : "apply";
  const pending = changes ? changes.class !== "none" : false;
  const rerun = topology && action === "apply" && changes !== undefined && !pending ? phase : "";
  useEffect(() => setConfirmed(false), [action]);

  async function download() {
    setError(undefined);
    try {
      saveFile(name, (await exportTopology(name)).yaml);
    } catch (e) {
      setError(`The topology file could not be exported: ${message(e)}`);
    }
  }

  async function edit() {
    setError(undefined);
    try {
      const exported = await exportTopology(name);
      setDraft({ ...emptyTopologyDraft, yaml: exported.yaml, baseDir: folderOf(source) });
    } catch (e) {
      setError(`The topology file could not be exported: ${message(e)}`);
    }
  }

  const busy = submitting || (eventsUrl !== null && progress.banner.kind === "running");
  const blocked = action === "apply" && !running;
  const canApply = changes !== undefined && !blocked && (action === "apply" || confirmed) && !busy;

  async function apply() {
    if (!draft || !canApply) return;
    setSubmitting(true);
    setError(undefined);
    const baseDir = draft.baseDir.trim();
    try {
      const accepted = await applyTopology(name, {
        yaml: draft.yaml,
        ...(baseDir ? { base_dir: baseDir } : {}),
        ...(rerun ? { phase: rerun } : {}),
        ...(action === "restart" ? { apply_restart: true } : {}),
        ...(action === "recreate" ? { recreate: true } : {}),
      });
      setEventsUrl(accepted.events_url);
    } catch (e) {
      setError(`The topology could not be applied: ${message(e)}`);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <section style={cardStyle} aria-label="Topology file">
      <div style={headerStyle}>
        <span style={{ fontSize: fs.lead, fontWeight: 600, color: W.text }}>Topology file</span>
        <span style={{ fontSize: fs.meta, color: W.dim }}>Change it to apply new parties, users, packages or validators</span>
        <span style={{ marginLeft: "auto", display: "flex", gap: 6 }}>
          <Button onClick={download}>Download YAML</Button>
          {draft === null && <Button onClick={edit}>Change the topology…</Button>}
        </span>
      </div>
      {error && (
        <div role="alert" style={{ padding: "8px 14px", color: W.err, fontSize: fs.meta }}>
          {error}
        </div>
      )}
      {draft !== null && (
        <div style={{ display: "flex", flexDirection: "column", gap: 10, padding: "0 14px 12px" }}>
          <textarea
            aria-label="Topology YAML"
            value={draft.yaml}
            onChange={(e) => setDraft({ ...draft, yaml: e.target.value })}
            spellCheck={false}
            rows={12}
            style={editorStyle}
          />
          <label style={{ display: "flex", flexDirection: "column", gap: 4, fontSize: fs.meta, color: W.text2 }}>
            <span style={{ fontWeight: 600, color: W.text }}>Project folder</span>
            <input
              value={draft.baseDir}
              onChange={(e) => setDraft({ ...draft, baseDir: e.target.value })}
              placeholder="/path/to/the/folder/of/localnet.yaml"
              spellCheck={false}
              autoComplete="off"
              style={inputStyle}
            />
          </label>
          <PlanAgainst name={name} check={check} />
          {changes && (
            <ApplyControls
              name={name}
              action={action}
              pending={pending}
              running={running}
              phase={topology && !pending ? phase : undefined}
              onPhase={setPhase}
              confirmed={confirmed}
              onConfirm={setConfirmed}
              canApply={canApply}
              onApply={apply}
              onCancel={() => {
                setDraft(null);
                setEventsUrl(null);
              }}
            />
          )}
          {eventsUrl && <ApplyProgress progress={progress} />}
        </div>
      )}
      <div style={footerStyle}>{applyCommand(name, action, rerun)}</div>
    </section>
  );
}

function PlanAgainst({ name, check }: { name: string; check: TopologyCheck }) {
  switch (check.kind) {
    case "idle":
      return null;
    case "checking":
      return <div style={{ ...noteStyle, color: W.dim }}>Comparing the file with {name}…</div>;
    case "err":
      return (
        <div role="alert" style={{ ...noteStyle, color: W.err, borderColor: W.errBorder, background: W.errBg }}>
          {check.message}
        </div>
      );
    case "invalid":
      return (
        <div role="alert" style={{ ...noteStyle, borderColor: W.errBorder, background: W.errBg }}>
          <div style={{ color: W.err, fontWeight: 600, marginBottom: 4 }}>Fix the file before applying it</div>
          <IssueList issues={check.issues} />
        </div>
      );
    case "ok":
      return (
        <div role="status" style={noteStyle}>
          <PlanSummary plan={check.plan} />
          {check.warnings.length > 0 && <IssueList issues={check.warnings} />}
          {check.changes && <ChangeList name={name} changes={check.changes} />}
        </div>
      );
  }
}

function ChangeList({ name, changes }: { name: string; changes: TopologyChanges }) {
  const items = changes.items.filter((i) => i.class !== "none");
  if (items.length === 0) {
    return <div style={{ marginTop: 6, fontSize: fs.meta, color: W.text2 }}>No changes against {name}.</div>;
  }
  return (
    <ul aria-label="Changes" style={{ margin: "6px 0 0", padding: 0, listStyle: "none", display: "flex", flexDirection: "column", gap: 2 }}>
      {items.map((i) => (
        <li key={`${i.class}:${i.path}`} style={{ fontSize: fs.label, color: i.class === "provision" ? W.text2 : W.warn }}>
          <span style={{ fontFamily: wMono }}>{i.class}</span> {i.path}: {i.reason}
        </li>
      ))}
    </ul>
  );
}

function ApplyControls({
  name,
  action,
  pending,
  running,
  phase,
  onPhase,
  confirmed,
  onConfirm,
  canApply,
  onApply,
  onCancel,
}: {
  name: string;
  action: ApplyAction;
  pending: boolean;
  running: boolean;
  phase?: string;
  onPhase: (v: string) => void;
  confirmed: boolean;
  onConfirm: (v: boolean) => void;
  canApply: boolean;
  onApply: () => void;
  onCancel: () => void;
}) {
  const label = action === "recreate" ? "Recreate" : action === "restart" ? "Apply and restart" : pending ? "Apply" : phase ? "Run again" : "Apply again";
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
      {action === "apply" && phase !== undefined && (
        <label style={optionStyle}>
          <span>Provisioning</span>
          <select aria-label="Provisioning phase" value={phase} onChange={(e) => onPhase(e.target.value)} style={inputStyle}>
            <option value="">all phases</option>
            {PROVISION_PHASES.map((p) => (
              <option key={p} value={p}>
                only {p}
              </option>
            ))}
          </select>
        </label>
      )}
      {action === "apply" && !running && <div style={{ fontSize: fs.meta, color: W.text2 }}>Start {name} to apply these changes.</div>}
      {action === "restart" && (
        <label style={optionStyle}>
          <input type="checkbox" checked={confirmed} onChange={(e) => onConfirm(e.target.checked)} />
          <span>Recreate {name}'s containers to apply this file; the ledger data is kept</span>
        </label>
      )}
      {action === "recreate" && (
        <label style={{ ...optionStyle, color: W.err }}>
          <input type="checkbox" checked={confirmed} onChange={(e) => onConfirm(e.target.checked)} />
          <span>Delete {name}'s ledger data and create it again from this file</span>
        </label>
      )}
      <div style={{ display: "flex", gap: 8 }}>
        <Button variant={action === "recreate" ? "danger" : "primary"} disabled={!canApply} onClick={onApply}>
          {label}
        </Button>
        <Button onClick={onCancel}>Close</Button>
      </div>
    </div>
  );
}

function ApplyProgress({ progress }: { progress: ProgressState }) {
  const { banner } = progress;
  if (banner.kind === "done") {
    return (
      <div role="status" style={{ ...noteStyle, borderColor: W.okBorder, background: W.okBg, color: W.text }}>
        Applied and verified.
      </div>
    );
  }
  if (banner.kind === "failed") {
    return (
      <div role="alert" style={{ ...noteStyle, borderColor: W.errBorder, background: W.errBg }}>
        <div style={{ color: W.err, fontWeight: 600 }}>{banner.summary ?? "The topology could not be applied"}</div>
        {banner.cause && <pre style={{ margin: "4px 0 0", whiteSpace: "pre-wrap", fontFamily: wMono, fontSize: fs.label, color: W.text2 }}>{banner.cause}</pre>}
      </div>
    );
  }
  if (banner.kind === "cancelled") {
    return <div style={{ ...noteStyle, color: W.dim }}>Cancelled{banner.reason ? `: ${banner.reason}` : ""}.</div>;
  }
  const active = Object.entries(progress.perStep).find(([, s]) => s.status === "active")?.[0];
  return (
    <div role="status" style={{ ...noteStyle, color: W.text2 }}>
      Applying{active ? ` · ${active.replaceAll("_", " ")}` : "…"}
    </div>
  );
}

const cardStyle: CSSProperties = {
  background: W.surface,
  border: `1px solid ${W.border}`,
  borderRadius: R.card,
  overflow: "hidden",
};

const headerStyle: CSSProperties = {
  display: "flex",
  flexWrap: "wrap",
  alignItems: "center",
  gap: 10,
  padding: "12px 14px",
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

const footerStyle: CSSProperties = {
  padding: "8px 14px",
  background: W.sunken,
  borderTop: `1px solid ${W.border}`,
  fontFamily: wMono,
  fontSize: fs.label,
  color: W.faint,
};
