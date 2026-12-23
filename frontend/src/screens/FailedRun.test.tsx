import { describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import type { ErrorCode, StepName } from "../api";
import { FailedRun } from "./FailedRun";
import { INITIAL_STATE, reducer } from "./useCreateProgress";

function failedIn(step: StepName, code: ErrorCode, cause: string, applying = false) {
  render(
    <FailedRun name="lab" applying={applying} progress={reducer(INITIAL_STATE, { kind: "step.failed", step, summary: "Failed", cause, error_code: code })} />,
  );
  return screen.getByRole("alert");
}

describe("FailedRun", () => {
  it("says that the instance is up when only its LocalNet config could not be applied", () => {
    const alert = failedIn("provision", "PROVISION_FAILED", "users: user ops on beta: create");
    expect(alert).toHaveTextContent("lab is up, but applying its LocalNet config failed: users: user ops on beta: create");
    expect(alert).toHaveTextContent("The LocalNet is up, but not everything the config declares was created");
    expect(alert).not.toHaveTextContent(/could not create/i);
  });

  it("says that the instance is up when it only fails the check against its LocalNet config", () => {
    const alert = failedIn("verify", "VERIFY_FAILED", "declared.user.beta.ops");
    expect(alert).toHaveTextContent("lab is up, but it did not pass the check against its LocalNet config: declared.user.beta.ops");
    expect(alert).toHaveTextContent("dpm localnet config verify <inst>");
    expect(alert).not.toHaveTextContent(/could not create/i);
  });

  it("says that the instance was not created when an earlier step failed", () => {
    expect(failedIn("start_services", "DOCKER_DOWN", "pull access denied")).toHaveTextContent("Could not create lab: pull access denied");
  });

  it("does not call an instance that a file is applied to a new one", () => {
    const alert = failedIn("start_services", "DOCKER_DOWN", "pull access denied", true);
    expect(alert).toHaveTextContent("Could not apply the LocalNet config to lab: pull access denied");
    cleanup();
    render(<FailedRun name="lab" applying progress={reducer(INITIAL_STATE, { kind: "cancelled", reason: "user" })} />);
    expect(screen.getByRole("alert")).toHaveTextContent("Applying the LocalNet config to lab was cancelled. Apply it again to finish.");
  });

  it.each<[StepName, ErrorCode, string]>([
    ["provision", "PROVISION_FAILED", "Then apply the file again. That creates only what is missing and keeps the ledger data."],
    ["provision", "CONFIG_SAVE_FAILED", "Check that the folder of lab under ~/.canton-devkit/localnet is writable"],
    ["verify", "VERIFY_FAILED", "The failed checks are listed below, with the commands that repair them."],
    ["wait_healthy", "CONTAINER_UNHEALTHY", "`dpm localnet container logs lab <service>`"],
  ])("advises what to do in the Config tab after %s fails with %s", (step, code, advice) => {
    const alert = failedIn(step, code, "boom", true);
    expect(alert).toHaveTextContent(advice);
    expect(alert).not.toHaveTextContent("<inst>");
    expect(alert).not.toHaveTextContent(/The LocalNet is up/);
  });
});
