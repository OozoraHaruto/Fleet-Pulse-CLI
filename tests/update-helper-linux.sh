#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
helper="$repo_root/packaging/linux/update-helper.sh"
tmp_dir="$(mktemp -d)"
trap 'if [ "${KEEP_TMP:-false}" = true ]; then printf "%s\n" "$tmp_dir"; else rm -rf "$tmp_dir"; fi' EXIT

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

make_binary() {
  path="$1"
  fixture_version="$2"
  label="$3"
  cat >"$path" <<EOF
#!/bin/sh
if [ "\${1:-}" = version ]; then
  [ -z "\${EVENT_LOG:-}" ] || printf '$label\\n' >>"\$EVENT_LOG"
  printf 'FleetPulse $fixture_version\\n'
  exit 0
fi
exit 2
EOF
  chmod 0700 "$path"
}

write_manifest() {
  manifest_mode="$1"
  service=
  [ "$manifest_mode" != service ] || service=fleetpulse.service
  {
    printf 'format\t1\n'
    printf 'parent_pid\t%s\n' "${manifest_parent_pid:-99999999}"
    printf 'version\t%s\n' "${manifest_version:-v1.1.0}"
    printf 'source\t%s\n' "$source"
    printf 'target\t%s\n' "$target"
    printf 'backup\t%s\n' "$backup"
    printf 'mode\t%s\n' "$manifest_mode"
    printf 'service\t%s\n' "$service"
    printf 'installer\t%s\n' "$installer"
    printf 'result\t%s\n' "$result"
    printf 'temp_root\t%s\n' "$stage"
  } >"$manifest"
  chmod 0600 "$manifest"
}

make_fakes() {
  cat >"$fake_bin/stat" <<'EOF'
#!/bin/sh
format=$2
path=$3
case "$format" in
  %d:%i) /usr/bin/stat -c '%d:%i' "$path" ;;
  %d:%i:%u:%a:%s:%y) /usr/bin/stat -c '%d:%i:%u:%a:%s:%y' "$path" ;;
  %u) /usr/bin/stat -c '%u' "$path" ;;
  %a) /usr/bin/stat -c '%a' "$path" ;;
  *) exit 1 ;;
esac
EOF
  cat >"$fake_bin/cat" <<'EOF'
#!/bin/sh
if [ "${SWAP_MANIFEST_ON_REOPEN:-false}" = true ] && [ "$1" = "$TEST_MANIFEST" ]; then
  count=0
  [ ! -f "$CAT_STATE" ] || count="$(/bin/cat "$CAT_STATE")"
  count=$((count + 1))
  printf '%s\n' "$count" >"$CAT_STATE"
  if [ "$count" -eq 2 ]; then
    printf '\n' >>"$TEST_MANIFEST"
  fi
fi
/bin/cat "$@"
EOF
  cat >"$fake_bin/mv" <<'EOF'
#!/bin/sh
src=
dest=
for value in "$@"; do src=$dest; dest=$value; done
if [ "$src" = "$TEST_TARGET" ] && [ "$dest" = "$TEST_BACKUP" ]; then
  [ "${FAIL_BACKUP_MV:-false}" != true ] || exit 1
  /bin/mv "$@" || exit 1
  if [ "${SIGNAL_AFTER_BACKUP:-false}" = true ] || [ "${SIGNAL_BEFORE_BACKUP_FLAG:-false}" = true ]; then kill -HUP "$PPID"; /bin/sleep 1; fi
  exit 0
fi
if [ "$dest" = "$TEST_RESULT" ] && [ "${FAIL_RESULT_MV:-false}" = true ]; then exit 1; fi
/bin/mv "$@"
EOF
  cat >"$fake_bin/rm" <<'EOF'
#!/bin/sh
last=
for value in "$@"; do last=$value; done
if [ "$last" = "$TEST_TARGET" ]; then
  printf 'remove\n' >>"$EVENT_LOG"
  [ "${FAIL_TARGET_REMOVE:-false}" != true ] || exit 1
fi
/bin/rm "$@"
EOF
  cat >"$fake_bin/install" <<'EOF'
