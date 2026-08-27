#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
helper="$repo_root/packaging/macos/update-helper.sh"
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
  manifest_mode=$1
  service=
  [ "$manifest_mode" != service ] || service=com.fleetpulse.agent
  {
    printf 'format\t1\n'; printf 'parent_pid\t%s\n' "${manifest_parent_pid:-99999999}"; printf 'version\t%s\n' "${manifest_version:-v1.1.0}"
    printf 'source\t%s\n' "$source"; printf 'target\t%s\n' "$target"; printf 'backup\t%s\n' "$backup"; printf 'mode\t%s\n' "$manifest_mode"
    printf 'service\t%s\n' "$service"; printf 'installer\t%s\n' "$installer"; printf 'result\t%s\n' "$result"; printf 'temp_root\t%s\n' "$stage"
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
  %d:%i:%u:%Lp:%z:%m) /usr/bin/stat -c '%d:%i:%u:%a:%s:%Y' "$path" ;;
  %u) /usr/bin/stat -c '%u' "$path" ;;
  %Lp) /usr/bin/stat -c '%a' "$path" ;;
  *) exit 1 ;;
esac
EOF
  cat >"$fake_bin/cat" <<'EOF'
#!/bin/sh
if [ "${SWAP_MANIFEST_ON_REOPEN:-false}" = true ] && [ "$1" = "$TEST_MANIFEST" ]; then
  count=0; [ ! -f "$CAT_STATE" ] || count="$(/bin/cat "$CAT_STATE")"; count=$((count + 1)); printf '%s\n' "$count" >"$CAT_STATE"
  [ "$count" -ne 2 ] || printf '\n' >>"$TEST_MANIFEST"
fi
/bin/cat "$@"
EOF
  cat >"$fake_bin/mv" <<'EOF'
#!/bin/sh
src=; dest=; for value in "$@"; do src=$dest; dest=$value; done
if [ "$src" = "$TEST_TARGET" ] && [ "$dest" = "$TEST_BACKUP" ]; then
  [ "${FAIL_BACKUP_MV:-false}" != true ] || exit 1
  /bin/mv "$@" || exit 1
  if [ "${SIGNAL_AFTER_BACKUP:-false}" = true ] || [ "${SIGNAL_BEFORE_BACKUP_FLAG:-false}" = true ]; then kill -HUP "$PPID"; /bin/sleep 1; fi
  exit 0
fi
[ "$dest" != "$TEST_RESULT" ] || [ "${FAIL_RESULT_MV:-false}" != true ] || exit 1
/bin/mv "$@"
EOF
  cat >"$fake_bin/rm" <<'EOF'
#!/bin/sh
last=; for value in "$@"; do last=$value; done
if [ "$last" = "$TEST_TARGET" ]; then printf 'remove\n' >>"$EVENT_LOG"; [ "${FAIL_TARGET_REMOVE:-false}" != true ] || exit 1; fi
/bin/rm "$@"
EOF
  cat >"$fake_bin/install" <<'EOF'
#!/bin/sh
src=; dest=; for value in "$@"; do src=$dest; dest=$value; done
if [ "$src" = "$TEST_BACKUP" ] && [ "$dest" = "$TEST_TARGET" ]; then
  printf 'restore\n' >>"$EVENT_LOG"; [ "${FAIL_RESTORE:-false}" != true ] || exit 1
  if [ "${SIGNAL_DURING_ROLLBACK:-false}" = true ]; then kill -TERM "$PPID"; /bin/sleep 1; fi
fi
/usr/bin/install "$@"
EOF
  cat >"$fake_bin/cp" <<'EOF'
#!/bin/sh
/bin/cp "$@"
EOF
  cat >"$fake_bin/chmod" <<'EOF'
#!/bin/sh
/bin/chmod "$@"
EOF
  cat >"$fake_bin/chown" <<'EOF'
#!/bin/sh
/bin/chown "$@"
EOF
  cat >"$fake_bin/mkdir" <<'EOF'
