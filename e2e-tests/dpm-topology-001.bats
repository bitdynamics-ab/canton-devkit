#!/usr/bin/env bats

setup_file() {
  bats_load_library bats-support
  bats_load_library bats-assert
  load 'test_helper/dpm'

  dpm_available || skip "dpm not found on PATH (DPM=${DPM:-dpm})"

  if [ -z "${DPM_SKIP_BUILD:-}" ] && [ -z "${CDK_BIN:-}" ]; then
    make -C "$DPM_REPO_ROOT" build >&2
  fi
  COMPONENT_DIR="$(dpm_build_component)"
  export COMPONENT_DIR
}

setup() {
  bats_load_library bats-support
  bats_load_library bats-assert
  load 'test_helper/dpm'

  dpm_available || skip "dpm not found on PATH (DPM=${DPM:-dpm})"
  command -v jq >/dev/null || fail "jq not found on PATH"

  PROJECT_DIR="$(dpm_make_project "$COMPONENT_DIR")"
  mkdir -p "${PROJECT_DIR}/topology"
  printf 'version: 1\nspliceVersion: 0.10.2\nvalidators: [{name: alpha}, {name: beta}]\n' > "${PROJECT_DIR}/topology/localnet.yaml"
}

teardown() {
  [ -n "${PROJECT_DIR:-}" ] && rm -rf "$PROJECT_DIR"
}

plan_packages() {
  jq -r '[.plan.packages[] | .path + " " + (.dars | map(.name) | join(",")) + " " + (.upload_to | join(","))] | join(";")'
}

@test "DPM-TOPOLOGY-001: a file without packages plans the project's DARs under dpm" {
  cd "${PROJECT_DIR}/topology"
  run "$DPM" localnet topology plan localnet.yaml --format json
  assert_success
  run plan_packages <<<"$output"
  assert_output "${PROJECT_DIR} e2e-dpm-dar alpha,beta"
}

@test "DPM-TOPOLOGY-001: packages: project plans the project's DARs under dpm" {
  printf 'packages: project\n' >> "${PROJECT_DIR}/topology/localnet.yaml"
  cd "${PROJECT_DIR}/topology"
  run "$DPM" localnet topology plan localnet.yaml --format json
  assert_success
  run plan_packages <<<"$output"
  assert_output "${PROJECT_DIR} e2e-dpm-dar alpha,beta"
}

@test "DPM-TOPOLOGY-001: an explicit package list overrides the project" {
  printf 'packages:\n  - dar: ../ext.dar\n    uploadTo: [beta]\n' >> "${PROJECT_DIR}/topology/localnet.yaml"
  : > "${PROJECT_DIR}/ext.dar"
  cd "${PROJECT_DIR}/topology"
  run "$DPM" localnet topology plan localnet.yaml --format json
  assert_success
  run plan_packages <<<"$output"
  assert_output "${PROJECT_DIR}/ext.dar ext beta"
}

@test "DPM-TOPOLOGY-001: outside dpm, a file without packages plans none" {
  cd "${PROJECT_DIR}/topology"
  run env -u DAML_PACKAGE "${CDK_BIN:-${DPM_REPO_ROOT}/bin/canton-devkit}" localnet topology plan localnet.yaml --format json
  assert_success
  run jq -r '.plan.packages | length' <<<"$output"
  assert_output "0"
}
