#!/usr/bin/env sh
set -eu

[ "$#" -eq 1 ] || { printf 'usage: %s manifest\n' "$0" >&2; exit 2; }

manifest_path=$1
trusted_path=/usr/bin:/bin:/usr/sbin:/sbin
stat_cmd=/usr/bin/stat
mv_cmd=/bin/mv
rm_cmd=/bin/rm
install_cmd=/usr/bin/install
cp_cmd=/bin/cp
chmod_cmd=/bin/chmod
mkdir_cmd=/bin/mkdir
cmp_cmd=/usr/bin/cmp
cat_cmd=/usr/bin/cat
sleep_cmd=/bin/sleep
sync_cmd=/usr/bin/sync
sha_cmd=/usr/bin/shasum
launchctl_cmd=/bin/launchctl
xattr_cmd=/usr/bin/xattr
id_cmd=/usr/bin/id
plist=/Library/LaunchDaemons/com.fleetpulse.agent.plist

if [ "${TEST_MODE:-}" = 1 ]; then
  [ "$($id_cmd -u)" != 0 ] && [ "$($id_cmd -ru)" = "$($id_cmd -u)" ] || exit 2
  case "${FLEETPULSE_TEST_COMMAND_ROOT:-}" in /*) test_commands=$FLEETPULSE_TEST_COMMAND_ROOT ;; *) exit 2 ;; esac
  stat_cmd=$test_commands/stat
  mv_cmd=$test_commands/mv
  rm_cmd=$test_commands/rm
  install_cmd=$test_commands/install
  cp_cmd=$test_commands/cp
  chmod_cmd=$test_commands/chmod
  mkdir_cmd=$test_commands/mkdir
  cmp_cmd=$test_commands/cmp
  cat_cmd=$test_commands/cat
  sleep_cmd=$test_commands/sleep
  sync_cmd=$test_commands/sync
  sha_cmd=$test_commands/shasum
  launchctl_cmd=$test_commands/launchctl
  xattr_cmd=$test_commands/xattr
  PATH=$test_commands:$trusted_path
else
  PATH=$trusted_path
fi
export PATH
unset FLEETPULSE_STAT_CMD FLEETPULSE_MV_CMD FLEETPULSE_RM_CMD FLEETPULSE_INSTALL_CMD FLEETPULSE_CP_CMD FLEETPULSE_CHMOD_CMD FLEETPULSE_SLEEP_CMD FLEETPULSE_LAUNCHCTL_CMD FLEETPULSE_XATTR_CMD

for command_path in "$stat_cmd" "$mv_cmd" "$rm_cmd" "$install_cmd" "$cp_cmd" "$chmod_cmd" "$mkdir_cmd" "$cmp_cmd" "$cat_cmd" "$sleep_cmd" "$sync_cmd" "$sha_cmd" "$launchctl_cmd" "$xattr_cmd"; do
  case "$command_path" in /*) [ -f "$command_path" ] && [ ! -L "$command_path" ] && [ -x "$command_path" ] || exit 2 ;; *) exit 2 ;; esac
done

tab=$(printf '\t_'); tab=${tab%_}
newline=$(printf '\n_'); newline=${newline%_}
backup_created=false
service_mode=false
service_stop_attempted=false
rolling_back=false
terminal=false
failure_reason=unexpected-failure
result=
public_result=
private_result=
target=
backup=
source=
private_root=
target_original_identity=
target_original_mode=
backup_identity=

absolute_canonical() {
  case "$1" in /*) ;; *) return 1 ;; esac
  case "$1" in /|*//*|*/./*|*/../*|*/.|*/..|*/) return 1 ;; esac
}

