import { useCallback, useEffect, useMemo, useState, type CSSProperties, type ReactNode } from "react";
import {
  ApiError,
  type CheckReport,
  type CheckResult,
  type TopologyPlan,
  type TopologyStatusResponse,
  fetchInstanceTopology,
  verifyTopology,
} from "../api";
import { W, wMono, R, fs, tint } from "../tokens";
import { HealthPanel } from "./HealthPanel";
import { TopologyChange } from "./TopologyChange";

type Load =
  | { kind: "loading" }
  | { kind: "ok"; status: TopologyStatusResponse }
  | { kind: "plain" }
  | { kind: "err"; error: string };

type Results = Map<string, CheckResult>;

export function TopologyPanel({ name, running }: { name: string; running: boolean }) {
  const [load, setLoad] = useState<Load>({ kind: "loading" });
  const [report, setReport] = useState<CheckReport | undefined>();
  const [strictBalances, setStrictBalances] = useState(false);
  const [strictVetting, setStrictVetting] = useState(false);
  const [generation, setGeneration] = useState(0);
  const reload = useCallback(() => setGeneration((g) => g + 1), []);

  useEffect(() => setLoad({ kind: "loading" }), [name]);

  useEffect(() => {
    let cancelled = false;
    fetchInstanceTopology(name).then(
      (status) => {
        if (cancelled) return;
        setLoad({ kind: "ok", status });
        setReport(status.last_verify);
      },
      (e: unknown) => {
        if (cancelled) return;
        if (e instanceof ApiError && e.status === 409) setLoad({ kind: "plain" });
        else setLoad({ kind: "err", error: e instanceof ApiError ? e.message : String(e) });
      },
    );
    return () => {
      cancelled = true;
    };
  }, [name, generation]);

  const run = useCallback(
    async (instance: string) => {
      const r = await verifyTopology(instance, {
        ...(strictBalances ? { strict_balances: true } : {}),
        ...(strictVetting ? { strict_vetting: true } : {}),
      });
      setReport(r);
      return r;
    },
    [strictBalances, strictVetting],
  );

  const results: Results = useMemo(() => new Map(report?.results.map((r) => [r.id, r]) ?? []), [report]);

  if (load.kind === "loading") {
    return <div style={{ color: W.dim, fontSize: fs.body }}>Loading the topology…</div>;
  }
  if (load.kind === "err") {
    return (
      <div role="alert" style={{ color: W.err, fontSize: fs.data }}>
        The topology could not be read: {load.error}
      </div>
    );
  }
  if (load.kind === "plain") {
    return (
      <div style={{ display: "flex", flexDirection: "column", gap: 14 }}>
        <div style={{ color: W.text2, fontSize: fs.meta }}>
          {name} was not created from a topology file. Download the file that describes it, or change that file to manage {name} with
          a topology file from now on.
        </div>
        <TopologyChange name={name} running={running} onApplied={reload} />
      </div>
    );
  }
  const { status } = load;
  const plan = status.plan;
  if (!plan) {
    return <div style={{ color: W.dim, fontSize: fs.body }}>{name} has no saved topology plan yet.</div>;
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 14 }}>
      <Summary status={status} plan={plan} />
      <TopologyChange name={name} running={running} source={status.source} onApplied={reload} topology />
      {running ? (
        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
          <div style={{ display: "flex", gap: 16, fontSize: fs.meta, color: W.text2 }}>
            <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
              <input type="checkbox" checked={strictBalances} onChange={(e) => setStrictBalances(e.target.checked)} />
              Fail when a party holds less than its declared amulets
            </label>
            <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
              <input type="checkbox" checked={strictVetting} onChange={(e) => setStrictVetting(e.target.checked)} />
              Fail on vetting the file does not declare
            </label>
          </div>
          <HealthPanel
            name={name}
            title="Verify against the topology"
            run={run}
            command={`dpm localnet topology verify${strictBalances ? " --strict-balances" : ""}${strictVetting ? " --strict-vetting" : ""}`}
          />
        </div>
      ) : (
        <StoppedNote name={name} report={report} />
      )}
      <ConnectionMatrix plan={plan} results={results} />
      <Accounts plan={plan} results={results} />
      {plan.packages.length > 0 && <VettingMatrix plan={plan} results={results} />}
      {plan.nodes.some((n) => n.host_ports.ledger) && <Validators plan={plan} />}
    </div>
  );
}

function Summary({ status, plan }: { status: TopologyStatusResponse; plan: TopologyPlan }) {
  const validators = plan.nodes.filter((n) => n.kind === "validator").length;
  return (
    <div style={{ display: "flex", flexWrap: "wrap", gap: "4px 18px", alignItems: "baseline", fontSize: fs.meta, color: W.text2 }}>
      <span style={{ fontFamily: wMono, color: W.text, overflowWrap: "anywhere" }}>{status.source || "Topology from the Web UI"}</span>
      <span>Splice {plan.splice_version}</span>
      <span>
        {validators} {validators === 1 ? "validator" : "validators"} · {plan.synchronizers.length}{" "}
        {plan.synchronizers.length === 1 ? "synchronizer" : "synchronizers"}
      </span>
      <span style={{ fontFamily: wMono, color: W.dim }} title={plan.digest}>
        plan {plan.digest.replace(/^sha256:/, "").slice(0, 12)}
      </span>
    </div>
  );
}