#!/bin/sh
src=
dest=
for value in "$@"; do src=$dest; dest=$value; done
if [ "$src" = "$TEST_BACKUP" ] && [ "$dest" = "$TEST_TARGET" ]; then
  printf 'restore\n' >>"$EVENT_LOG"
  [ "${FAIL_RESTORE:-false}" != true ] || exit 1
  if [ "${SIGNAL_DURING_ROLLBACK:-false}" = true ]; then kill -TERM "$PPID"; /bin/sleep 1; fi
fi
/usr/bin/install "$@"
EOF
  cat >"$fake_bin/cp" <<'EOF'
#!/bin/sh
src=
dest=
for value in "$@"; do src=$dest; dest=$value; done
if [ "$dest" = "$TEST_TARGET" ] && [ "${FAIL_COPY:-false}" = true ]; then exit 1; fi
/bin/cp "$@"
EOF
  cat >"$fake_bin/chmod" <<'EOF'
#!/bin/sh
/bin/chmod "$@"
EOF
  cat >"$fake_bin/mkdir" <<'EOF'
#!/bin/sh
/bin/mkdir "$@"
EOF
  cat >"$fake_bin/cmp" <<'EOF'
#!/bin/sh
/usr/bin/cmp "$@"
EOF
   cat >"$fake_bin/sha256sum" <<'EOF'
#!/bin/sh
if [ "${SWAP_MANIFEST_ON_REOPEN:-false}" = true ] && { [ "$1" = "$TEST_MANIFEST" ] || [ "$1" = - ]; }; then
  count=0
  [ ! -f "$SHA_STATE" ] || count="$(/bin/cat "$SHA_STATE")"
  count=$((count + 1))
  printf '%s\n' "$count" >"$SHA_STATE"
  if [ "$count" -eq 2 ]; then printf '\n' >>"$TEST_MANIFEST"; fi
fi
if [ "$1" = - ]; then
  /usr/bin/sha256sum
else
  /usr/bin/sha256sum "$@"
fi
EOF
  cat >"$fake_bin/sleep" <<'EOF'
#!/bin/sh
/bin/sleep "$@"
EOF
  cat >"$fake_bin/sync" <<'EOF'
#!/bin/sh
if [ "${FAIL_RESULT_SYNC:-false}" = true ]; then exit 1; fi
/usr/bin/sync "$@" 2>/dev/null || /usr/bin/sync
EOF
  cat >"$fake_bin/systemctl" <<'EOF'
#!/bin/sh
command=$1
if [ "$command" = daemon-reload ] || [ "$command" = enable ]; then exit 0; fi
if [ "$command" = stop ]; then
  count=0
  [ ! -f "$MANAGER_STATE" ] || count="$(/bin/cat "$MANAGER_STATE")"
  count=$((count + 1))
  printf '%s\n' "$count" >"$MANAGER_STATE"
  if [ "$count" -eq 1 ]; then
    printf 'stop-initial\n' >>"$EVENT_LOG"
    [ "${FAIL_STOP:-false}" != true ] || exit 1
  else
    printf 'stop-new\n' >>"$EVENT_LOG"
  fi
  exit 0
fi
if [ "$command" = show ]; then
  count=0
  [ ! -f "$MANAGER_STATE" ] || count="$(/bin/cat "$MANAGER_STATE")"
  if [ "${FAIL_STOP_CONFIRM:-false}" = true ] || { [ "${FAIL_ROLLBACK_STOP_CONFIRM:-false}" = true ] && [ "$count" -gt 1 ]; }; then printf 'active\n'; else printf 'inactive\n'; fi
  exit 0
fi
if [ "$command" = start ]; then
  if [ "${FAIL_START_ONCE:-false}" = true ] && [ ! -f "$MANAGER_STATE.start" ]; then
    : >"$MANAGER_STATE.start"
    printf 'start-new-failed\n' >>"$EVENT_LOG"
    exit 1
  fi
  if [ "${UPDATE_START:-false}" = true ]; then printf 'start-new\n' >>"$EVENT_LOG"; else printf 'start-old\n' >>"$EVENT_LOG"; fi
  exit 0