#!/bin/sh
/bin/mkdir "$@"
EOF
  cat >"$fake_bin/cmp" <<'EOF'
#!/bin/sh
/usr/bin/cmp "$@"
EOF
  cat >"$fake_bin/shasum" <<'EOF'
#!/bin/sh
if [ "${SWAP_MANIFEST_ON_REOPEN:-false}" = true ] && { [ "$3" = "$TEST_MANIFEST" ] || [ "$1" = - ]; }; then
  count=0
  [ ! -f "$SHA_STATE" ] || count="$(/bin/cat "$SHA_STATE")"
  count=$((count + 1))
  printf '%s\n' "$count" >"$SHA_STATE"
  [ "$count" -ne 2 ] || printf '\n' >>"$TEST_MANIFEST"
fi
if [ "$1" = - ]; then
  /usr/bin/sha256sum
else
  /usr/bin/sha256sum "$3"
fi
EOF
  cat >"$fake_bin/sleep" <<'EOF'
#!/bin/sh
/bin/sleep "$@"
EOF
  cat >"$fake_bin/sync" <<'EOF'
#!/bin/sh
[ "${FAIL_RESULT_SYNC:-false}" != true ] || exit 1
/usr/bin/sync "$@" 2>/dev/null || /usr/bin/sync
EOF
  cat >"$fake_bin/xattr" <<'EOF'
#!/bin/sh
printf 'xattr\n' >>"$EVENT_LOG"
[ "${FAIL_XATTR_ONCE:-false}" != true ] || [ -f "$MANAGER_STATE.xattr" ] || { : >"$MANAGER_STATE.xattr"; exit 2; }
exit 0
EOF
  cat >"$fake_bin/launchctl" <<'EOF'
#!/bin/sh
command=$1
if [ "$command" = bootout ]; then
  count=0; [ ! -f "$MANAGER_STATE" ] || count="$(/bin/cat "$MANAGER_STATE")"; count=$((count + 1)); printf '%s\n' "$count" >"$MANAGER_STATE"
  if [ "$count" -eq 1 ]; then printf 'stop-initial\n' >>"$EVENT_LOG"; [ "${FAIL_STOP:-false}" != true ] || exit 1; else printf 'stop-new\n' >>"$EVENT_LOG"; fi
  exit 0
fi
if [ "$command" = print ]; then
  count=0; [ ! -f "$MANAGER_STATE" ] || count="$(/bin/cat "$MANAGER_STATE")"
  if [ "${FAIL_STOP_CONFIRM:-false}" = true ] || { [ "${FAIL_ROLLBACK_STOP_CONFIRM:-false}" = true ] && [ "$count" -gt 1 ]; }; then exit 0; fi
  exit 1
fi
if [ "$command" = bootstrap ]; then
  if [ "${FAIL_START_ONCE:-false}" = true ] && [ ! -f "$MANAGER_STATE.start" ]; then : >"$MANAGER_STATE.start"; printf 'start-new-failed\n' >>"$EVENT_LOG"; exit 1; fi
  if [ "${UPDATE_START:-false}" = true ]; then printf 'start-new\n' >>"$EVENT_LOG"; else printf 'start-old\n' >>"$EVENT_LOG"; fi
  exit 0
