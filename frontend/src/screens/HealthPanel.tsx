import { useCallback, useEffect, useState, type CSSProperties, type ReactNode } from "react";
import { ApiError, type CheckOverall, type CheckReport, type CheckResult, type CheckStatus, fetchCheck, fetchCheckJUnit } from "../api";
import { W, wMono, R, fs, tint } from "../tokens";
import { IcDownload, IcRefresh } from "../components/icons";
import { saveText } from "../saveText";

type State =
  | { kind: "idle"; last?: CheckReport }
  | { kind: "loading"; last?: CheckReport }
  | { kind: "ok"; report: CheckReport }
  | { kind: "err"; error: string; last?: CheckReport };

function failure(e: unknown): string {
  if (e instanceof ApiError && e.remediation?.length) return `${e.message}: ${e.remediation.join(" ")}`;
  return e instanceof Error ? e.message : String(e);
}

const GLYPH: Record<CheckStatus, { mark: string; color: string; label: string }> = {
  pass: { mark: "✓", color: W.ok, label: "passed" },
  fail: { mark: "✗", color: W.err, label: "failed" },
  warn: { mark: "!", color: W.warn, label: "warning" },
  skip: { mark: "–", color: W.dim, label: "skipped" },
};

const OVERALL: Record<CheckOverall, { color: string; bg: string; border: string }> = {
  healthy: { color: W.ok, bg: W.okBg, border: W.okBorder },
  degraded: { color: W.warn, bg: W.warnBg, border: W.warnBorder },
  unhealthy: { color: W.err, bg: W.errBg, border: W.errBorder },
};

export function HealthPanel({
  name,
  title = "Health",
  only = [],
  command,
  auto = true,
  last,
  run,
  junit,
  junitFile = "check",
  runLabel = "Run checks",
  disabled = false,
  children,
}: {
  name: string;
  title?: string;
  only?: string[];
  command?: string;
  auto?: boolean;
  last?: CheckReport;
  run?: (name: string) => Promise<CheckReport>;
  junit?: (name: string) => Promise<string>;
  junitFile?: string;
  runLabel?: string;
  disabled?: boolean;
  children?: ReactNode;
}) {
  const [state, setState] = useState<State>({ kind: "idle", last });
  const [showPassing, setShowPassing] = useState(false);
  const [download, setDownload] = useState<{ busy: boolean; error?: string }>({ busy: false });
  const onlyKey = only.join(",");

  const downloadJUnit = useCallback(() => {
    setDownload({ busy: true });
    (junit ? junit(name) : fetchCheckJUnit(name, onlyKey ? onlyKey.split(",") : [])).then(
      (xml) => {
        saveText(`${name}-${junitFile}.xml`, "application/xml", xml);
        setDownload({ busy: false });
      },
      (e: unknown) => setDownload({ busy: false, error: failure(e) }),
    );
  }, [name, onlyKey, junit, junitFile]);

  const refresh = useCallback(() => {
    setState((s) => ({ kind: "loading", last: s.kind === "ok" ? s.report : s.last }));
    (run ? run(name) : fetchCheck(name, onlyKey ? onlyKey.split(",") : [])).then(
      (report) => setState({ kind: "ok", report }),
      (e: unknown) =>
        setState((s) => ({
          kind: "err",
          error: failure(e),
          last: s.kind === "loading" ? s.last : undefined,
        })),
    );
  }, [name, onlyKey, run]);

  useEffect(() => {
    if (auto) refresh();
  }, [auto, refresh]);

  const report = state.kind === "ok" ? state.report : state.last;
  const running = state.kind === "loading";
  const attention = report?.results.filter((r) => r.status === "fail" || r.status === "warn") ?? [];
  const rest = report?.results.filter((r) => r.status === "pass" || r.status === "skip") ?? [];

  return (
    <section style={panelStyle} aria-label={title}>
      <div style={headerStyle}>
        <span style={{ fontSize: fs.lead, fontWeight: 600, color: W.text }}>{title}</span>
        {report && <OverallBadge report={report} />}
        <span role="status" style={{ fontSize: fs.meta, color: W.dim }}>
          {statusLine(state)}
        </span>
        <button
          type="button"
          onClick={running ? undefined : refresh}
          disabled={disabled}
          aria-disabled={running}
          style={runButtonStyle(disabled || running)}
        >
          <IcRefresh size={12} />
          {runLabel}
        </button>
        <button
          type="button"
          onClick={download.busy ? undefined : downloadJUnit}
          disabled={disabled}
          aria-disabled={download.busy}
          title="Run the checks and download the report as JUnit XML"
          style={{ ...runButtonStyle(disabled || download.busy), marginLeft: 0 }}
        >
          <IcDownload size={12} />
          {download.busy ? "Running…" : "JUnit"}
        </button>
      </div>

      {children}

      {download.error && (
        <div role="alert" style={{ padding: "10px 14px", color: W.err, fontSize: fs.meta }}>
          The JUnit report could not be downloaded: {download.error}
        </div>
      )}

      {state.kind === "err" && (
        <div role="alert" style={{ padding: "10px 14px", color: W.err, fontSize: fs.meta }}>
          The checks could not run: {state.error}
        </div>
      )}

      {report && (
        <div>
          {attention.map((r) => (
            <CheckRow key={r.id} result={r} />
          ))}
          {attention.length === 0 && rest.length > 0 && !showPassing && (
            <div style={{ padding: "10px 14px", fontSize: fs.meta, color: W.text2 }}>
              Every check passed.
            </div>
          )}
          {rest.length > 0 && (
            <button type="button" onClick={() => setShowPassing((v) => !v)} style={toggleStyle}>
              {showPassing ? "Hide" : "Show"} {rest.length} passing or skipped
            </button>
          )}
          {showPassing && rest.map((r) => <CheckRow key={r.id} result={r} />)}
        </div>
      )}

      {command && (
        <div style={footerStyle}>
          {command} {name}
        </div>
      )}
    </section>
  );
}

