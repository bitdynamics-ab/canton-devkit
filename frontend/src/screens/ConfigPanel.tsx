import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError,
  type CheckReport,
  type CheckResult,
  type LocalNetConfigExportResponse,
  type LocalNetConfigPlan,
  type LocalNetConfigStatusResponse,
  exportConfig,
  fetchConfigStatus,
  verifyConfig,
  verifyConfigJUnit,
} from "../api";
import { Button } from "../components/Button";
import { Card, tableStyle, thStyle, tdStyle, tdMono, tdCenter } from "../components/TableCard";
import { W, fs } from "../tokens";
import { ConfigChange } from "./ConfigChange";
import type { ConfigDraft } from "./ConfigFields";
import { HealthPanel } from "./HealthPanel";

interface Loaded {
  file?: LocalNetConfigExportResponse;
  fileProblem?: string;
  unsupported?: string;
  status?: LocalNetConfigStatusResponse;
  statusProblem?: string;
  incomplete?: boolean;
}

type Results = Map<string, CheckResult>;

function reason(e: unknown): string {
  if (!(e instanceof ApiError)) return "The server could not be reached.";
  return e.code === "INTERNAL" ? "The output of `dpm localnet ui` says why." : e.message;
}

function refused(e: unknown): boolean {
  return e instanceof ApiError && e.status === 409;
}

function notShown(name: string, e: unknown): string {
  return refused(e)
    ? `No up has finished with this file on ${name} yet. Apply it below, or run \`dpm localnet up ${name}\`, to finish it.`
    : `The applied plan could not be read. ${reason(e)}`;
}

async function load(name: string): Promise<Loaded> {
  const loaded: Loaded = {};
  await exportConfig(name).then(
    (file) => (loaded.file = file),
    (e: unknown) => {
      loaded[refused(e) ? "unsupported" : "fileProblem"] = reason(e);
      loaded.incomplete = !refused(e);
    },
  );
  if (loaded.unsupported || loaded.file?.basis === "inferred") return loaded;
  await fetchConfigStatus(name).then(
    (status) => (loaded.status = status),
    (e: unknown) => {
      loaded.statusProblem = notShown(name, e);
      loaded.incomplete ||= !refused(e);
    },
  );
  return loaded;
}

export function ConfigPanel({
  name,
  status,
  draft,
  onDraft,
  onChanged,
}: {
  name: string;
  status: string;
  draft: ConfigDraft | null;
  onDraft: (draft: ConfigDraft | null) => void;
  onChanged: () => void;
}) {
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [generation, setGeneration] = useState(0);

  useEffect(() => {
    let cancelled = false;
    void load(name).then((l) => {
      if (!cancelled) setLoaded(l);
    });
    return () => {
      cancelled = true;
    };
  }, [name, status, generation]);

  if (!loaded) return <div style={{ color: W.dim, fontSize: fs.body }}>Loading the LocalNet config…</div>;
  const { file, fileProblem, unsupported, status: applied, statusProblem, incomplete } = loaded;
  const reload = () => {
    setLoaded(null);
    setGeneration((g) => g + 1);
  };
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 14 }}>
      {fileProblem && (
        <div role="alert" style={{ color: W.err, fontSize: fs.data, overflowWrap: "anywhere" }}>
          The LocalNet config could not be read. {fileProblem}
        </div>
      )}
      {unsupported && (
        <div style={{ color: W.text2, fontSize: fs.meta, overflowWrap: "anywhere" }}>
          {name} was not created from a LocalNet config, and it cannot get one. To use one, create a new instance with <strong>From
          a config file</strong>.
          <div style={{ color: W.dim, fontSize: fs.label, marginTop: 6 }}>{unsupported}</div>
        </div>
      )}
      {file?.basis === "inferred" && (
        <div style={{ color: W.text2, fontSize: fs.meta }}>
          {name} was not created from a LocalNet config. The file below describes it as it runs. Download it, or change it here, to
          manage {name} with a LocalNet config from now on.
        </div>
      )}
      {statusProblem && !fileProblem && <div style={{ color: W.text2, fontSize: fs.meta }}>{statusProblem}</div>}
      {incomplete && (
        <Button onClick={reload} style={{ alignSelf: "flex-start" }}>
          Try again
        </Button>
      )}
      {file && (
        <ConfigChange
          name={name}
          status={status}
          file={file}
          applied={applied}
          draft={draft}
          onDraft={onDraft}
          onChanged={() => {
            setGeneration((g) => g + 1);
            onChanged();
          }}
        />
      )}
      {applied && <Declared key={applied.last_verify?.started_at} name={name} status={status} applied={applied} />}
    </div>
  );
}

