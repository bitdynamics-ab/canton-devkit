#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
SCRATCH_ROOT="$REPO_ROOT/.tmp/verify-canton-devkit"
EVIDENCE_ROOT="$REPO_ROOT/artifacts/verify-canton-devkit"
BINARY="$REPO_ROOT/bin/canton-devkit"

die() {
  echo "ERROR: $*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage: control-devkit.sh <command> [options]

Commands:
  launch  [--run-id <id>] [--ui-bundle] [--no-build]
  doctor  [--run-id <id>]
  cli     [--run-id <id>] [--evidence <relpath>] -- <canton-devkit args...>
  http    [--run-id <id>] [--evidence <relpath>] [-X METHOD] [--origin auto|none|<url>] [--host <host>] [-d <json>] <path>
  cleanup [--run-id <id>]

Scratch state lives under ./.tmp/verify-canton-devkit/<run-id>/.
Proof artifacts live under ./artifacts/verify-canton-devkit/<run-id>/ and survive cleanup.
EOF
}

resolve_run_id() {
  local explicit="${1:-}"
  if [[ -n "$explicit" ]]; then
    echo "$explicit"
    return
  fi
  if [[ -n "${VERIFY_RUN_ID:-}" ]]; then
    echo "$VERIFY_RUN_ID"
    return
  fi
  if [[ -f "$SCRATCH_ROOT/current-run-id" ]]; then
    cat "$SCRATCH_ROOT/current-run-id"
    return
  fi
  die "no active run-id; run launch first or pass --run-id <id>"
}

load_env() {
  local run_id="$1"
  local env_file="$SCRATCH_ROOT/$run_id/env.sh"
  [[ -f "$env_file" ]] || die "run state not found: $env_file (run launch first)"
  # shellcheck disable=SC1090
  source "$env_file"
}

cmd_launch() {
  local run_id=""
  local ui_bundle=0
  local no_build=0

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --run-id) run_id="$2"; shift 2 ;;
      --ui-bundle) ui_bundle=1; shift ;;
      --no-build) no_build=1; shift ;;
      -h|--help) usage; exit 0 ;;
      *) die "unknown launch option: $1" ;;
    esac
  done

  if [[ -z "$run_id" ]]; then
    run_id="$(date -u +%Y%m%dT%H%M%SZ)-$$"
  fi

  local scratch_dir="$SCRATCH_ROOT/$run_id"
  local evidence_dir="$EVIDENCE_ROOT/$run_id"
  local registry_dir="$scratch_dir/registry"
  local telemetry_dir="$scratch_dir/telemetry"
  local ui_log="$scratch_dir/ui.log"

  mkdir -p "$registry_dir" "$telemetry_dir" "$evidence_dir"

  if [[ "$no_build" -eq 0 ]]; then
    if [[ "$ui_bundle" -eq 1 ]]; then
      make -C "$REPO_ROOT" ui >&2
    else
      make -C "$REPO_ROOT" build >&2
    fi
  fi

  [[ -x "$BINARY" ]] || die "binary not found or not executable: $BINARY"

  local build_commit
  build_commit="$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
  local binary_version
  binary_version="$("$BINARY" version 2>&1 || true)"

  CANTON_DEVKIT_REGISTRY="$registry_dir" \
  CANTON_DEVKIT_TELEMETRY_DIR="$telemetry_dir" \
  NO_COLOR=1 \
    "$BINARY" localnet ui --port 0 --host 127.0.0.1 >"$ui_log" 2>&1 &
  local ui_pid=$!

  local ui_url=""
  for _ in $(seq 1 50); do
    if ! kill -0 "$ui_pid" 2>/dev/null; then
      echo "FAILED: UI server exited early. Log:" >&2
      cat "$ui_log" >&2
      exit 1
    fi
    ui_url="$(grep -oE 'http://127\.0\.0\.1:[0-9]+' "$ui_log" | head -n 1 || true)"
    if [[ -n "$ui_url" ]]; then
      break
    fi
    sleep 0.1
  done

  if [[ -z "$ui_url" ]]; then
    kill "$ui_pid" 2>/dev/null || true
    echo "FAILED: timed out waiting for UI bind URL. Log:" >&2
    cat "$ui_log" >&2
    exit 1
  fi

  local ready=0
  for _ in $(seq 1 50); do
    if curl -fsS "$ui_url/healthz" >/dev/null 2>&1 && \
       curl -fsS "$ui_url/api/version" | jq -e '.name == "canton-devkit" and (.schema_version | type == "number")' >/dev/null 2>&1; then
      ready=1
      break
    fi
    sleep 0.1
  done

  if [[ "$ready" -ne 1 ]]; then
    kill "$ui_pid" 2>/dev/null || true
    echo "FAILED: UI server bound $ui_url but failed readiness probe. Log:" >&2
    cat "$ui_log" >&2
    exit 1
  fi

  local bundle_mode="real"
  if curl -fsS "$ui_url/" | grep -q "DEVKIT_FRONTEND_PLACEHOLDER"; then
    bundle_mode="placeholder"
  fi

  cat >"$scratch_dir/env.sh" <<EOF