function OverallBadge({ report }: { report: CheckReport }) {
  const o = OVERALL[report.overall] ?? OVERALL.unhealthy;
  return (
    <span
      style={{
        fontSize: fs.label,
        fontWeight: 600,
        textTransform: "uppercase",
        letterSpacing: "0.04em",
        color: o.color,
        background: o.bg,
        border: `1px solid ${o.border}`,
        borderRadius: R.control,
        padding: "1px 6px",
      }}
    >
      {report.overall}
    </span>
  );
}

function statusLine(state: State): string {
  switch (state.kind) {
    case "idle":
      return state.last ? `${summaryLine(state.last)} · last run ${localTime(state.last.started_at)}` : "Not run yet";
    case "loading":
      return "Running checks…";
    case "ok":
      return summaryLine(state.report);
    case "err":
      return state.last ? summaryLine(state.last) : "";
  }
}

function localTime(iso: string): string {
  const at = new Date(iso);
  return Number.isNaN(at.getTime()) ? iso : at.toLocaleString();
}

function summaryLine(r: CheckReport): string {
  const s = r.summary;
  const parts = [`${s.passed} passed`];
  if (s.failed) parts.push(`${s.failed} failed`);
  if (s.warned) parts.push(`${s.warned} warned`);
  if (s.skipped) parts.push(`${s.skipped} skipped`);
  return parts.join(" · ");
}

function CheckRow({ result }: { result: CheckResult }) {
  const g = GLYPH[result.status];
  const open = result.status === "fail" || result.status === "warn";
  return (
    <div
      data-testid={`check-${result.id}`}
      style={{
        padding: "8px 14px",
        borderTop: `1px solid ${W.border}`,
        background: result.status === "fail" ? tint(W.err, 4) : undefined,
      }}
    >
      <div style={{ display: "grid", gridTemplateColumns: "16px minmax(180px, 0.9fr) minmax(0, 1.4fr)", gap: 10, alignItems: "baseline" }}>
        <span aria-label={g.label} style={{ color: g.color, fontWeight: 700 }}>
          {g.mark}
        </span>
        <span style={{ fontFamily: wMono, fontSize: fs.meta, color: W.text2, overflowWrap: "anywhere" }}>{result.id}</span>
        <span style={{ fontSize: fs.meta, color: open ? W.text : W.text2, overflowWrap: "anywhere" }}>{result.message}</span>
      </div>
      {open && (result.detail || (result.remediation?.length ?? 0) > 0) && (
        <div style={{ marginLeft: 26, marginTop: 6, display: "flex", flexDirection: "column", gap: 4 }}>
          {result.detail && (
            <pre style={detailStyle}>{result.detail}</pre>
          )}
          {result.remediation?.map((step) => (
            <code key={step} style={remediationStyle}>
              → {step}
            </code>
          ))}
        </div>
      )}
    </div>
  );
}

const panelStyle: CSSProperties = {
  background: W.surface,
  border: `1px solid ${W.border}`,
  borderRadius: R.card,
  overflow: "hidden",
};

const headerStyle: CSSProperties = {
  display: "flex",
  alignItems: "center",
  flexWrap: "wrap",
  gap: 10,
  padding: "12px 14px",
};

function runButtonStyle(busy: boolean): CSSProperties {
  return {
    marginLeft: "auto",
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    whiteSpace: "nowrap",
    appearance: "none",
    background: "transparent",
    border: `1px solid ${W.border}`,
    borderRadius: R.control,
    padding: "4px 10px",
    fontFamily: "inherit",
    fontSize: fs.meta,
    fontWeight: 500,
    color: busy ? W.dim : W.brandText,
    cursor: busy ? "default" : "pointer",
  };
}

const toggleStyle: CSSProperties = {
  display: "block",
  width: "100%",
  textAlign: "left",
  appearance: "none",
  background: W.sunken,
  border: "none",
  borderTop: `1px solid ${W.border}`,
  padding: "7px 14px",
  fontFamily: "inherit",
  fontSize: fs.meta,
  color: W.brandText,
  cursor: "pointer",
};

const detailStyle: CSSProperties = {
  margin: 0,
  fontFamily: wMono,
  fontSize: fs.label,
  color: W.text2,
  whiteSpace: "pre-wrap",
  overflowWrap: "anywhere",
};

const remediationStyle: CSSProperties = {
  fontFamily: wMono,
  fontSize: fs.label,
  color: W.info,
  overflowWrap: "anywhere",
};

const footerStyle: CSSProperties = {
  padding: "8px 14px",
  background: W.sunken,
  borderTop: `1px solid ${W.border}`,
  fontFamily: wMono,
  fontSize: fs.label,
  color: W.faint,
};
