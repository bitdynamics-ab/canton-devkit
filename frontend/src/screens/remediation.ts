// Wire-stable error codes → remediation copy.
//
// Pure function: each known ErrorCode maps to a remediation block
// (title + step list); unknown / undefined / PREFLIGHT_FAILED return
// null so the renderer falls back to the generic cause-text without
// an empty panel. The default-null case can drift silently when a new
// code lands on the Go side, so remediation.test.ts pins every known
// code individually.

import { ApiError, type ErrorCode } from "../api";

export interface Remediation {
  title: string;
  steps: string[];
}

export function remediationForCode(code?: ErrorCode): Remediation | null {
  switch (code) {
    case "PORTS_IN_USE":
      return {
        title: "A previously allocated host port is in use",
        steps: [
          "Find what's using the port: `lsof -i :<port>` (macOS/Linux) or `Get-NetTCPConnection -LocalPort <port>` (Windows).",
          "Either stop the conflicting process, or run `dpm localnet down --name <other-instance>` to free its ports.",
          "If the message says that the ports belong to another instance, stopping it is not enough: pick another port base (`basePort` in a LocalNet config), or remove that instance.",
          "Then click Create again — the instance will reuse the same ports.",
        ],
      };
    case "DOCKER_DOWN":
      return {
        title: "Docker daemon isn't reachable",
        steps: [
          "Start Docker Desktop (macOS/Windows) or `sudo systemctl start docker` (Linux).",
          "Wait for the whale icon (Docker Desktop) to stop animating, then click Create again.",
        ],
      };
    case "DOCKER_NOT_INSTALLED":
      return {
        title: "Docker CLI not found on this host",
        steps: [
          "Install Docker Desktop from https://www.docker.com/products/docker-desktop/ (macOS/Windows).",
          "Or install the Docker Engine + Compose plugin from https://docs.docker.com/engine/install/ (Linux).",
          "Reopen this page after Docker is on PATH.",
        ],
      };
    case "COMPOSE_V1_OR_MISSING":
      return {
        title: "Docker Compose v2.24.4 or later not found",
        steps: [
          "Install or update the Compose v2 plugin: https://docs.docker.com/compose/install/.",
          "Verify with `docker compose version`: it should report v2.24.4 or later (v5.x is fine).",
        ],
      };
    case "DOCKER_MEMORY_LOW":
      return {
        title: "Docker memory below this version's floor",
        steps: [
          "Docker Desktop → Settings → Resources → Memory → raise to the recommended size.",
          "Splice 0.6.x packs ~17 GB of JVM heap into a single container — 4 GB triggers OOM-loops, 8 GB is the minimum, 12 GB has headroom.",
          "Apply & Restart Docker, then click Create again.",
        ],
      };
    case "DISK_LOW":
      return {
        title: "Not enough free disk space at the registry root",
        steps: [
          "Free up space (Splice images alone are ~5 GB; the data dir grows ~1 GB/day under load).",
          "Or relocate the registry: `export CANTON_DEVKIT_REGISTRY=/path/to/roomier/volume` and re-launch the Web UI.",
        ],
      };
    case "CANTON_OOM":
      return {
        title: "Canton was OOM-killed by the kernel",
        steps: [
          "The kernel killed the canton container (exit 137/143) in a restart loop — this is a Docker-memory-limit issue, not a Splice config issue.",
          "Open Docker Desktop → Settings → Resources → Memory, and raise to at least the per-version minimum shown in the pre-flight panel (re-open the create modal to see it).",
          "Apply & Restart Docker, then retry. Or pick a lighter Splice version in the picker — the catalogue lists per-version requirements.",
        ],
      };
    case "CONTAINER_UNHEALTHY":
      return {
        title: "One or more containers reported unhealthy",
        steps: [
          "Inspect the container health panel (it shows live state per container).",
          "Tail the failing container's logs: `dpm localnet container logs <inst> <service>`.",
          "Common causes: postgres connection limit, splice waiting on canton, ledger API not ready.",
        ],
      };
    case "SYNCHRONIZER_BOOTSTRAP_FAILED":
      return {
        title: "The synchronizer bootstrap failed",
        steps: [
          "Read the bootstrap log: `dpm localnet logs <inst> --service multi-sync-startup --tail all`.",
          "If it says the synchronizer was already initialised, remove the instance with `dpm localnet remove <inst>` and create it again.",
          "Otherwise check the sequencer and mediator side: `dpm localnet logs <inst> --service canton`.",
        ],
      };
    case "REMOTE_CONFIG_UNSUPPORTED":
      return {
        title: "The LocalNet config names a remote host",
        steps: [
          "DevKit starts a LocalNet on this machine only, not on the host in the `remote` block.",
          "To start it here, remove the `remote` block from the file, or run `dpm localnet up <inst> --file <file> --ignore-remote`.",
        ],
      };
    case "CONFIG_SAVE_FAILED":
      return {
        title: "The plan of the LocalNet config was not saved",
        steps: [
          "Check that the instance's folder under ~/.canton-devkit/localnet is writable and that its disk has free space.",
          "Then run `dpm localnet up <inst>` again, or `dpm localnet config apply <inst>` when the instance is running, with `--file <file>` if you changed the file. The instance keeps its data.",
        ],
      };
    case "PROVISION_FAILED":
      return {
        title: "The LocalNet is up, but not everything the config declares was created",
        steps: [
          "The message names the party, user, wallet or package that failed. `localnetconfig/provision.json` in the instance's folder under ~/.canton-devkit/localnet lists what was done before it.",
          "For a package, check its project or DAR under `packages` in the file. Building a project needs `dpm` or `daml` on the PATH of DevKit.",
          "Then run `dpm localnet up <inst>` again, or `dpm localnet config apply <inst>` when the instance is running, with `--file <file>` if you changed the file. Both keep the ledger data and create only what is missing.",
        ],
      };
    case "VERIFY_FAILED":
      return {
        title: "The LocalNet is up, but it does not match what its config declares",
        steps: [
          "Run `dpm localnet config verify <inst>`. It checks the instance again and lists each failed check with the commands that repair it.",
          "If something is missing, run `dpm localnet config apply <inst>`. It creates only what is missing, and the instance keeps running.",
        ],
      };
    case "PREFLIGHT_FAILED":
    case undefined:
      return null;
    default:
      return null;
  }
}