export VERIFY_RUN_ID="$run_id"
export UI_URL="$ui_url"
export UI_PID="$ui_pid"
export CANTON_DEVKIT_REGISTRY="$registry_dir"
export CANTON_DEVKIT_TELEMETRY_DIR="$telemetry_dir"
export SCRATCH_DIR="$scratch_dir"
export EVIDENCE_DIR="$evidence_dir"
export BINARY="$BINARY"
export BUILD_COMMIT="$build_commit"
export BUNDLE_MODE="$bundle_mode"
EOF

  echo "$run_id" >"$SCRATCH_ROOT/current-run-id"

  cat <<EOF
OK: launched canton-devkit verification session
  run_id:        $run_id
  ui_url:        $ui_url
  ui_pid:        $ui_pid
  binary:        $BINARY ($binary_version)
  bundle_mode:   $bundle_mode
  registry:      $registry_dir
  evidence_dir:  $evidence_dir
  env_file:      $scratch_dir/env.sh
EOF
}

cmd_doctor() {
  local run_id=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --run-id) run_id="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) die "unknown doctor option: $1" ;;
    esac
  done

  run_id="$(resolve_run_id "$run_id")"
  load_env "$run_id"

  local failed=0

  if kill -0 "$UI_PID" 2>/dev/null; then
    echo "OK   process: ui pid $UI_PID is running"
  else
    echo "FAILED process: ui pid $UI_PID is not running"
    failed=1
  fi

  if [[ -x "$BINARY" ]]; then
    local ver
    ver="$("$BINARY" version 2>&1 || true)"
    if [[ "$ver" == *"$BUILD_COMMIT"* ]]; then
      echo "OK   binary: $ver"
    else
      echo "WARN binary: $ver (expected commit $BUILD_COMMIT)"
    fi
  else
    echo "FAILED binary: missing $BINARY"
    failed=1
  fi

  local health_body
  if health_body="$(curl -fsS "$UI_URL/healthz" 2>/dev/null)" && [[ "$health_body" == "ok" ]]; then
    echo "OK   healthz: $UI_URL/healthz returned ok"
  else
    echo "FAILED healthz: $UI_URL/healthz did not return ok"
    failed=1
  fi

  local version_json want_schema
  want_schema="$(sed -nE 's/^export const SCHEMA_VERSION = ([0-9]+);.*/\1/p' "$REPO_ROOT/frontend/src/api.ts")"
  [[ -n "$want_schema" ]] || die "cannot read SCHEMA_VERSION from frontend/src/api.ts"
  if version_json="$(curl -fsS "$UI_URL/api/version" 2>/dev/null)" && \
     echo "$version_json" | jq -e --argjson want "$want_schema" '.name == "canton-devkit" and .schema_version == $want' >/dev/null 2>&1; then
    echo "OK   api/version: $(echo "$version_json" | jq -c .)"
  else
    echo "FAILED api/version: unexpected response: ${version_json:-<empty>}"
    failed=1
  fi

  if [[ "$CANTON_DEVKIT_REGISTRY" == "$SCRATCH_ROOT/"* ]]; then
    echo "OK   isolation: CANTON_DEVKIT_REGISTRY=$CANTON_DEVKIT_REGISTRY"
  else
    echo "FAILED isolation: registry path is not isolated: $CANTON_DEVKIT_REGISTRY"
    failed=1
  fi

  if [[ -d "$EVIDENCE_DIR" ]]; then
    echo "OK   evidence: $EVIDENCE_DIR"
  else
    echo "FAILED evidence: missing $EVIDENCE_DIR"
    failed=1
  fi

  echo "INFO bundle_mode: $BUNDLE_MODE (pass --ui-bundle to launch for real Vite SPA)"

  return "$failed"
}

