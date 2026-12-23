import type { ReactNode } from "react";
import { W, fs } from "../tokens";
import { remediationForCode } from "./remediation";
import type { ProgressState } from "./useCreateProgress";

function problemOf(name: string, { banner }: ProgressState): string {
  if (banner.kind !== "failed") return `Creating ${name} was cancelled.`;
  const reason = banner.cause ?? banner.summary ?? "the bring-up failed";
  if (banner.step === "provision") return `${name} is up, but applying its LocalNet config failed: ${reason}`;
  if (banner.step === "verify") return `${name} is up, but it did not pass the check against its LocalNet config: ${reason}`;
  return `Could not create ${name}: ${reason}`;
}

function RunAdvice({ banner }: ProgressState) {
  const advice = remediationForCode(banner.kind === "failed" ? banner.errorCode : undefined);
  if (!advice) return null;
  return (
    <div style={{ color: W.text2, fontSize: fs.label, marginTop: 6, overflowWrap: "anywhere" }}>
      <strong>{advice.title}</strong>
      <ul style={{ margin: "4px 0 0", paddingLeft: 18, lineHeight: 1.55 }}>
        {advice.steps.map((step) => (
          <li key={step}>{step}</li>
        ))}
      </ul>
    </div>
  );
}

export function FailedRun({ name, progress }: { name: string; progress: ProgressState }) {
  return (
    <div role="alert" style={{ color: W.err, minWidth: 0, overflowWrap: "anywhere" }}>
      <div style={{ whiteSpace: "pre-wrap" }}>{problemOf(name, progress)}</div>
      <RunAdvice {...progress} />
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