function StoppedNote({ name, report }: { name: string; report?: CheckReport }) {
  return (
    <section style={cardStyle} aria-label="Verify against the topology">
      <div style={{ padding: "12px 14px", fontSize: fs.meta, color: W.text2, display: "flex", flexDirection: "column", gap: 4 }}>
        <span>Start {name} to verify it against the topology.</span>
        {report && (
          <span style={{ color: W.dim }}>
            Last verify {report.started_at}: {report.overall} · {report.summary.passed} passed, {report.summary.failed} failed
          </span>
        )}
      </div>
    </section>
  );
}

const LEGEND = "✓ met · ✗ not met · ● not verified yet · ○ not declared";

const MARK: Record<CheckResult["status"], { mark: string; color: string; label: string }> = {
  pass: { mark: "✓", color: W.ok, label: "met" },
  fail: { mark: "✗", color: W.err, label: "not met" },
  warn: { mark: "!", color: W.warn, label: "warning" },
  skip: { mark: "–", color: W.dim, label: "skipped" },
};

function Mark({ declared, result }: { declared: boolean; result?: CheckResult }) {
  if (!result || (!declared && result.status === "pass")) {
    return declared ? (
      <span aria-label="declared, not verified yet" title="Declared; not verified yet" style={{ color: W.dim }}>
        ●
      </span>
    ) : (
      <span aria-label="not declared" title={result?.message} style={{ color: W.faint }}>
        ○
      </span>
    );
  }
  const m = MARK[result.status];
  return (
    <span aria-label={m.label} title={result.message} style={{ color: m.color, fontWeight: 700 }}>
      {m.mark}
    </span>
  );
}

function Card({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <section style={cardStyle} aria-label={title}>
      <div style={{ display: "flex", alignItems: "baseline", gap: 10, padding: "12px 14px 8px" }}>
        <span style={{ fontSize: fs.lead, fontWeight: 600, color: W.text }}>{title}</span>
        {hint && <span style={{ fontSize: fs.meta, color: W.dim }}>{hint}</span>}
      </div>
      <div style={{ overflowX: "auto" }}>{children}</div>
    </section>
  );
}