cmd_cli() {
  local run_id=""
  local evidence=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --run-id) run_id="$2"; shift 2 ;;
      --evidence) evidence="$2"; shift 2 ;;
      --) shift; break ;;
      -h|--help) usage; exit 0 ;;
      *) die "unknown cli option: $1 (pass -- before canton-devkit args)" ;;
    esac
  done

  [[ $# -gt 0 ]] || die "cli requires arguments after --"
  run_id="$(resolve_run_id "$run_id")"
  load_env "$run_id"

  local out_file err_file
  out_file="$(mktemp "$SCRATCH_DIR/cli-stdout.XXXXXX")"
  err_file="$(mktemp "$SCRATCH_DIR/cli-stderr.XXXXXX")"

  local rc=0
  CANTON_DEVKIT_REGISTRY="$CANTON_DEVKIT_REGISTRY" \
  CANTON_DEVKIT_TELEMETRY_DIR="$CANTON_DEVKIT_TELEMETRY_DIR" \
  NO_COLOR=1 \
    "$BINARY" "$@" >"$out_file" 2>"$err_file" || rc=$?

  if [[ -n "$evidence" ]]; then
    local dest="$EVIDENCE_DIR/$evidence"
    mkdir -p "$(dirname "$dest")"
    {
      echo "run_id: $run_id"
      echo "timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
      echo "command: $BINARY $*"
      echo "registry: $CANTON_DEVKIT_REGISTRY"
      echo "exit_code: $rc"
      echo "--- stdout ---"
      cat "$out_file"
      echo "--- stderr ---"
      cat "$err_file"
    } >"$dest"
  fi

  cat "$out_file"
  if [[ -s "$err_file" ]]; then
    cat "$err_file" >&2
  fi
  rm -f "$out_file" "$err_file"
  return "$rc"
}

cmd_http() {
  local run_id=""
  local evidence=""
  local method="GET"
  local origin_mode="auto"
  local host_override=""
  local data=""

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --run-id) run_id="$2"; shift 2 ;;
      --evidence) evidence="$2"; shift 2 ;;
      -X|--method) method="$2"; shift 2 ;;
      --origin) origin_mode="$2"; shift 2 ;;
      --host) host_override="$2"; shift 2 ;;
      -d|--data) data="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      /*) break ;;
      *) die "unknown http option: $1" ;;
    esac
  done

  [[ $# -eq 1 ]] || die "http requires a single path argument starting with /"
  local path="$1"

  run_id="$(resolve_run_id "$run_id")"
  load_env "$run_id"

  local hdr_file body_file
  hdr_file="$(mktemp "$SCRATCH_DIR/http-hdr.XXXXXX")"
  body_file="$(mktemp "$SCRATCH_DIR/http-body.XXXXXX")"

  local curl_args=(-sS -D "$hdr_file" -o "$body_file" -w "%{http_code}" -X "$method")

  if [[ -n "$host_override" ]]; then
    curl_args+=(-H "Host: $host_override")
  fi

  case "$origin_mode" in
    auto)
      if [[ "$method" != "GET" && "$method" != "HEAD" && "$method" != "OPTIONS" ]]; then
        curl_args+=(-H "Origin: $UI_URL")
      fi
      ;;
    none)
      ;;
    *)
      curl_args+=(-H "Origin: $origin_mode")
      ;;
  esac

  if [[ -n "$data" ]]; then
    curl_args+=(-H "Content-Type: application/json" --data "$data")
  fi

  local status
  status="$(curl "${curl_args[@]}" "$UI_URL$path")"

  if [[ -n "$evidence" ]]; then
    local dest="$EVIDENCE_DIR/$evidence"
    mkdir -p "$(dirname "$dest")"
    {
      echo "run_id: $run_id"
      echo "timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
      echo "request: $method $UI_URL$path"
      echo "origin_mode: $origin_mode"
      if [[ -n "$host_override" ]]; then
        echo "host_override: $host_override"
      fi
      if [[ -n "$data" ]]; then
        echo "request_body: $data"
      fi
      echo "http_status: $status"
      echo "--- response headers ---"
      cat "$hdr_file"
      echo "--- response body ---"
      cat "$body_file"
    } >"$dest"
  fi

  echo "HTTP_STATUS=$status" >&2
  cat "$body_file"
  rm -f "$hdr_file" "$body_file"
}

