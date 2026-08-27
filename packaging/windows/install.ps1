param(
  [string]$BinarySource = ".\fleetpulse.exe",
  [string]$InstallDir = "$env:ProgramFiles\FleetPulse",
  [string]$StateDir = "$env:ProgramData\FleetPulse",
  [string]$ServiceName = "FleetPulse",
  [string]$BinaryName = "fleetpulse.exe",
  [switch]$StartService
)

$ErrorActionPreference = "Stop"

$script:FleetPulseScExe = if ($env:FLEETPULSE_TEST_SC_EXE) { $env:FLEETPULSE_TEST_SC_EXE } else { "sc.exe" }
$script:FleetPulseCopyCommand = if ($env:FLEETPULSE_TEST_COPY_CMD) { $env:FLEETPULSE_TEST_COPY_CMD } else { $null }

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
  return Invoke-NativeCaptured $script:FleetPulseScExe $arguments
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

if (!(Test-Path $BinarySource)) {
  throw "fleetpulse binary not found at $BinarySource"
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
New-Item -ItemType Directory -Force -Path $StateDir | Out-Null

$serviceState = Get-ServiceState $ServiceName
if ($serviceState -and $serviceState -ne 'STOPPED') {
  if (-not (Stop-ServiceAndConfirm $ServiceName)) {
    throw "service $ServiceName did not stop"
  }
}

$destPath = Join-Path $InstallDir $BinaryName
if ($script:FleetPulseCopyCommand) {
  $null = Invoke-NativeCaptured $script:FleetPulseCopyCommand @('-Path', $BinarySource, '-Destination', $destPath, '-Force')
} else {
  Copy-Item $BinarySource -Destination $destPath -Force
}

$ConfigPath = Join-Path $StateDir "fleetpulse.json"
$TokenPath = Join-Path $StateDir "token"
if (!(Test-Path $ConfigPath)) {
  @{
    addr = "0.0.0.0:35338"
    auth_enabled = $true
    token_file = $TokenPath
    cache_ttl = "10s"
    collector_timeout = "2s"
    log_level = "info"
    service_name = "fleetpulse"
    deployment_target = "windows"
  } | ConvertTo-Json | Set-Content -Path $ConfigPath -Encoding UTF8
}

$binaryExe = Join-Path $InstallDir $BinaryName
$tokenShow = Invoke-NativeCaptured $binaryExe @('token', 'show', '-token-file', $TokenPath)
if ($tokenShow.ExitCode -ne 0) {
  $null = Invoke-NativeCaptured $binaryExe @('token', 'rotate', '-token-file', $TokenPath)
}

$BinaryPath = "`"$binaryExe`" serve -config `"$ConfigPath`""
$null = Invoke-NativeCaptured $script:FleetPulseScExe @('delete', $ServiceName)
$null = Invoke-NativeCaptured $script:FleetPulseScExe @('create', $ServiceName, "binPath= $BinaryPath", 'start= auto', 'DisplayName= FleetPulse telemetry agent')

if ($StartService) {
  $null = Invoke-NativeCaptured $script:FleetPulseScExe @('start', $ServiceName)
}

Write-Host "FleetPulse installed. Token is stored at $TokenPath."
exit 0
