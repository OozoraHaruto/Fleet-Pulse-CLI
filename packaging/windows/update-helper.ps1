#requires -Version 5.1

param(
  [Parameter(Mandatory = $true)]
  [string]$ManifestPath,
  [switch]$Elevated
)

$ErrorActionPreference = "Stop"

$helperPath = $MyInvocation.MyCommand.Path
$script:testMode = $env:FLEETPULSE_TEST_MODE -eq "1"
$script:scExe = "sc.exe"
$script:installScript = $null
$script:rollingBack = $false
$script:backupCreated = $false
$script:serviceStopAttempted = $false

if ($script:testMode) {
  if (-not $env:FLEETPULSE_TEST_COMMAND_ROOT) { exit 2 }
  $testRoot = $env:FLEETPULSE_TEST_COMMAND_ROOT
  if (-not [System.IO.Path]::IsPathRooted($testRoot)) { exit 2 }
  $script:scExe = Join-Path $testRoot "sc.exe"
  if ($env:FLEETPULSE_TEST_SC_EXE) { $script:scExe = $env:FLEETPULSE_TEST_SC_EXE }
  if ($env:FLEETPULSE_TEST_INSTALL_SCRIPT) { $script:installScript = $env:FLEETPULSE_TEST_INSTALL_SCRIPT }
}