cmd_cleanup() {
  local run_id=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --run-id) run_id="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) die "unknown cleanup option: $1" ;;
    esac
  done

  run_id="$(resolve_run_id "$run_id")"
  load_env "$run_id"

  # Must keep the registry on failure so orphaned containers stay removable.
  local list_json names
  list_json="$("$BINARY" localnet list --format json)" || die "cannot list instances; kept $SCRATCH_DIR"
  names="$(jq -r '.instances[].name' <<<"$list_json")" || die "cannot parse instance list; kept $SCRATCH_DIR"
  while IFS= read -r inst; do
    [[ -n "$inst" ]] || continue
    echo "INFO removing isolated instance: $inst"
    "$BINARY" localnet remove "$inst" --force </dev/null || die "failed to remove $inst; kept $SCRATCH_DIR, fix the cause and rerun cleanup"
  done <<<"$names"

  if ps -p "$UI_PID" -o args= 2>/dev/null | grep -qF "$BINARY localnet ui"; then
    kill -TERM "$UI_PID" 2>/dev/null || true
    for _ in $(seq 1 50); do
      kill -0 "$UI_PID" 2>/dev/null || break
      sleep 0.1
    done
    if kill -0 "$UI_PID" 2>/dev/null; then
      kill -KILL "$UI_PID" 2>/dev/null || true
    fi
    echo "OK   stopped ui pid $UI_PID"
  else
    echo "INFO ui pid $UI_PID already stopped"
  fi

  rm -rf "$SCRATCH_DIR"
  if [[ -f "$SCRATCH_ROOT/current-run-id" ]] && [[ "$(cat "$SCRATCH_ROOT/current-run-id")" == "$run_id" ]]; then
    rm -f "$SCRATCH_ROOT/current-run-id"
  fi

  local proof_count=0
  if [[ -d "$EVIDENCE_DIR" ]]; then
    proof_count="$(find "$EVIDENCE_DIR" -type f | wc -l | tr -d ' ')"
  fi
  echo "OK   removed scratch dir: $SCRATCH_DIR"
  echo "OK   preserved evidence dir: $EVIDENCE_DIR ($proof_count file(s))"
}

main() {
  [[ $# -gt 0 ]] || { usage; exit 1; }
  local cmd="$1"
  shift
  case "$cmd" in
    launch) cmd_launch "$@" ;;
    doctor) cmd_doctor "$@" ;;
    cli) cmd_cli "$@" ;;
    http) cmd_http "$@" ;;
    cleanup) cmd_cleanup "$@" ;;
    -h|--help) usage ;;
    *) die "unknown command: $cmd" ;;
  esac
}

main "$@"