function Declared({
  name,
  status,
  applied: { plan, last_verify: last },
}: {
  name: string;
  status: string;
  applied: LocalNetConfigStatusResponse;
}) {
  const readable = status === "running" || status === "partial";
  const [report, setReport] = useState<CheckReport | undefined>(last);
  const [strictBalances, setStrictBalances] = useState(false);
  const [strictVetting, setStrictVetting] = useState(false);
  const strict = useMemo(
    () => ({
      ...(strictBalances ? { strict_balances: true } : {}),
      ...(strictVetting ? { strict_vetting: true } : {}),
    }),
    [strictBalances, strictVetting],
  );
  const run = useCallback(
    async (instance: string) => {
      const r = await verifyConfig(instance, strict);
      setReport(r);
      return r;
    },
    [strict],
  );
  const junit = useCallback((instance: string) => verifyConfigJUnit(instance, strict), [strict]);
  const results: Results = useMemo(() => new Map(report?.results.map((r) => [r.id, r]) ?? []), [report]);

  return (
    <>
      <HealthPanel
        name={name}
        title="Verify against the LocalNet config"
        auto={false}
        last={last}
        run={run}
        junit={junit}
        junitFile="config-verify"
        runLabel={report ? "Verify again" : "Verify"}
        disabled={!readable}
        command={`dpm localnet config verify${strictBalances ? " --strict-balances" : ""}${strictVetting ? " --strict-vetting" : ""}`}
      >
        <div style={{ display: "flex", flexWrap: "wrap", gap: "4px 16px", padding: "0 14px 12px", fontSize: fs.meta, color: W.text2 }}>
          {readable ? (
            <>
              <Strict checked={strictBalances} onChange={setStrictBalances}>
                Fail when a party holds less than its declared amulets
              </Strict>
              <Strict checked={strictVetting} onChange={setStrictVetting}>
                Fail on vetting the file does not declare
              </Strict>
            </>
          ) : (
            `${status === "paused" ? "Resume" : "Start"} ${name} to verify it.`
          )}
        </div>
      </HealthPanel>
      <div style={{ display: "flex", alignItems: "baseline", flexWrap: "wrap", gap: "4px 10px", marginTop: 6 }}>
        <h3 style={{ margin: 0, fontSize: fs.lead, fontWeight: 600, color: W.text }}>Applied to {name}</h3>
        <span style={{ fontSize: fs.meta, color: W.dim }}>{LEGEND}</span>
      </div>
      <Connections plan={plan} results={results} />
      <Accounts plan={plan} results={results} />
      {plan.packages.length > 0 && <Vetting plan={plan} results={results} />}
      {plan.nodes.some((n) => n.host_ports.ledger) && <HostPorts plan={plan} />}
    </>
  );
}

function Strict({ checked, onChange, children }: { checked: boolean; onChange: (checked: boolean) => void; children: string }) {
  return (
    <label style={{ display: "flex", alignItems: "center", gap: 6 }}>
      <input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      {children}
    </label>
  );
}

const LEGEND = "✓ met · ✗ not met · ! warning · – skipped · ● not verified · ○ not declared";

const MARK: Record<CheckResult["status"], { mark: string; color: string; label: string }> = {
  pass: { mark: "✓", color: W.ok, label: "met" },
  fail: { mark: "✗", color: W.err, label: "not met" },
  warn: { mark: "!", color: W.warn, label: "warning" },
  skip: { mark: "–", color: W.dim, label: "skipped" },
};

function Mark({ declared = true, result }: { declared?: boolean; result?: CheckResult }) {
  if (!declared && (!result || result.status === "pass")) {
    return (
      <span role="img" aria-label="not declared" title={result?.message} style={{ color: W.faint }}>
        ○
      </span>
    );
  }
  if (!result) {
    return (
      <span role="img" aria-label="declared, not verified" title="Declared, not verified" style={{ color: W.dim }}>
        ●
      </span>
    );
  }
  const m = MARK[result.status];
  return (
    <span role="img" aria-label={m.label} title={result.message} style={{ color: m.color, fontWeight: 700 }}>
      {m.mark}
    </span>
  );
}

