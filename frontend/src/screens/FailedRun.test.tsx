import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import type { ErrorCode, StepName } from "../api";
import { FailedRun } from "./FailedRun";
import { INITIAL_STATE, reducer } from "./useCreateProgress";

function failedIn(step: StepName, code: ErrorCode, cause: string) {
  render(
    <FailedRun name="lab" progress={reducer(INITIAL_STATE, { kind: "step.failed", step, summary: "Failed", cause, error_code: code })} />,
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
});