function ConnectionMatrix({ plan, results }: { plan: TopologyPlan; results: Results }) {
  const validators = plan.nodes.filter((n) => n.kind === "validator");
  return (
    <Card title="Connections" hint={LEGEND}>
      <table style={tableStyle}>
        <thead>
          <tr>
            <th style={thStyle}>Validator</th>
            {plan.synchronizers.map((s) => (
              <th key={s.name} style={{ ...thStyle, textAlign: "center" }}>
                {s.alias}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {validators.map((n) => (
            <tr key={n.name}>
              <td style={tdMono}>{n.name}</td>
              {plan.synchronizers.map((s) => {
                const declared = n.synchronizers.some((c) => c.synchronizer === s.name);
                return (
                  <td key={s.name} style={tdCenter} data-testid={`connection-${n.name}-${s.name}`}>
                    <Mark declared={declared} result={declared ? results.get(`declared.connection.${n.name}.${s.name}`) : undefined} />
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </Card>
  );
}

function Accounts({ plan, results }: { plan: TopologyPlan; results: Results }) {
  if (plan.parties.length === 0 && plan.users.length === 0) return null;
  return (
    <Card title="Parties and users">
      {plan.parties.length > 0 && (
        <table style={tableStyle}>
          <thead>
            <tr>
              <th style={thStyle}>Party</th>
              <th style={thStyle}>Validator</th>
              <th style={thStyle}>Synchronizers</th>
              <th style={{ ...thStyle, textAlign: "center" }}>Hosted</th>
              <th style={{ ...thStyle, textAlign: "right" }}>Amulets</th>
              <th style={{ ...thStyle, textAlign: "center" }}>Funded</th>
            </tr>
          </thead>
          <tbody>
            {plan.parties.map((p) => (
              <tr key={`${p.node}/${p.hint}`}>
                <td style={tdMono}>{p.hint}</td>
                <td style={tdMono}>{p.node}</td>
                <td style={tdStyle}>{p.synchronizers.join(", ")}</td>
                <td style={tdCenter}>
                  <Mark declared result={results.get(`declared.party.${p.node}.${p.hint}`)} />
                </td>
                <td style={{ ...tdMono, textAlign: "right" }}>{p.amulets ?? "–"}</td>
                <td style={tdCenter}>
                  {p.amulets ? <Mark declared result={results.get(`declared.balance.${p.node}.${p.hint}`)} /> : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {plan.users.length > 0 && (
        <table style={{ ...tableStyle, borderTop: plan.parties.length > 0 ? `1px solid ${W.border}` : undefined }}>
          <thead>
            <tr>
              <th style={thStyle}>User</th>
              <th style={thStyle}>Validator</th>
              <th style={thStyle}>Primary party</th>
              <th style={thStyle}>Rights</th>
              <th style={{ ...thStyle, textAlign: "center" }}>Rights met</th>
              <th style={{ ...thStyle, textAlign: "center" }}>Wallet</th>
            </tr>
          </thead>
          <tbody>
            {plan.users.map((u) => (
              <tr key={`${u.node}/${u.id}`}>
                <td style={tdMono}>{u.id}</td>
                <td style={tdMono}>{u.node}</td>
                <td style={tdMono}>{u.primary_party || "–"}</td>
                <td style={tdStyle}>{u.rights.join(", ") || "–"}</td>
                <td style={tdCenter}>
                  <Mark declared result={results.get(`declared.user.${u.node}.${u.id}`)} />
                </td>
                <td style={tdCenter}>
                  {u.primary_party ? <Mark declared result={results.get(`declared.wallet.${u.node}.${u.id}`)} /> : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  );
}

function VettingMatrix({ plan, results }: { plan: TopologyPlan; results: Results }) {
  const connected = (node: string, sync: string) =>
    plan.nodes.find((n) => n.name === node)?.synchronizers.some((c) => c.synchronizer === sync) ?? false;
  return (
    <Card title="Packages and vetting" hint={`${LEGEND} · blank where the validator is not connected`}>
      <table style={tableStyle}>
        <thead>
          <tr>
            <th style={thStyle}>Package</th>
            <th style={thStyle}>Validator</th>
            <th style={{ ...thStyle, textAlign: "center" }}>Uploaded</th>
            {plan.synchronizers.map((s) => (
              <th key={s.name} style={{ ...thStyle, textAlign: "center" }}>
                {s.alias}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {plan.packages.flatMap((pkg) =>
            pkg.upload_to.map((node) => (
              <tr key={`${pkg.name}/${node}`}>
                <td style={tdMono}>{pkg.name}</td>
                <td style={tdMono}>{node}</td>
                <td style={tdCenter}>
                  <Mark declared result={results.get(`declared.package.${pkg.name}.${node}`)} />
                </td>
                {plan.synchronizers.map((s) => {
                  if (!connected(node, s.name)) {
                    return <td key={s.name} style={tdCenter} />;
                  }
                  const declared = plan.vetting.some((c) => c.package === pkg.name && c.node === node && c.synchronizer === s.name);
                  return (
                    <td key={s.name} style={tdCenter} data-testid={`vetting-${pkg.name}-${node}-${s.name}`}>
                      <Mark declared={declared} result={results.get(`declared.vetting.${pkg.name}.${node}.${s.name}`)} />
                    </td>
                  );
                })}
              </tr>
            )),
          )}
        </tbody>
      </table>
    </Card>
  );
}

function Validators({ plan }: { plan: TopologyPlan }) {
  return (
    <Card title="Validators" hint="host ports">
      <table style={tableStyle}>
        <thead>
          <tr>
            <th style={thStyle}>Name</th>
            <th style={thStyle}>Origin</th>
            <th style={{ ...thStyle, textAlign: "right" }}>Ledger API</th>
            <th style={{ ...thStyle, textAlign: "right" }}>Admin API</th>
            <th style={{ ...thStyle, textAlign: "right" }}>JSON API</th>
            <th style={{ ...thStyle, textAlign: "right" }}>Validator</th>
          </tr>
        </thead>
        <tbody>
          {plan.nodes.map((n) => (
            <tr key={n.name}>
              <td style={tdMono}>{n.name}</td>
              <td style={tdStyle}>{n.origin}</td>
              <Port value={n.host_ports.ledger} />
              <Port value={n.host_ports.admin} />
              <Port value={n.host_ports.json} />
              <Port value={n.host_ports.validator_admin} />
            </tr>
          ))}
        </tbody>
      </table>
    </Card>
  );
}

function Port({ value }: { value?: number }) {
  return <td style={{ ...tdMono, textAlign: "right" }}>{value || "–"}</td>;
}

const cardStyle: CSSProperties = {
  background: W.surface,
  border: `1px solid ${W.border}`,
  borderRadius: R.card,
  overflow: "hidden",
};

const tableStyle: CSSProperties = {
  width: "100%",
  borderCollapse: "collapse",
  fontSize: fs.data,
};

const thStyle: CSSProperties = {
  textAlign: "left",
  fontSize: fs.label,
  fontWeight: 600,
  textTransform: "uppercase",
  letterSpacing: "0.04em",
  color: W.dim,
  padding: "6px 14px",
  background: W.sunken,
  borderBottom: `1px solid ${W.border}`,
  whiteSpace: "nowrap",
};

const tdStyle: CSSProperties = {
  padding: "7px 14px",
  borderBottom: `1px solid ${tint(W.border, 60)}`,
  color: W.text2,
};

const tdMono: CSSProperties = {
  ...tdStyle,
  fontFamily: wMono,
  fontVariantNumeric: "tabular-nums",
  color: W.text,
};

const tdCenter: CSSProperties = {
  ...tdStyle,
  textAlign: "center",
};
