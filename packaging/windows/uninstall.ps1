param(
  [string]$InstallDir = "$env:ProgramFiles\FleetPulse",
  [string]$StateDir = "$env:ProgramData\FleetPulse",
  [string]$ServiceName = "FleetPulse",
  [switch]$Purge
)

$ErrorActionPreference = "Stop"

function ConvertTo-CmdLineArg($value) {
  return '"' + ($value -replace '"', '""') + '"'
}

function Invoke-NativeDiscard($filePath, $arguments) {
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
  $proc.StandardOutput.ReadToEnd() | Out-Null
  $proc.WaitForExit()
}

Invoke-NativeDiscard "sc.exe" @('stop', $ServiceName)
Invoke-NativeDiscard "sc.exe" @('delete', $ServiceName)
Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $InstallDir "fleetpulse.exe")

if ($Purge) {
  Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $InstallDir
  Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $StateDir
  Write-Host "FleetPulse uninstalled and state purged."
} else {
  Write-Host "FleetPulse uninstalled. Preserved $StateDir."
}