within() {
  case "$2" in "$1"/*) return 0 ;; esac
  return 1
}

owner_of() {
  value=$($stat_cmd -f '%u' "$1" 2>/dev/null) || return 1
  case "$value" in ''|*[!0-9]*) return 1 ;; esac
  printf '%s\n' "$value"
}

mode_of() {
  value=$($stat_cmd -f '%Lp' "$1" 2>/dev/null) || return 1
  case "$value" in ''|*[!0-9]*) return 1 ;; esac
  printf '%s\n' "$value"
}

private_mode() {
  permissions=$(mode_of "$1") || return 1
  case "$permissions" in *[2367][0-7]|*[0-7][2367]) return 1 ;; esac
}

inode_identity() {
  $stat_cmd -f '%d:%i' "$1" 2>/dev/null
}

path_identity() {
  [ -f "$1" ] && [ ! -L "$1" ] || return 1
  $stat_cmd -f '%d:%i:%u:%Lp:%z:%m' "$1" 2>/dev/null
}

file_digest() {
  digest=$($sha_cmd -a 256 "$1" 2>/dev/null) || return 1
  digest=${digest%% *}
  case "$digest" in ????????????????????????????????????????????????????????????????) printf '%s\n' "$digest" ;; *) return 1 ;; esac
}

validate_nested_parents() {
  candidate=$1
  parent=${candidate%/*}
  while [ "$parent" != "$temp_root" ]; do
    within "$temp_root" "$parent" || return 1
    [ -d "$parent" ] && [ ! -L "$parent" ] || return 1
    [ "$(owner_of "$parent")" = "$staging_owner" ] && private_mode "$parent" || return 1
    parent=${parent%/*}
  done
}

valid_core_number() {
  value=$1
  case "$value" in ''|*[!0-9]*) return 1 ;; 0) return 0 ;; 0*) return 1 ;; esac
  length=${#value}
  [ "$length" -le 20 ] || return 1
  if [ "$length" -eq 20 ]; then
    [ "$value" = 18446744073709551615 ] || [ "$value" \< 18446744073709551615 ] || return 1
  fi
}

valid_identifier() {
  case "$1" in ''|*[!A-Za-z0-9-]*) return 1 ;; esac
  case "$1" in *[!0-9]*) return 0 ;; 0) return 0 ;; 0*) return 1 ;; *) return 0 ;; esac
}

valid_version() {
  case "$1" in v*) text=${1#v} ;; *) return 1 ;; esac
  case "$text" in *+*) return 1 ;; esac
  core=${text%%-*}
  if [ "$core" != "$text" ]; then
    prerelease=${text#*-}; [ -n "$prerelease" ] || return 1
    remaining=$prerelease
    while :; do
      identifier=${remaining%%.*}; valid_identifier "$identifier" || return 1
      [ "$remaining" != "$identifier" ] || break
      remaining=${remaining#*.}
    done
  fi
  major=${core%%.*}; rest=${core#*.}; [ "$rest" != "$core" ] || return 1
  minor=${rest%%.*}; patch=${rest#*.}; [ "$patch" != "$rest" ] || return 1
  case "$patch" in *.*) return 1 ;; esac
  valid_core_number "$major" && valid_core_number "$minor" && valid_core_number "$patch"
}

parse_manifest() {
  format= parent_pid= version= source= target= backup= mode= service= installer= result= temp_root=
  index=0
  while IFS= read -r raw || [ -n "$raw" ]; do
    index=$((index + 1))
    case "$index" in
      1) key=format ;; 2) key=parent_pid ;; 3) key=version ;; 4) key=source ;; 5) key=target ;; 6) key=backup ;;
      7) key=mode ;; 8) key=service ;; 9) key=installer ;; 10) key=result ;; 11) key=temp_root ;; *) return 1 ;;
    esac
    prefix=$key$tab
    case "$raw" in "$prefix"*) value=${raw#"$prefix"} ;; *) return 1 ;; esac
    case "$value" in *"$tab"*) return 1 ;; esac
    case "$key" in
      format) format=$value ;; parent_pid) parent_pid=$value ;; version) version=$value ;; source) source=$value ;; target) target=$value ;;
      backup) backup=$value ;; mode) mode=$value ;; service) service=$value ;; installer) installer=$value ;; result) result=$value ;; temp_root) temp_root=$value ;;
    esac
  done <<EOF
$manifest_bytes
EOF
  [ "$index" -eq 11 ]
}

bind_manifest() {
  manifest_bytes=$($cat_cmd "$manifest_path" 2>/dev/null) || return 1
  identity_before=$(path_identity "$manifest_path") || return 1
  digest_value=$(printf '%s\n' "$manifest_bytes" | $sha_cmd - 2>/dev/null) || return 1
  digest_value=${digest_value%% *}
  identity_after=$(path_identity "$manifest_path") || return 1
  [ "$identity_before" = "$identity_after" ] || return 1
  bound_identity=$identity_before
  bound_digest=$digest_value
}

require_distinct() {
  candidate=$1
  shift
  for prior in "$@"; do
    [ "$candidate" != "$prior" ] || return 1
    if { [ -e "$candidate" ] || [ -L "$candidate" ]; } && { [ -e "$prior" ] || [ -L "$prior" ]; }; then
      [ "$(inode_identity "$candidate")" != "$(inode_identity "$prior")" ] || return 1
    fi
  done
}

sync_path() {
  $sync_cmd >/dev/null 2>&1
}

recovery_text() {
  printf 'recovery-required %s target=%s backup=%s source=%s' "$1" "$target" "$backup" "$source"
}

write_result_path() {
  output=$1
  line=$2
  absolute_canonical "$output" || return 1
  output_parent=${output%/*}
  [ -d "$output_parent" ] && [ ! -L "$output_parent" ] || return 1
  result_tmp=$output.tmp.$$
  [ ! -e "$result_tmp" ] && [ ! -L "$result_tmp" ] || return 1
  (umask 077; set -C; printf '%s\n' "$line" >"$result_tmp") || return 1
  sync_path "$result_tmp" || { $rm_cmd -f "$result_tmp" >/dev/null 2>&1 || true; return 1; }
  [ -d "$output_parent" ] && [ ! -L "$output_parent" ] || { $rm_cmd -f "$result_tmp" >/dev/null 2>&1 || true; return 1; }
  $mv_cmd -f "$result_tmp" "$output" || { $rm_cmd -f "$result_tmp" >/dev/null 2>&1 || true; return 1; }
  sync_path "$output_parent" || return 1
}

write_result() {
  line=$1
  write_result_path "$result" "$line" || return 1
  if [ -n "$public_result" ]; then write_result_path "$public_result" "$line" || return 1; fi
}

record_private_recovery() {
  line=$(recovery_text "$1")
  [ -n "$private_result" ] || return 1
  write_result_path "$private_result" "$line"
}

result_failure() {
  terminal=true
  record_private_recovery result-write-failed >/dev/null 2>&1 || true
  printf '%s\n' "$(recovery_text result-write-failed)" >&2
  exit 2
}

write_recovery() {
  reason=$1
  terminal=true
  line=$(recovery_text "$reason")
  write_result "$line" || { record_private_recovery "$reason" >/dev/null 2>&1 || true; printf '%s\n' "$line" >&2; exit 2; }
  exit 2
}

service_stopped() {
  ! $launchctl_cmd print system/com.fleetpulse.agent >/dev/null 2>&1
}

stop_and_confirm() {
  $launchctl_cmd bootout system "$plist" >/dev/null 2>&1
  service_stopped
}

verify_target() {
  output=$("$target" version 2>/dev/null) || return 1
  first=${output%%"$newline"*}
  [ "$first" = "$1" ]
}

backup_matches() {
  [ -f "$backup" ] && [ ! -L "$backup" ] || return 1
  [ -n "$backup_identity" ] && [ "$(inode_identity "$backup")" = "$backup_identity" ]
}

rollback() {
  reason=$1
  rolling_back=true
  backup_matches || write_recovery backup-identity-mismatch
  if [ "$service_mode" = true ]; then stop_and_confirm || write_recovery service-stop-failed; fi
  if [ -e "$target" ] || [ -L "$target" ]; then $rm_cmd -f "$target" || write_recovery "$reason"; fi
  $install_cmd -m "$target_original_mode" "$backup" "$target" || write_recovery "$reason"
  $xattr_cmd -d com.apple.quarantine "$target" 2>/dev/null; xattr_status=$?
  [ "$xattr_status" -eq 0 ] || [ "$xattr_status" -eq 1 ] || write_recovery "$reason"
  verify_target "$old_version_line" || write_recovery "$reason"
  if [ "$service_mode" = true ]; then $launchctl_cmd bootstrap system "$plist" || write_recovery "$reason"; fi
  rolling_back=false
  write_result "rolled-back $reason" || result_failure
  terminal=true
  exit 1
}

prebackup_failure() {
  reason=$1
  if [ "$service_mode" = true ] && [ "$service_stop_attempted" = true ]; then $launchctl_cmd bootstrap system "$plist" >/dev/null 2>&1 || true; fi
  write_result "rolled-back $reason" || result_failure
  terminal=true
  exit 1
}

recover_rename_window() {
  [ "$backup_created" = false ] || return 0
  [ -n "$target_original_identity" ] || return 0
  if [ ! -e "$target" ] && [ ! -L "$target" ] && [ -f "$backup" ] && [ ! -L "$backup" ] && [ "$(inode_identity "$backup")" = "$target_original_identity" ]; then
    backup_identity=$target_original_identity
    backup_created=true
  fi
}

on_exit() {
  status=$1
  [ "$terminal" = false ] || return 0
  recover_rename_window
  if [ "$rolling_back" = true ]; then write_recovery interrupted-during-rollback; fi
  if [ "$backup_created" = true ]; then rollback "$failure_reason"; fi
  if [ "$service_stop_attempted" = true ]; then prebackup_failure "$failure_reason"; fi
  return "$status"
}

interrupted() {
  if [ "$rolling_back" = true ]; then write_recovery interrupted-during-rollback; fi
  failure_reason=interrupted
  exit 1
}

trap 'on_exit $?' EXIT
trap interrupted HUP INT TERM

absolute_canonical "$manifest_path" || exit 2
bind_manifest || exit 2
first_identity=$bound_identity
first_digest=$bound_digest
parse_manifest || exit 2
absolute_canonical "$result" || exit 2
within "$temp_root" "$result" || exit 2
bind_manifest || write_recovery manifest-changed
[ "$first_identity" = "$bound_identity" ] && [ "$first_digest" = "$bound_digest" ] || write_recovery manifest-changed
case "$parent_pid" in ''|0|*[!0-9]*) exit 2 ;; esac

waited=0
while kill -0 "$parent_pid" 2>/dev/null; do
  [ "$waited" -lt 60 ] || exit 2
  $sleep_cmd 1
  waited=$((waited + 1))
done

bind_manifest || write_recovery manifest-changed
[ "$first_identity" = "$bound_identity" ] && [ "$first_digest" = "$bound_digest" ] || write_recovery manifest-changed
parse_manifest || write_recovery invalid-manifest
bind_manifest || write_recovery manifest-changed
[ "$first_identity" = "$bound_identity" ] && [ "$first_digest" = "$bound_digest" ] || write_recovery manifest-changed

absolute_canonical "$result" || exit 2
within "$temp_root" "$result" || exit 2
for path_value in "$manifest_path" "$source" "$target" "$backup" "$installer" "$temp_root"; do absolute_canonical "$path_value" || write_recovery invalid-manifest; done
[ "$backup" = "$target.old" ] || write_recovery invalid-manifest
within "$temp_root" "$manifest_path" && within "$temp_root" "$source" && within "$temp_root" "$installer" || write_recovery invalid-manifest
[ "$target" != "$temp_root" ] && ! within "$temp_root" "$target" || write_recovery invalid-manifest
require_distinct "$source" "$manifest_path" || write_recovery invalid-manifest
require_distinct "$target" "$manifest_path" "$source" || write_recovery invalid-manifest
require_distinct "$backup" "$manifest_path" "$source" "$target" || write_recovery invalid-manifest
require_distinct "$installer" "$manifest_path" "$source" "$target" "$backup" || write_recovery invalid-manifest
require_distinct "$result" "$manifest_path" "$source" "$target" "$backup" "$installer" || write_recovery invalid-manifest
case "$mode:$service" in standalone:) service_mode=false ;; service:com.fleetpulse.agent) service_mode=true ;; *) write_recovery invalid-manifest ;; esac
[ "$format" = 1 ] && valid_version "$version" || write_recovery invalid-manifest
[ -d "$temp_root" ] && [ ! -L "$temp_root" ] || write_recovery invalid-staging
staging_owner=$(owner_of "$temp_root") || write_recovery invalid-staging
private_mode "$temp_root" || write_recovery invalid-staging
for staged_path in "$manifest_path" "$source" "$installer"; do
  validate_nested_parents "$staged_path" || write_recovery invalid-staging
  [ -f "$staged_path" ] && [ ! -L "$staged_path" ] || write_recovery invalid-staging
  [ "$(owner_of "$staged_path")" = "$staging_owner" ] && private_mode "$staged_path" || write_recovery invalid-staging
done
validate_nested_parents "$result" || write_recovery invalid-staging
if [ -e "$result" ] || [ -L "$result" ]; then
  [ -f "$result" ] && [ ! -L "$result" ] && [ "$(owner_of "$result")" = "$staging_owner" ] && private_mode "$result" || write_recovery invalid-staging
fi
[ -x "$source" ] && [ -x "$installer" ] || write_recovery invalid-staging
[ -f "$target" ] && [ ! -L "$target" ] && [ -x "$target" ] || write_recovery invalid-target

target_parent=${target%/*}
[ -d "$target_parent" ] && [ ! -L "$target_parent" ] && private_mode "$target_parent" || write_recovery private-copy-failed
[ "$(owner_of "$target_parent")" = 0 ] || [ "$(owner_of "$target_parent")" = "$($id_cmd -u)" ] || write_recovery private-copy-failed
private_root=$target_parent/.fleetpulse-private-$$
[ ! -e "$private_root" ] && [ ! -L "$private_root" ] || write_recovery private-copy-failed
$mkdir_cmd -m 0700 "$private_root" || write_recovery private-copy-failed
private_mode "$target_parent" || write_recovery private-copy-failed
[ "$(owner_of "$private_root")" = 0 ] || [ "$(owner_of "$private_root")" = "$($id_cmd -u)" ] || write_recovery private-copy-failed
private_mode "$private_root" || write_recovery private-copy-failed
private_source=$private_root/source
private_installer=$private_root/installer
private_result=$private_root/result
public_result=$result
result=$private_result
original_source=$source
original_installer=$installer

copy_verified() {
  original=$1
  copy=$2
  before_identity=$(path_identity "$original") || return 1
  before_digest=$(file_digest "$original") || return 1
  $cp_cmd "$original" "$copy" || return 1
  after_identity=$(path_identity "$original") || return 1
  after_digest=$(file_digest "$original") || return 1
  [ "$before_identity" = "$after_identity" ] && [ "$before_digest" = "$after_digest" ] || return 1
  copy_digest=$(file_digest "$copy") || return 1
  [ "$copy_digest" = "$before_digest" ] || return 1
  $cmp_cmd -s "$original" "$copy"
}

copy_verified "$original_source" "$private_source" || write_recovery private-copy-failed
copy_verified "$original_installer" "$private_installer" || write_recovery private-copy-failed
installer_asset=${original_installer%/*}/com.fleetpulse.agent.plist
private_installer_asset=$private_root/com.fleetpulse.agent.plist
if [ -e "$installer_asset" ] || [ -L "$installer_asset" ]; then
  validate_nested_parents "$installer_asset" && [ -f "$installer_asset" ] && [ ! -L "$installer_asset" ] && [ "$(owner_of "$installer_asset")" = "$staging_owner" ] && private_mode "$installer_asset" || write_recovery invalid-staging
  copy_verified "$installer_asset" "$private_installer_asset" || write_recovery private-copy-failed
fi
$chmod_cmd 0700 "$private_source" "$private_installer" || write_recovery private-copy-failed
source=$private_source
installer=$private_installer

target_original_identity=$(inode_identity "$target") || write_recovery invalid-target
target_original_mode=$(mode_of "$target") || write_recovery invalid-target
old_output=$("$target" version 2>/dev/null) || write_recovery invalid-target
old_version_line=${old_output%%"$newline"*}
if [ "$service_mode" = true ]; then
  service_stop_attempted=true
  failure_reason=service-stop-failed
  stop_and_confirm || prebackup_failure service-stop-failed
fi
failure_reason=backup-create-failed
$mv_cmd -f "$target" "$backup" || prebackup_failure backup-create-failed
backup_created=true
backup_identity=$(inode_identity "$backup") || write_recovery backup-identity-mismatch
[ "$backup_identity" = "$target_original_identity" ] || write_recovery backup-identity-mismatch
failure_reason=install-failed
if [ "$service_mode" = true ]; then START_SERVICE=false "$installer" "$source" || rollback installer-failed; else $cp_cmd "$source" "$target" && $chmod_cmd 0755 "$target" || rollback install-failed; fi
failure_reason=quarantine-clear-failed
$xattr_cmd -d com.apple.quarantine "$target" 2>/dev/null; xattr_status=$?
[ "$xattr_status" -eq 0 ] || [ "$xattr_status" -eq 1 ] || rollback quarantine-clear-failed
failure_reason=version-verification-failed
verify_target "FleetPulse $version" || rollback version-verification-failed
if [ "$service_mode" = true ]; then failure_reason=service-start-failed; UPDATE_START=true $launchctl_cmd bootstrap system "$plist" || rollback service-start-failed; fi
failure_reason=result-write-failed
write_result "success $version" || rollback result-write-failed
terminal=true
$rm_cmd -f "$original_source" "$original_installer" "$installer_asset" "$private_source" "$private_installer" "$private_installer_asset" >/dev/null 2>&1 || true
for archive_path in "$temp_root"/downloaded-archive.tar.gz "$temp_root"/fleetpulse-v*.tar.gz "$temp_root"/fleetpulse-v*.zip; do
  if [ -f "$archive_path" ] && [ ! -L "$archive_path" ]; then $rm_cmd -f "$archive_path" >/dev/null 2>&1 || true; fi
done
exit 0