const thCenter = { ...thStyle, textAlign: "center" } as const;
const thRight = { ...thStyle, textAlign: "right" } as const;

function Connections({ plan, results }: { plan: LocalNetConfigPlan; results: Results }) {
  return (
    <Card title="Connections">
      <table style={tableStyle}>
        <thead>
          <tr>
            <th style={thStyle}>Validator</th>
            {plan.synchronizers.map((s) => (
              <th key={s.name} style={thCenter}>
                {s.alias}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {plan.nodes
            .filter((n) => n.kind === "validator")
            .map((n) => (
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

function rightsOf({ rights, parties }: LocalNetConfigPlan["users"][number]): string {
  return [...rights, ...parties.map((p) => `${p.hint}: ${p.rights.join(", ") || "none"}`)].join(", ") || "none";
}

function Accounts({ plan, results }: { plan: LocalNetConfigPlan; results: Results }) {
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
              <th style={thCenter}>Hosted</th>
              <th style={thRight}>Amulets</th>
              <th style={thCenter}>Funded</th>
            </tr>
          </thead>
          <tbody>
            {plan.parties.map((p) => (
              <tr key={`${p.node}/${p.hint}`}>
                <td style={tdMono}>{p.hint}</td>
                <td style={tdMono}>{p.node}</td>
                <td style={tdStyle}>{p.synchronizers.join(", ")}</td>
                <td style={tdCenter}>
                  <Mark result={results.get(`declared.party.${p.node}.${p.hint}`)} />
                </td>
                <td style={{ ...tdMono, textAlign: "right" }}>{p.amulets ?? "none"}</td>
                <td style={tdCenter}>{p.amulets && <Mark result={results.get(`declared.balance.${p.node}.${p.hint}`)} />}</td>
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
              <th style={thCenter}>Rights met</th>
              <th style={thCenter}>Wallet</th>
            </tr>
          </thead>
          <tbody>
            {plan.users.map((u) => (
              <tr key={`${u.node}/${u.id}`}>
                <td style={tdMono}>{u.id}</td>
                <td style={tdMono}>{u.node}</td>
                <td style={tdMono}>{u.primary_party || "none"}</td>
                <td style={tdStyle}>{rightsOf(u)}</td>
                <td style={tdCenter}>
                  <Mark result={results.get(`declared.user.${u.node}.${u.id}`)} />
                </td>
                <td style={tdCenter}>{u.primary_party && <Mark result={results.get(`declared.wallet.${u.node}.${u.id}`)} />}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  );
}

function Vetting({ plan, results }: { plan: LocalNetConfigPlan; results: Results }) {
  const connected = (node: string, sync: string) =>
    plan.nodes.find((n) => n.name === node)?.synchronizers.some((c) => c.synchronizer === sync) ?? false;
  return (
    <Card title="Packages and vetting" hint="blank where the validator is not connected">
      <table style={tableStyle}>
        <thead>
          <tr>
            <th style={thStyle}>Package</th>
            <th style={thStyle}>Validator</th>
            <th style={thCenter}>Uploaded</th>
            {plan.synchronizers.map((s) => (
              <th key={s.name} style={thCenter}>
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
                  <Mark result={results.get(`declared.package.${pkg.name}.${node}`)} />
                </td>
                {plan.synchronizers.map((s) => {
                  if (!connected(node, s.name)) return <td key={s.name} style={tdCenter} />;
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

function HostPorts({ plan }: { plan: LocalNetConfigPlan }) {
  return (
    <Card title="Host ports">
      <table style={tableStyle}>
        <thead>
          <tr>
            <th style={thStyle}>Name</th>
            <th style={thRight}>Ledger API</th>
            <th style={thRight}>Admin API</th>
            <th style={thRight}>JSON API</th>
            <th style={thRight}>Validator</th>
          </tr>
        </thead>
        <tbody>
          {plan.nodes.map((n) => (
            <tr key={n.name}>
              <td style={tdMono}>{n.name}</td>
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
  return <td style={{ ...tdMono, textAlign: "right" }}>{value || "auto"}</td>;
}