fi
exit 2
EOF
  chmod 0700 "$fake_bin"/*
}

setup_case() {
  name="$1"
  mode="${2:-standalone}"
  case_dir="$tmp_dir/$name"
  stage="$case_dir/stage"
  payload="$stage/package/payload"
  fake_bin="$case_dir/bin"
  target="$case_dir/fleetpulse"
  backup="$target.old"
  source="$payload/fleetpulse-new"
  installer="$payload/install.sh"
  result_parent="$stage/records"
  result="$result_parent/result.txt"
  manifest="$stage/apply.manifest"
  event_log="$case_dir/events.log"
  manager_state="$case_dir/manager-state"
  cat_state="$case_dir/cat-state"
  sha_state="$case_dir/sha-state"
  mkdir -p "$payload" "$result_parent" "$fake_bin"
  chmod 0700 "$case_dir" "$stage" "$stage/package" "$payload" "$result_parent" "$fake_bin"
  : >"$event_log"
  make_binary "$target" v1.0.0 verify-old
  make_binary "$source" v1.1.0 verify-new
  cat >"$installer" <<'EOF'
#!/usr/bin/env sh
printf 'installer\n' >>"$EVENT_LOG"
[ "${FAIL_INSTALLER:-false}" != true ] || exit 1
install -m 0700 "$1" "$TEST_TARGET"
EOF
  chmod 0700 "$installer"
  printf 'service\n' >"$payload/fleetpulse.service"
  chmod 0600 "$payload/fleetpulse.service"
  printf 'archive\n' >"$stage/downloaded-archive.tar.gz"
  printf 'archive\n' >"$stage/fleetpulse-v1.1.0-linux-amd64.tar.gz"
  printf 'keep\n' >"$stage/fleetpulse-v1.1.0-linux-amd64.tar.gz.keep"
  chmod 0600 "$stage/downloaded-archive.tar.gz" "$stage/fleetpulse-v1.1.0-linux-amd64.tar.gz" "$stage/fleetpulse-v1.1.0-linux-amd64.tar.gz.keep"
  make_fakes
  write_manifest "$mode"
}

run_helper() {
  TEST_MODE=1 FLEETPULSE_TEST_COMMAND_ROOT="$fake_bin" PATH=/nonexistent \
  EVENT_LOG="$event_log" MANAGER_STATE="$manager_state" CAT_STATE="$cat_state" SHA_STATE="$sha_state" INSTALL_CMD="$fake_bin/install" \
  TEST_TARGET="$target" TEST_BACKUP="$backup" TEST_RESULT="$result" TEST_MANIFEST="$manifest" \
  /bin/sh "$helper" "$manifest"
}

assert_version() {
  got="$(EVENT_LOG= "$1" version)"
  [ "$got" = "FleetPulse $2" ] || fail "$1 version was $got, want FleetPulse $2"
}

assert_result() {
  [ -f "$result" ] || fail "missing result"
  [ "$(/bin/cat "$result")" = "$1" ] || fail "result was $(/bin/cat "$result"), want $1"
}

assert_exit() {
  want=$1
  shift
  set +e
  "$@" >/dev/null 2>"$case_dir/stderr"
  got=$?
  set -e
  [ "$got" -eq "$want" ] || fail "exit was $got, want $want"
}

assert_rejected() {
  assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  [ ! -e "$backup" ] || fail "$1 changed backup"
  if [ -f "$result" ]; then
    [ "$(/bin/cat "$result")" = "recovery-required $1 target=$target backup=$backup source=$source" ] || fail "result was $(/bin/cat "$result"), want recovery-required $1"
  fi
}

test_manifest_binding_and_validation() {
  setup_case lexical-alias
  installer="$source"
  write_manifest standalone
  assert_rejected invalid-manifest
  setup_case hardlink-alias
  /bin/rm "$installer"
  /bin/ln "$source" "$installer"
  assert_rejected invalid-manifest
  setup_case target-under-stage
  target="$stage/fleetpulse"
  backup="$target.old"
  make_binary "$target" v1.0.0 verify-old
  write_manifest standalone
  assert_rejected invalid-manifest
  setup_case manifest-swap
  SWAP_MANIFEST_ON_REOPEN=true assert_rejected manifest-changed
  setup_case nested-mode
  chmod 0770 "$stage/package"
  assert_rejected invalid-staging
  setup_case overflow
  manifest_version=v18446744073709551616.1.1
  write_manifest standalone
  unset manifest_version
  assert_rejected invalid-manifest
  setup_case uint64-max
  make_binary "$source" v18446744073709551615.1.1 verify-new
  manifest_version=v18446744073709551615.1.1
  write_manifest standalone
  unset manifest_version
  run_helper >/dev/null
  assert_result "success v18446744073709551615.1.1"
  setup_case test-mode-required
  cat >"$fake_bin/cat" <<EOF
#!/bin/sh
printf 'fake-cat-used\n' >>"$case_dir/fake-used"
exit 1
EOF
  chmod 0700 "$fake_bin/cat"
  set +e
  FLEETPULSE_TEST_COMMAND_ROOT="$fake_bin" PATH=/nonexistent /bin/sh "$helper" "$manifest" >/dev/null 2>"$case_dir/stderr"
  status=$?
  set -e
  [ "$status" -eq 0 ] || fail "production helper should run with real binaries, got exit $status: $(/bin/cat "$case_dir/stderr")"
  [ ! -e "$case_dir/fake-used" ] || fail "test command root was launcher-usable"
  setup_case injection
  evil="$case_dir/evil"
  cat >"$evil" <<EOF
#!/bin/sh
: >"$case_dir/injected"
EOF
  chmod 0700 "$evil"
  FLEETPULSE_RM_CMD="$evil" run_helper >/dev/null
  [ ! -e "$case_dir/injected" ] || fail "production command environment was executed"
}

test_success_modes_and_cleanup() {
  setup_case standalone-success
  run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_version "$backup" v1.0.0
  assert_result "success v1.1.0"
  private_root="$(/usr/bin/find "$case_dir" -maxdepth 1 -type d -name '.fleetpulse-private-*' -print)"
  [ -n "$private_root" ] || fail "private root missing"
  [ ! -e "$private_root/source" ] && [ ! -e "$private_root/installer" ] || fail "private payload cleanup incomplete"
  [ ! -e "$source" ] && [ ! -e "$installer" ] && [ ! -e "$stage/downloaded-archive.tar.gz" ] && [ ! -e "$stage/fleetpulse-v1.1.0-linux-amd64.tar.gz" ] || fail "staged payload cleanup incomplete"
  [ -f "$stage/fleetpulse-v1.1.0-linux-amd64.tar.gz.keep" ] || fail "archive cleanup removed unsafe suffix"
  [ -f "$private_root/result" ] && [ -f "$manifest" ] && [ -f "$result" ] || fail "records were removed"
  setup_case service-success service
  run_helper >/dev/null
  assert_result "success v1.1.0"
  /usr/bin/cmp -s "$event_log" <(printf '%s\n' verify-old stop-initial installer verify-new start-new) || fail "service success order mismatch"
}

test_real_linux_installer_path() {
  setup_case real-installer service
  target="$case_dir/prefix/bin/fleetpulse"
  backup="$target.old"
  /bin/mkdir -p "${target%/*}"
  chmod 0700 "$case_dir/prefix" "${target%/*}"
  make_binary "$target" v1.0.0 verify-old
  cat >"$source" <<'EOF'
#!/bin/sh
if [ "${1:-}" = version ]; then printf 'FleetPulse v1.1.0\n'; exit 0; fi
if [ "${1:-}" = token ] && [ "${2:-}" = show ]; then [ -f "${4:-}" ]; exit; fi
if [ "${1:-}" = token ] && [ "${2:-}" = rotate ]; then : >"${4:-}"; exit 0; fi
exit 2
EOF
  chmod 0700 "$source"
  /bin/cp "$repo_root/packaging/linux/install.sh" "$installer"
  chmod 0700 "$installer"
  write_manifest service
  cat >"$fake_bin/install" <<'EOF'
#!/bin/sh
last=
for value in "$@"; do last=$value; done
[ "$last" != /etc/systemd/system/fleetpulse.service ] || exit 0
args=
while [ "$#" -gt 0 ]; do
  case "$1" in -o|-g) shift 2 ;; *) args="$args '$1'"; shift ;; esac
done
eval "/usr/bin/install $args"
EOF
  cat >"$fake_bin/id" <<'EOF'
#!/bin/sh
exit 0
EOF
  cat >"$fake_bin/useradd" <<'EOF'
#!/bin/sh
exit 0
EOF
  cat >"$fake_bin/grep" <<'EOF'
#!/bin/sh
exit 1
EOF
  cat >"$fake_bin/chown" <<'EOF'
#!/bin/sh
exit 0
EOF
  cat >"$fake_bin/mktemp" <<'EOF'
#!/bin/sh
/usr/bin/mktemp "$@"
EOF
  chmod 0700 "$fake_bin/id" "$fake_bin/useradd" "$fake_bin/grep" "$fake_bin/chown" "$fake_bin/mktemp"
  PREFIX="$case_dir/prefix" CONFIG_DIR="$case_dir/config" STATE_DIR="$case_dir/state" LOG_DIR="$case_dir/log" run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_result "success v1.1.0"
}

test_apply_failures() {
  setup_case installer-failure service
  FAIL_INSTALLER=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back installer-failed"
  setup_case start-failure service
  FAIL_START_ONCE=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back service-start-failed"
  setup_case verification-failure service
  make_binary "$source" v1.2.0 verify-new
  assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back version-verification-failed"
  expected="$case_dir/expected"
  printf '%s\n' stop-new remove restore verify-old start-old >"$expected"
  /usr/bin/tail -n 5 "$event_log" | /usr/bin/cmp -s - "$expected" || fail "rollback order mismatch"
}

test_recovery_failures() {
  setup_case backup-rename-failure service
  FAIL_BACKUP_MV=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back backup-create-failed"
  setup_case rename-window-signal
  SIGNAL_BEFORE_BACKUP_FLAG=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back interrupted"
  setup_case restore-failure service
  make_binary "$source" v1.2.0 verify-new
  FAIL_RESTORE=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required ' "$result" || fail "restore failure recovery missing"
  setup_case target-remove service
  make_binary "$source" v1.2.0 verify-new
  FAIL_TARGET_REMOVE=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required ' "$result" || fail "target remove recovery missing"
  setup_case stop-confirm service
  FAIL_STOP_CONFIRM=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back service-stop-failed"
  setup_case rollback-stop-confirm service
  FAIL_START_ONCE=true FAIL_ROLLBACK_STOP_CONFIRM=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required service-stop-failed ' "$result" || fail "rollback stop confirmation recovery missing"
  setup_case signal-after-backup
  SIGNAL_AFTER_BACKUP=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  assert_result "rolled-back interrupted"
  setup_case rollback-signal service
  make_binary "$source" v1.2.0 verify-new
  SIGNAL_DURING_ROLLBACK=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required interrupted-during-rollback ' "$result" || fail "rollback signal recovery missing"
}

test_result_failures() {
  setup_case result-rename
  FAIL_RESULT_MV=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  [ ! -e "$result" ] || fail "result rename failure left success"
  /usr/bin/grep -q 'recovery-required result-write-failed' "$case_dir/stderr" || fail "result failure missing stderr recovery"
  setup_case result-sync
  FAIL_RESULT_SYNC=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  [ ! -e "$result" ] || fail "result sync failure left success"
}

test_early_result_path_validation() {
  setup_case early-validate-malformed-version
  manifest_version=not-a-version
  write_manifest standalone
  unset manifest_version
  evil_result="$case_dir/evil-result"
  printf 'evil\n' >"$evil_result"
  original_result="$result"
  result="$evil_result"
  write_manifest standalone
  result="$original_result"
  set +e
  FLEETPULSE_TEST_COMMAND_ROOT="$fake_bin" PATH=/nonexistent \
  EVENT_LOG="$event_log" MANAGER_STATE="$manager_state" CAT_STATE="$cat_state" SHA_STATE="$sha_state" \
  TEST_TARGET="$target" TEST_BACKUP="$backup" TEST_RESULT="$result" TEST_MANIFEST="$manifest" \
  /bin/sh "$helper" "$manifest" >/dev/null 2>"$case_dir/stderr"
  status=$?
  set -e
  [ "$status" -eq 2 ] || fail "malformed version should exit 2, got $status"
  [ "$(/bin/cat "$evil_result")" = "evil" ] || fail "wrote to attacker-controlled result path"
}

test_sync_plain_macos_equivalent() {
  setup_case sync-plain-fail
  FAIL_RESULT_SYNC=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  [ ! -e "$result" ] || fail "sync failure should not write success"
}

test_xattr_absent_success() {
  setup_case xattr-absent
  run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_result "success v1.1.0"
  /usr/bin/grep -q '^xattr$' "$event_log" || fail "xattr should have been called"
}

test_xattr_real_failure_rollback() {
  setup_case xattr-real-fail
  FAIL_XATTR_ONCE=true
  setup_case xattr-real-fail-rollback
  FAIL_XATTR_ONCE=true assert_exit 2 run_helper
  /usr/bin/grep -q 'recovery-required' "$result" || fail "xattr real failure should write recovery"
}

test_manifest_digest_binding() {
  setup_case digest-binding
  run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_result "success v1.1.0"
  setup_case digest-binding-swap
  SWAP_MANIFEST_ON_REOPEN=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  /usr/bin/grep -q 'recovery-required manifest-changed' "$result" || fail "digest binding swap should detect change"
}

test_copy_hash_verification() {
  setup_case copy-hash-ok
  run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_result "success v1.1.0"
}

test_result_publication_recheck() {
  setup_case result-recheck
  run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_result "success v1.1.0"
}

test_production_user_owned_standalone() {
  case_dir="$tmp_dir/prod-user-owned"
  stage="$case_dir/stage"
  payload="$stage/package/payload"
  target="$case_dir/fleetpulse"
  backup="$target.old"
  source="$payload/fleetpulse-new"
  installer="$payload/install.sh"
  result="$stage/records/result.txt"
  manifest="$stage/apply.manifest"
  mkdir -p "$payload" "$stage/records"
  chmod 0700 "$case_dir" "$stage" "$stage/package" "$payload" "$stage/records"
  make_binary "$target" v1.0.0 verify-old
  make_binary "$source" v1.1.0 verify-new
  cat >"$installer" <<'EOF'
#!/usr/bin/env sh
exit 0
EOF
  chmod 0700 "$installer"
  printf 'service\n' >"$payload/fleetpulse.service"
  chmod 0600 "$payload/fleetpulse.service"
  {
    printf 'format\t1\n'
    printf 'parent_pid\t99999999\n'
    printf 'version\tv1.1.0\n'
    printf 'source\t%s\n' "$source"
    printf 'target\t%s\n' "$target"
    printf 'backup\t%s\n' "$backup"
    printf 'mode\tstandalone\n'
    printf 'service\t\n'
    printf 'installer\t%s\n' "$installer"
    printf 'result\t%s\n' "$result"
    printf 'temp_root\t%s\n' "$stage"
  } >"$manifest"
  chmod 0600 "$manifest"
  set +e
  /bin/sh "$helper" "$manifest" >/dev/null 2>"$case_dir/stderr"
  status=$?
  set -e
  [ "$status" -eq 0 ] || fail "production user-owned standalone should succeed, got exit $status: $(/bin/cat "$case_dir/stderr")"
  assert_version "$target" v1.1.0
  [ -f "$backup" ] || fail "production user-owned standalone missing backup"
  [ "$(/bin/cat "$result")" = "success v1.1.0" ] || fail "production result was $(/bin/cat "$result")"
}

test_manifest_binding_and_validation
test_success_modes_and_cleanup
test_real_linux_installer_path
test_apply_failures
test_recovery_failures
test_result_failures
test_early_result_path_validation
test_sync_plain_macos_equivalent
test_manifest_digest_binding
test_copy_hash_verification
test_result_publication_recheck
test_production_user_owned_standalone
printf 'PASS: Linux update helper hardening scenarios\n'