function Test-AbsoluteCanonical($path) {
  if ([string]::IsNullOrEmpty($path)) { return $false }
  if (-not [System.IO.Path]::IsPathRooted($path)) { return $false }
  if ($path -match '["\|\*\?\<\>]') { return $false }
  $parts = $path -split '\\'
  foreach ($part in $parts) {
    if ($part -eq '.' -or $part -eq '..') { return $false }
  }
  if ($path.EndsWith('\')) { return $false }
  return $true
}

function Test-Within($root, $path) {
  $sep = [System.IO.Path]::DirectorySeparatorChar
  return $path.StartsWith("$root$sep", [System.StringComparison]::OrdinalIgnoreCase)
}

function Get-PathIdentity($path) {
  $item = Get-Item -LiteralPath $path -ErrorAction SilentlyContinue
  if (-not $item -or $item.PSIsContainer) { return $null }
  return "$($item.LastWriteTimeUtc.Ticks):$($item.Length)"
}

function Bind-Manifest() {
  $before = Get-PathIdentity $script:ManifestPath
  if (-not $before) { return $null }
  $bytes = [System.IO.File]::ReadAllBytes($script:ManifestPath)
  $stream = [System.IO.MemoryStream]::new($bytes)
  $sha = [System.Security.Cryptography.SHA256]::Create()
  $digest = [BitConverter]::ToString($sha.ComputeHash($stream)).Replace("-", "").ToLowerInvariant()
  $stream.Dispose()
  $sha.Dispose()
  $after = Get-PathIdentity $script:ManifestPath
  if ($before -ne $after) { return $null }
  return @{ Identity = $before; Digest = $digest; Bytes = $bytes }
}

function Parse-Manifest($content) {
  $expected = @('format', 'parent_pid', 'version', 'source', 'target', 'backup', 'mode', 'service', 'installer', 'result', 'temp_root')
  $lines = $content -split "`r?`n" | Where-Object { $_.Length -gt 0 }
  if ($lines.Count -ne $expected.Count) { return $null }
  $manifest = @{}
  for ($i = 0; $i -lt $expected.Count; $i++) {
    $parts = $lines[$i] -split "`t", 2
    if ($parts.Count -ne 2) { return $null }
    if ($parts[0] -ne $expected[$i]) { return $null }
    if ($parts[1].Contains("`t")) { return $null }
    $manifest[$expected[$i]] = $parts[1].TrimEnd("`r")
  }
  return $manifest
}

function Test-ValidVersion($version) {
  if (-not $version -or -not $version.StartsWith('v')) { return $false }
  $core = $version.Substring(1)
  if ($core -match '[^0-9A-Za-z.\-]') { return $false }
  if ($core -match '\+$') { return $false }
  $main = $core
  $dash = $core.IndexOf('-')
  if ($dash -ge 0) { $main = $core.Substring(0, $dash) }
  $segments = $main -split '\.'
  if ($segments.Count -ne 3) { return $false }
  foreach ($seg in $segments) {
    if ($seg -notmatch '^[0-9]+$') { return $false }
    if ($seg.Length -gt 1 -and $seg.StartsWith('0')) { return $false }
  }
  return $true
}

function Test-NoBroadWrite($path) {
  if (-not (Test-Path $path -PathType Container)) { return $false }
  $item = Get-Item -LiteralPath $path
  if ($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) { return $false }
  if ($script:testMode) { return $true }
  $acl = Get-Acl -Path $path
  foreach ($rule in $acl.Access) {
    $id = $rule.IdentityReference.Value
    if ($id -match 'Everyone|Users|Authenticated Users|BUILTIN\\Users') {
      if ($rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Write -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Modify -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Delete -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::DeleteSubdirectoriesAndFiles) {
        return $false
      }
    }
  }
  return $true
}

function Test-PrivateDirectory($path) {
  if (-not (Test-Path $path -PathType Container)) { return $false }
  $item = Get-Item -LiteralPath $path
  if ($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) { return $false }
  if ($script:testMode) { return $true }
  $acl = Get-Acl -Path $path
  foreach ($rule in $acl.Access) {
    $id = $rule.IdentityReference.Value
    if ($id -match 'Everyone|Users|Authenticated Users|BUILTIN\\Users') {
      if ($rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Read -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Modify -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Write) {
        return $false
      }
    }
  }
  return $true
}

function Test-PrivateFile($path) {
  if (-not (Test-Path $path -PathType Leaf)) { return $false }
  $item = Get-Item -LiteralPath $path
  if ($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) { return $false }
  if ($script:testMode) { return $true }
  $acl = Get-Acl -Path $path
  foreach ($rule in $acl.Access) {
    $id = $rule.IdentityReference.Value
    if ($id -match 'Everyone|Users|Authenticated Users|BUILTIN\\Users') {
      if ($rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Read -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Modify -or
          $rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Write) {
        return $false
      }
    }
  }
  return $true
}

function Test-AccessDenied($exception) {
  if ($null -eq $exception) { return $false }
  if ($exception -is [System.UnauthorizedAccessException]) { return $true }
  if ($exception -is [System.ComponentModel.Win32Exception]) {
    $code = [int]$exception.NativeErrorCode
    if ($code -eq 5 -or $code -eq 1314) { return $true }
  }
  return $false
}

function Lock-PrivateDirectory($path) {
  if ($script:testMode) { return }
  $acl = Get-Acl -Path $path
  $acl.SetAccessRuleProtection($true, $false)
  $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
  $systemSid = [System.Security.Principal.SecurityIdentifier]::new([System.Security.Principal.WellKnownSidType]::LocalSystemSid, $null)
  $adminsSid = [System.Security.Principal.SecurityIdentifier]::new([System.Security.Principal.WellKnownSidType]::BuiltinAdministratorsSid, $null)
  $acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule($identity.User, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow')))
  $acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule($systemSid, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow')))
  $acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule($adminsSid, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow')))
  Set-Acl -Path $path -AclObject $acl
}

function Wait-ForParent($pidValue) {
  if ($pidValue -notmatch '^[0-9]+$') { exit 2 }
  $parentPid = [int]$pidValue
  $waited = 0
  while ($true) {
    try {
      $proc = Get-Process -Id $parentPid -ErrorAction Stop
      if ($proc.HasExited) { break }
    } catch {
      break
    }
    if ($waited -ge 60) { exit 2 }
    Start-Sleep -Seconds 1
    $waited++
  }
}

function ConvertTo-CmdLineArg($value) {
  return '"' + ($value -replace '"', '""') + '"'
}

function Invoke-NativeCaptured($filePath, $arguments) {
  $quotedArgs = foreach ($a in $arguments) { ConvertTo-CmdLineArg $a }
  $cmdLine = "`"$filePath`" $($quotedArgs -join ' ')"
  $psi = [System.Diagnostics.ProcessStartInfo]::new()
  $psi.FileName = "cmd.exe"
  $psi.Arguments = "/s /c `"$cmdLine`""
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.UseShellExecute = $false
  $psi.CreateNoWindow = $true
  $proc = [System.Diagnostics.Process]::new()
  $proc.StartInfo = $psi
  [void]$proc.Start()
  $stdout = $proc.StandardOutput.ReadToEnd()
  $proc.WaitForExit()
  return @{ ExitCode = $proc.ExitCode; StdOut = $stdout }
}

function Invoke-Sc($arguments) {
  return Invoke-NativeCaptured $script:scExe $arguments
}

function Get-ServiceState($serviceName) {
  $res = Invoke-Sc @('query', $serviceName)
  if ($res.ExitCode -ne 0) { return $null }
  $match = [regex]::Match(($res.StdOut -join "`n"), 'STATE\s+:\s+\d+\s+(\w+)')
  if ($match.Success) {
    return $match.Groups[1].Value
  }
  return $null
}

function Stop-ServiceAndConfirm($serviceName) {
  $res = Invoke-Sc @('stop', $serviceName)
  if ($res.ExitCode -ne 0) { return $false }
  for ($i = 0; $i -lt 30; $i++) {
    $state = Get-ServiceState $serviceName
    if ($state -eq 'STOPPED') { return $true }
    Start-Sleep -Seconds 1
  }
  return $false
}

function Start-ServiceIfNeeded($serviceName) {
  $res = Invoke-Sc @('start', $serviceName)
  return $res.ExitCode -eq 0
}

function Write-ResultPath($path, $line) {
  if (-not (Test-AbsoluteCanonical $path)) { return $false }
  $parent = Split-Path -Parent $path
  if (-not (Test-Path $parent -PathType Container)) { return $false }
  $tmp = "$path.tmp.$([System.Guid]::NewGuid())"
  try {
    [System.IO.File]::WriteAllText($tmp, "$line`n", [System.Text.UTF8Encoding]::new($false))
    [System.IO.File]::Move($tmp, $path, $true)
    return $true
  } catch {
    if (Test-Path $tmp) { Remove-Item -Force $tmp -ErrorAction SilentlyContinue }
    return $false
  }
}

function Write-Result($line) {
  $ok = Write-ResultPath $script:result $line
  if (-not $ok) { throw "result-write-failed" }
  if ($script:publicResult) {
    $ok = Write-ResultPath $script:publicResult $line
    if (-not $ok) { throw "result-write-failed" }
  }
}

function Recovery-Line($reason) {
  return "recovery-required $reason target=$($script:target) backup=$($script:backup) source=$($script:source)"
}

function Write-Recovery($reason) {
  $line = Recovery-Line $reason
  $ok = Write-ResultPath $script:result $line
  if ($script:publicResult) {
    $publicOk = Write-ResultPath $script:publicResult $line
    if (-not $publicOk) { $ok = $false }
  }
  if (-not $ok) {
    if ($script:privateResult -and $script:privateResult -ne $script:result) {
      Write-ResultPath $script:privateResult $line | Out-Null
    }
    Write-Error $line
  }
  exit 2
}

function Verify-Target($expectedVersion) {
  $res = Invoke-NativeCaptured $script:target @('version')
  if ($res.ExitCode -ne 0) { return $false }
  $first = ($res.StdOut -split "`r?`n" | Where-Object { $_.Trim().Length -gt 0 } | Select-Object -First 1).Trim()
  return $first -eq "FleetPulse $expectedVersion"
}

function Test-IsWindows() {
  return $env:OS -eq 'Windows_NT'
}

function Move-ToBackup($sourcePath, $destPath) {
  if ($script:testMode -or -not (Test-IsWindows)) {
    if ($env:FLEETPULSE_TEST_ACCESS_DENIED -eq 'true') {
      throw [System.ComponentModel.Win32Exception]::new(5)
    }
    if ($env:FLEETPULSE_TEST_FAIL_BACKUP -eq 'true') {
      throw "backup-create-failed"
    }
    if (Test-Path $destPath) { Remove-Item -Force $destPath }
    [System.IO.File]::Move($sourcePath, $destPath)
  } else {
    $type = Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public class Win32MoveFileEx {
  [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
  public static extern bool MoveFileEx(string lpExistingFileName, string lpNewFileName, uint dwFlags);
}
"@ -PassThru
    $flags = [uint](0x1 -bor 0x8)
    $ok = $type[0]::MoveFileEx($sourcePath, $destPath, $flags)
    if (-not $ok) { throw [System.ComponentModel.Win32Exception]::new([Runtime.InteropServices.Marshal]::GetLastWin32Error()) }
  }
}

function Restore-Backup($reason) {
  if ($env:FAIL_RESTORE -eq 'true') {
    throw "restore-failed"
  }
  if (Test-Path $script:target) {
    Remove-Item -Force -LiteralPath $script:target
  }
  if (Test-Path $script:backup) {
    [System.IO.File]::Move($script:backup, $script:target)
  }
  if (-not (Verify-Target $script:oldVersion)) {
    Write-Recovery $reason
  }
}

function Rollback($reason) {
  if ($script:rollingBack) { Write-Recovery $reason }
  $script:rollingBack = $true
  try {
    if ($script:serviceMode) {
      if ((Get-ServiceState $script:service) -ne 'STOPPED' -and -not (Stop-ServiceAndConfirm $script:service)) {
        Write-Recovery service-stop-failed
      }
    }
    Restore-Backup $reason
    if ($script:serviceMode) {
      if (-not (Start-ServiceIfNeeded $script:service)) {
        Write-Recovery $reason
      }
    }
  } catch {
    Write-Recovery "restore-failed"
  }
  try {
    Write-Result "rolled-back $reason"
  } catch {
    Write-Recovery "result-write-failed"
  }
  exit 1
}

function Install-Staged() {
  if ($script:serviceMode) {
    if ($script:testMode -and $script:installScript) {
      & $script:installScript $script:source
    } else {
      $installPath = if ($script:installScript) { $script:installScript } else { Join-Path (Split-Path $script:source -Parent) "install.ps1" }
      & $installPath -BinarySource $script:source -InstallDir (Split-Path $script:target -Parent) -ServiceName $script:service
    }
  } else {
    [System.IO.File]::Copy($script:source, $script:target, $true)
  }
}

function Cleanup-Staging() {
  $paths = @($script:originalSource, $script:originalInstaller, $script:source, $script:installer)
  foreach ($p in $paths) {
    if (Test-Path $p) { Remove-Item -Force $p -ErrorAction SilentlyContinue }
  }
  $archives = Get-ChildItem -Path $script:tempRoot -File -ErrorAction SilentlyContinue | Where-Object {
    $_.Name -match '^downloaded-archive\.' -or $_.Name -match '^fleetpulse-v.*\.(tar\.gz|zip)$'
  }
  foreach ($a in $archives) {
    Remove-Item -Force $a.FullName -ErrorAction SilentlyContinue
  }
}

function Pre-BackupFailure($reason) {
  if ($script:serviceMode -and $script:serviceStopAttempted) {
    Start-ServiceIfNeeded $script:service | Out-Null
  }
  try {
    Write-Result "rolled-back $reason"
  } catch {
    Write-Recovery "result-write-failed"
  }
  exit 1
}

function Relaunch-Elevated() {
  if ($script:serviceMode -and $script:serviceStopAttempted) {
    Start-ServiceIfNeeded $script:service | Out-Null
  }
  $argList = @(
    '-NoProfile',
    '-ExecutionPolicy', 'Bypass',
    '-File', '"' + $helperPath + '"',
    '-ManifestPath', '"' + $script:ManifestPath + '"',
    '-Elevated'
  )
  if ($script:testMode -and $env:RELAUNCH_LOG) {
    "Start-Process powershell.exe -Verb RunAs -ArgumentList @('$($argList -join "','")')" | Out-File -FilePath $env:RELAUNCH_LOG -Encoding UTF8NoBOM
    exit 2
  }
  Start-Process powershell.exe -Verb RunAs -ArgumentList $argList -Wait
  exit 0
}

function main() {
  $script:ManifestPath = Resolve-Path $ManifestPath -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Path
  if (-not (Test-AbsoluteCanonical $script:ManifestPath)) { exit 2 }

  $firstBind = Bind-Manifest
  if (-not $firstBind) { exit 2 }

  $manifest = Parse-Manifest ([System.Text.Encoding]::UTF8.GetString($firstBind.Bytes))
  if (-not $manifest) { exit 2 }

  $script:result = $manifest.result
  if (-not (Test-AbsoluteCanonical $script:result)) { exit 2 }
  if (-not (Test-Within $manifest.temp_root $script:result)) { exit 2 }

  $secondBind = Bind-Manifest
  if (-not $secondBind) { Write-Recovery manifest-changed }
  if ($firstBind.Identity -ne $secondBind.Identity -or $firstBind.Digest -ne $secondBind.Digest) { Write-Recovery manifest-changed }

  Wait-ForParent $manifest.parent_pid

  $thirdBind = Bind-Manifest
  if (-not $thirdBind) { Write-Recovery manifest-changed }
  if ($firstBind.Identity -ne $thirdBind.Identity -or $firstBind.Digest -ne $thirdBind.Digest) { Write-Recovery manifest-changed }

  $manifest = Parse-Manifest ([System.Text.Encoding]::UTF8.GetString($thirdBind.Bytes))
  if (-not $manifest) { Write-Recovery invalid-manifest }

  $fourthBind = Bind-Manifest
  if (-not $fourthBind) { Write-Recovery manifest-changed }
  if ($firstBind.Identity -ne $fourthBind.Identity -or $firstBind.Digest -ne $fourthBind.Digest) { Write-Recovery manifest-changed }

  $script:source = $manifest.source
  $script:target = $manifest.target
  $script:backup = $manifest.backup
  $script:installer = $manifest.installer
  $script:tempRoot = $manifest.temp_root
  $script:service = $manifest.service
  $script:version = $manifest.version

  foreach ($p in @($script:source, $script:target, $script:backup, $script:installer, $script:tempRoot, $script:result)) {
    if (-not (Test-AbsoluteCanonical $p)) { Write-Recovery invalid-manifest }
  }
  if ($script:backup -ne "$($script:target).old") { Write-Recovery invalid-manifest }
  if (-not (Test-Within $script:tempRoot $script:ManifestPath)) { Write-Recovery invalid-manifest }
  if (-not (Test-Within $script:tempRoot $script:source)) { Write-Recovery invalid-manifest }
  if (-not (Test-Within $script:tempRoot $script:installer)) { Write-Recovery invalid-manifest }
  if (Test-Within $script:tempRoot $script:target) { Write-Recovery invalid-manifest }
  if ($script:target -eq $script:tempRoot) { Write-Recovery invalid-manifest }

  if ($manifest.mode -eq 'standalone' -and $script:service -eq '') {
    $script:serviceMode = $false
  } elseif ($manifest.mode -eq 'service' -and $script:service -eq 'FleetPulse') {
    $script:serviceMode = $true
  } else {
    Write-Recovery invalid-manifest
  }

  if ($manifest.format -ne '1' -or -not (Test-ValidVersion $script:version)) { Write-Recovery invalid-manifest }

  if (-not (Test-PrivateDirectory $script:tempRoot)) { Write-Recovery invalid-staging }
  foreach ($p in @($script:ManifestPath, $script:source, $script:installer)) {
    if (-not (Test-PrivateFile $p)) { Write-Recovery invalid-staging }
    if (-not (Test-Within $script:tempRoot $p)) { Write-Recovery invalid-staging }
  }
  if (-not (Test-PrivateFile $script:result) -and (Test-Path $script:result)) { Write-Recovery invalid-staging }

  if (-not (Test-Path $script:target -PathType Leaf)) { Write-Recovery invalid-target }

  $targetParent = Split-Path -Parent $script:target
  if (-not (Test-Path $targetParent -PathType Container)) { Write-Recovery private-copy-failed }
  if (-not (Test-NoBroadWrite $targetParent)) { Write-Recovery private-copy-failed }

  $privateRoot = Join-Path $targetParent ".fleetpulse-private-$([System.Guid]::NewGuid())"
  try {
    New-Item -ItemType Directory -Path $privateRoot | Out-Null
  } catch {
    if ((Test-AccessDenied $_.Exception) -and -not $Elevated) {
      try { Relaunch-Elevated } catch { }
    }
    Write-Recovery private-copy-failed
  }
  try { Lock-PrivateDirectory $privateRoot } catch { Write-Recovery private-copy-failed }
  if (-not (Test-PrivateDirectory $privateRoot)) { Write-Recovery private-copy-failed }

  $script:privateResult = Join-Path $privateRoot "result.txt"
  $privateSource = Join-Path $privateRoot "source.exe"
  $privateInstaller = Join-Path $privateRoot "install.ps1"
  $script:publicResult = $script:result
  $script:result = $script:privateResult
  $script:originalSource = $script:source
  $script:originalInstaller = $script:installer

  try {
    [System.IO.File]::Copy($script:source, $privateSource, $true)
    [System.IO.File]::Copy($script:installer, $privateInstaller, $true)
  } catch {
    if ((Test-AccessDenied $_.Exception) -and -not $Elevated) {
      try { Relaunch-Elevated } catch { }
    }
    Write-Recovery private-copy-failed
  }

  $script:source = $privateSource
  $script:installer = $privateInstaller

  $oldVersionRes = Invoke-NativeCaptured $script:target @('version')
  $script:oldVersionLine = ($oldVersionRes.StdOut -split "`r?`n" | Where-Object { $_.Trim().Length -gt 0 } | Select-Object -First 1).Trim()
  $script:oldVersion = $script:oldVersionLine -replace '^FleetPulse\s+', ''

  try {
    if ($script:serviceMode) {
      if ((Get-ServiceState $script:service) -ne 'STOPPED') {
        $script:serviceStopAttempted = $true
        if (-not (Stop-ServiceAndConfirm $script:service)) { throw "service-stop-failed" }
      }
    }

    if ($env:FLEETPULSE_TEST_ELEVATE -eq 'true' -and -not $Elevated) {
      throw [System.UnauthorizedAccessException]::new("test elevation")
    }

    Move-ToBackup $script:target $script:backup
    $script:backupCreated = $true

    Install-Staged
    if (-not (Test-Path $script:target -PathType Leaf)) { throw "install-failed" }

    if (-not (Verify-Target $script:version)) { throw "version-verification-failed" }

    if ($script:serviceMode) {
      if (-not (Start-ServiceIfNeeded $script:service)) { throw "service-start-failed" }
    }

    Write-Result "success $script:version"
    Cleanup-Staging
    exit 0
  } catch {
    $ex = $_.Exception
    $accessDenied = Test-AccessDenied $ex
    $preBackup = -not $script:backupCreated

    if ($accessDenied -and -not $Elevated -and $preBackup) {
      try {
        Relaunch-Elevated
      } catch {
        $accessDenied = $false
      }
    }
    if ($preBackup) {
      $reason = if ($accessDenied) { "backup-create-failed" } else { $ex.Message }
      if ($reason -notmatch '^(service-stop-failed|backup-create-failed)$') { $reason = "backup-create-failed" }
      Pre-BackupFailure $reason
    }
    $reason = if ($accessDenied) { "access-denied" } else { $ex.Message }
    if ($reason -notmatch '^(service-stop-failed|install-failed|version-verification-failed|service-start-failed|backup-create-failed|result-write-failed|restore-failed|access-denied)$') {
      $reason = "install-failed"
    }
    if ((Test-Path $script:backup -PathType Leaf) -and ($reason -ne 'restore-failed')) {
      Rollback $reason
    } else {
      Write-Recovery $reason
    }
  }
}

main
