#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
helper="$repo_root/packaging/windows/update-helper.ps1"
installer="$repo_root/packaging/windows/install.ps1"
test_file="$repo_root/tests/update-helper-windows.ps1"

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

for f in "$helper" "$installer" "$test_file"; do
  [ -f "$f" ] || fail "missing $f"
done

grep -q '^param(' "$helper" || fail 'helper missing param block'
grep -q '^\s*\[Parameter(Mandatory = \$true)\]' "$helper" || fail 'helper missing mandatory ManifestPath'
grep -q '^\s*\[switch\]\$Elevated' "$helper" || fail 'helper missing Elevated switch'
grep -q '\$ManifestPath\|-ManifestPath' "$test_file" || fail 'test file missing ManifestPath usage'

grep -q 'MoveFileEx' "$helper" || fail 'helper missing MoveFileEx'
grep -q 'Start-Process.*-Verb RunAs' "$helper" || fail 'helper missing UAC relaunch'
grep -q 'sc.exe' "$helper" || fail 'helper missing sc.exe reference'
grep -q 'recovery-required' "$helper" || fail 'helper missing recovery-required'
grep -q 'rolled-back' "$helper" || fail 'helper missing rolled-back'

grep -q 'Get-ServiceState' "$installer" || fail 'installer missing Get-ServiceState'
grep -q 'Stop-ServiceAndConfirm' "$installer" || fail 'installer missing Stop-ServiceAndConfirm'
grep -q 'Copy-Item' "$installer" || fail 'installer missing Copy-Item'

for f in "$helper" "$installer" "$test_file"; do
  opens="$(grep -o '{' "$f" | wc -l)"
  closes="$(grep -o '}' "$f" | wc -l)"
  [ "$opens" -eq "$closes" ] || fail "brace mismatch in $f ($opens vs $closes)"
  pops="$(grep -o '(' "$f" | wc -l)"
  pcloses="$(grep -o ')' "$f" | wc -l)"
  [ "$pops" -eq "$pcloses" ] || fail "paren mismatch in $f ($pops vs $pcloses)"
done

printf 'PASS: static checks for Windows update helper and installer\n'