fi
exit 2
EOF
  chmod 0700 "$fake_bin"/*
}

setup_case() {
  name=$1; mode=${2:-standalone}; case_dir="$tmp_dir/$name"; stage="$case_dir/stage"; payload="$stage/package/payload"; fake_bin="$case_dir/bin"
  target="$case_dir/fleetpulse"; backup="$target.old"; source="$payload/fleetpulse-new"; installer="$payload/install.sh"
  result_parent="$stage/records"; result="$result_parent/result.txt"; manifest="$stage/apply.manifest"; event_log="$case_dir/events.log"; manager_state="$case_dir/manager-state"; cat_state="$case_dir/cat-state"; sha_state="$case_dir/sha-state"
  mkdir -p "$payload" "$result_parent" "$fake_bin"; chmod 0700 "$case_dir" "$stage" "$stage/package" "$payload" "$result_parent" "$fake_bin"; : >"$event_log"
  make_binary "$target" v1.0.0 verify-old; make_binary "$source" v1.1.0 verify-new
  cat >"$installer" <<'EOF'
#!/usr/bin/env sh
printf 'installer\n' >>"$EVENT_LOG"
[ "${FAIL_INSTALLER:-false}" != true ] || exit 1
install -m 0700 "$1" "$TEST_TARGET"
EOF
  chmod 0700 "$installer"; printf 'plist\n' >"$payload/com.fleetpulse.agent.plist"; chmod 0600 "$payload/com.fleetpulse.agent.plist"
  printf 'archive\n' >"$stage/downloaded-archive.tar.gz"; printf 'archive\n' >"$stage/fleetpulse-v1.1.0-macos-amd64.tar.gz"; printf 'keep\n' >"$stage/fleetpulse-v1.1.0-macos-amd64.tar.gz.keep"
  chmod 0600 "$stage/downloaded-archive.tar.gz" "$stage/fleetpulse-v1.1.0-macos-amd64.tar.gz" "$stage/fleetpulse-v1.1.0-macos-amd64.tar.gz.keep"; make_fakes; write_manifest "$mode"
}

run_helper() {
  TEST_MODE=1 FLEETPULSE_TEST_COMMAND_ROOT="$fake_bin" PATH=/nonexistent EVENT_LOG="$event_log" MANAGER_STATE="$manager_state" CAT_STATE="$cat_state" SHA_STATE="$sha_state" \
  INSTALL_CMD="$fake_bin/install" TEST_TARGET="$target" TEST_BACKUP="$backup" TEST_RESULT="$result" TEST_MANIFEST="$manifest" /bin/sh "$helper" "$manifest"
}

assert_version() { got="$(EVENT_LOG= "$1" version)"; [ "$got" = "FleetPulse $2" ] || fail "$1 version mismatch"; }
assert_result() { [ -f "$result" ] && [ "$(/bin/cat "$result")" = "$1" ] || fail "result mismatch: ${1}"; }
assert_exit() { want=$1; shift; set +e; "$@" >/dev/null 2>"$case_dir/stderr"; got=$?; set -e; [ "$got" -eq "$want" ] || fail "exit was $got, want $want"; }

test_security() {
  setup_case lexical-alias
  installer="$source"; write_manifest standalone
  assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  setup_case hardlink-alias
  /bin/rm "$installer"; /bin/ln "$source" "$installer"
  assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  setup_case target-under-stage
  target="$stage/fleetpulse"; backup="$target.old"; make_binary "$target" v1.0.0 verify-old; write_manifest standalone
  assert_exit 2 run_helper
  setup_case manifest-swap
  SWAP_MANIFEST_ON_REOPEN=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  setup_case nested-mode
  chmod 0770 "$stage/package"
  assert_exit 2 run_helper
  setup_case overflow
  manifest_version=v18446744073709551616.1.1; write_manifest standalone; unset manifest_version
  assert_exit 2 run_helper
  setup_case uint64-max
  make_binary "$source" v18446744073709551615.1.1 verify-new
  manifest_version=v18446744073709551615.1.1; write_manifest standalone; unset manifest_version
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
  FLEETPULSE_TEST_COMMAND_ROOT="$fake_bin" PATH=/nonexistent /bin/sh "$helper" "$manifest" >/dev/null 2>&1
  set -e
  [ ! -e "$case_dir/fake-used" ] || fail "test command root was launcher-usable"
  setup_case injection
  evil="$case_dir/evil"; printf '#!/bin/sh\n: >"%s"\n' "$case_dir/injected" >"$evil"; chmod 0700 "$evil"
  FLEETPULSE_RM_CMD="$evil" run_helper >/dev/null
  [ ! -e "$case_dir/injected" ] || fail "environment command injection"
}

test_success_and_apply_failures() {
  setup_case service-success service
  run_helper >/dev/null
  assert_version "$target" v1.1.0; assert_result "success v1.1.0"
  [ ! -e "$source" ] && [ ! -e "$installer" ] && [ ! -e "$stage/downloaded-archive.tar.gz" ] && [ ! -e "$stage/fleetpulse-v1.1.0-macos-amd64.tar.gz" ] || fail "staged payload cleanup incomplete"
  [ -f "$stage/fleetpulse-v1.1.0-macos-amd64.tar.gz.keep" ] && [ -f "$manifest" ] && [ -f "$result" ] || fail "cleanup inventory mismatch"
  /usr/bin/grep -q '^xattr$' "$event_log" || fail "xattr missing"
  setup_case installer-failure service
  FAIL_INSTALLER=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0; assert_result "rolled-back installer-failed"
  setup_case start-failure service
  FAIL_START_ONCE=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0; assert_result "rolled-back service-start-failed"
  setup_case xattr-absent-as-success
  run_helper >/dev/null
  assert_version "$target" v1.1.0; assert_result "success v1.1.0"
  /usr/bin/grep -q '^xattr$' "$event_log" || fail "xattr missing"
}

test_recovery_and_results() {
  setup_case backup-rename-failure service
  FAIL_BACKUP_MV=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0; assert_result "rolled-back backup-create-failed"
  setup_case rename-window-signal
  SIGNAL_BEFORE_BACKUP_FLAG=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0; assert_result "rolled-back interrupted"
  setup_case restore-failure service
  make_binary "$source" v1.2.0 verify-new
  FAIL_RESTORE=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required ' "$result" || fail "restore recovery missing"
  setup_case target-remove service
  make_binary "$source" v1.2.0 verify-new
  FAIL_TARGET_REMOVE=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required ' "$result" || fail "remove recovery missing"
  setup_case stop-confirm service
  FAIL_STOP_CONFIRM=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  setup_case rollback-stop-confirm service
  FAIL_START_ONCE=true FAIL_ROLLBACK_STOP_CONFIRM=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required service-stop-failed ' "$result" || fail "rollback stop confirmation recovery missing"
  setup_case signal-after-backup
  SIGNAL_AFTER_BACKUP=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0; assert_result "rolled-back interrupted"
  setup_case rollback-signal service
  make_binary "$source" v1.2.0 verify-new
  SIGNAL_DURING_ROLLBACK=true assert_exit 2 run_helper
  /usr/bin/grep -q '^recovery-required interrupted-during-rollback ' "$result" || fail "rollback signal recovery missing"
  setup_case result-failure
  FAIL_RESULT_MV=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  [ ! -e "$result" ] || fail "result failure left success"
  /usr/bin/grep -q 'recovery-required result-write-failed' "$case_dir/stderr" || fail "result failure stderr missing"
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

test_sync_plain() {
  setup_case sync-plain-fail
  FAIL_RESULT_SYNC=true assert_exit 2 run_helper
  assert_version "$target" v1.0.0
  [ ! -e "$result" ] || fail "sync failure should not write success"
}

test_xattr_absent_as_success() {
  setup_case xattr-absent-as-success-v2
  run_helper >/dev/null
  assert_version "$target" v1.1.0
  assert_result "success v1.1.0"
  /usr/bin/grep -q '^xattr$' "$event_log" || fail "xattr should have been called"
}

test_xattr_real_failure_rollback() {
  setup_case xattr-real-fail
  FAIL_XATTR_ONCE=true assert_exit 1 run_helper
  assert_version "$target" v1.0.0
  /usr/bin/grep -q 'rolled-back quarantine-clear-failed' "$result" || fail "xattr real failure should roll back"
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

test_security
test_success_and_apply_failures
test_recovery_and_results
test_early_result_path_validation
test_sync_plain
test_xattr_absent_as_success
test_xattr_real_failure_rollback
test_manifest_digest_binding
test_copy_hash_verification
test_result_publication_recheck
printf 'PASS: macOS update helper hardening scenarios\n'
