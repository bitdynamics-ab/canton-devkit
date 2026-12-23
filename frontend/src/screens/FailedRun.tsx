import type { ReactNode } from "react";
import { W, fs } from "../tokens";
import { remediationForCode, remediationWhileApplying } from "./remediation";
import type { ProgressState } from "./useCreateProgress";

function problemOf(name: string, { banner }: ProgressState, applying: boolean): string {
  if (banner.kind !== "failed") return `Applying the LocalNet config to ${name} was cancelled. Apply it again to finish.`;
  const reason = banner.cause ?? banner.summary ?? "the bring-up failed";
  if (banner.step === "provision") return `${name} is up, but applying its LocalNet config failed: ${reason}`;
  if (banner.step === "verify") return `${name} is up, but it did not pass the check against its LocalNet config: ${reason}`;
  return applying ? `Could not apply the LocalNet config to ${name}: ${reason}` : `Could not create ${name}: ${reason}`;
}

function RunAdvice({ name, progress: { banner }, applying }: { name: string; progress: ProgressState; applying: boolean }) {
  const code = banner.kind === "failed" ? banner.errorCode : undefined;
  const advice = applying ? remediationWhileApplying(name, code) : remediationForCode(code);
  if (!advice) return null;
  return (
    <div style={{ color: W.text2, fontSize: fs.label, marginTop: 6, overflowWrap: "anywhere" }}>
      {advice.title && <strong>{advice.title}</strong>}
      <ul style={{ margin: "4px 0 0", paddingLeft: 18, lineHeight: 1.55 }}>
        {advice.steps?.map((step) => (
          <li key={step}>{step}</li>
        ))}
      </ul>
    </div>
  );
}

export function FailedRun({ name, progress, applying = false }: { name: string; progress: ProgressState; applying?: boolean }) {
  return (
    <div role="alert" style={{ color: W.err, minWidth: 0, overflowWrap: "anywhere" }}>
      <div style={{ whiteSpace: "pre-wrap" }}>{problemOf(name, progress, applying)}</div>
      <RunAdvice name={name} progress={progress} applying={applying} />
    </div>
  );
}

export function runProblem(name: string, progress: ProgressState, command: string): ReactNode {
  const { banner, startedAt, lost } = progress;
  if (banner.kind === "failed") return <FailedRun name={name} progress={progress} />;
  if (!lost || banner.kind !== "running") return null;
  return (
    <div role="alert" style={{ color: W.err, minWidth: 0, overflowWrap: "anywhere" }}>
      {startedAt === null
        ? `The server sent no progress for ${name}, so it may have stopped right away. To see why, run \`${command}\`.`
        : `The progress of ${name} was lost, and it may still be coming up. All instances shows its state.`}
    </div>
  );
}