export function remediationWhileApplying(name: string, code?: ErrorCode): Partial<Remediation> | null {
  switch (code) {
    case "CONFIG_SAVE_FAILED":
      return {
        steps: [
          `Check that the folder of ${name} under ~/.canton-devkit/localnet is writable and that its disk has free space.`,
          "Then apply the file again. The ledger data is kept.",
        ],
      };
    case "PROVISION_FAILED":
      return {
        steps: [
          "For a package, check its project or DAR under `packages` in the file. Building a project needs `dpm` or `daml` on the PATH of DevKit.",
          "Then apply the file again. That creates only what is missing and keeps the ledger data.",
        ],
      };
    case "VERIFY_FAILED":
      return {
        steps: [
          "The failed checks are listed below, with the commands that repair them.",
          "If something is missing, apply the file again. That creates only what is missing.",
        ],
      };
    default: {
      const advice = remediationForCode(code);
      return advice && { ...advice, steps: advice.steps.map((step) => step.replaceAll("<inst>", name)) };
    }
  }
}

export function withExistingInstance(name: string, command: string): string {
  return `To use the file with ${name} instead, run \`dpm localnet config apply ${name} --file <file>\` if it is running, or ${command} if it is not. Both keep the ledger data, and name the command for a change they refuse.`;
}

export function remediationForRefusedConfig(refusal: unknown, name: string, command: string): Remediation {
  if (!(refusal instanceof ApiError)) {
    return {
      title: "The request did not reach the server",
      steps: ["Check that `dpm localnet ui` is still running, then try again. The form keeps the file."],
    };
  }
  const { code, message, remediation = [] } = refusal;
  switch (code) {
    case "INSTANCE_EXISTS":
      return {
        title: message,
        steps: [
          "Pick another name: the form creates a new instance.",
          withExistingInstance(name, `\`${command}\``),
        ],
      };
    case "INSTANCE_RUNNING":
      return {
        title: message,
        steps: [`There is nothing left to start. Close this form and open ${name} from All instances.`],
      };
    case "INSTANCE_CREATING":
      return {
        title: message,
        steps: [`Pick another name, or try again once the operation on ${name} is done.`],
      };
    case "REQUEST_TOO_LARGE":
      return { title: message, steps: [...remediation, "Use the CLI command below: it does not send the file."] };
    default:
      return { title: message, steps: remediation };
  }
}
