#!/usr/bin/env pwsh
#requires -Version 5.1

param(
    [switch]$KeepTmp
)

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
$helperPath = Join-Path $repoRoot "packaging\windows\update-helper.ps1"
$installerPath = Join-Path $repoRoot "packaging\windows\install.ps1"

$script:tmp = Join-Path ([System.IO.Path]::GetTempPath()) ([Guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $script:tmp | Out-Null

if (-not $KeepTmp) {
    Register-EngineEvent -SourceIdentifier PowerShell.Exiting -Action {
        Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $script:tmp
    } | Out-Null
}

function Assert-True($condition, $message) {
    if (-not $condition) {
        throw "FAIL: $message"
    }
}

function Invoke-FakeBinary($path, $arg) {
    $execPath = $path
    $ext = [System.IO.Path]::GetExtension($path)
    if ($ext -ne '.cmd' -and $ext -ne '.bat' -and $ext -ne '.exe') {
        $execPath = [System.IO.Path]::GetTempFileName() + '.cmd'
        Copy-Item $path $execPath -Force
    }
    $psi = [System.Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = "cmd.exe"
    $psi.Arguments = "/s /c `"$execPath`" $arg"
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $proc = [System.Diagnostics.Process]::new()
    $proc.StartInfo = $psi
    [void]$proc.Start()
    $stdout = $proc.StandardOutput.ReadToEnd()
    $proc.WaitForExit()
    if ($execPath -ne $path) { Remove-Item $execPath -Force -ErrorAction SilentlyContinue }
    return $stdout
}

function Assert-Equal($expected, $actual, $message) {
    if ($expected -ne $actual) {
        throw "FAIL: $message (expected '$expected', got '$actual')"
    }
}

function Assert-FileContains($path, $pattern, $message) {
    Assert-True (Test-Path $path) "missing file $path"
    $content = Get-Content -Raw $path
    Assert-True ($content -like "*$pattern*") "$message content=$content"
}

function New-TempCase($name) {
    $caseDir = Join-Path $script:tmp $name
    $stage = Join-Path $caseDir "stage"
    $payload = Join-Path $stage "package\payload"
    $binDir = Join-Path $caseDir "bin"
    $null = New-Item -ItemType Directory -Path $payload -Force
    $null = New-Item -ItemType Directory -Path $binDir -Force
    $target = Join-Path $caseDir "fleetpulse.cmd"
    $backup = "$target.old"
    $source = Join-Path $payload "fleetpulse-new.cmd"
    $installer = Join-Path $payload "install.ps1"
    $resultDir = Join-Path $stage "records"
    $null = New-Item -ItemType Directory -Path $resultDir -Force
    $result = Join-Path $resultDir "result.txt"
    $manifest = Join-Path $stage "apply.manifest"
    $eventLog = Join-Path $caseDir "events.log"
    $managerState = Join-Path $caseDir "manager-state.txt"
    $relaunchLog = Join-Path $caseDir "relaunch.txt"
    Set-Content -Path $eventLog -Value "" -NoNewline
    return @{
        CaseDir = $caseDir
        Stage = $stage
        Payload = $payload
        BinDir = $binDir
        Target = $target
        Backup = $backup
        Source = $source
        Installer = $installer
        ResultDir = $resultDir
        Result = $result
        Manifest = $manifest
        EventLog = $eventLog
        ManagerState = $managerState
        RelaunchLog = $relaunchLog
    }
}

function Write-Utf8NoBom($path, $content) {
    [System.IO.File]::WriteAllText($path, $content, [System.Text.UTF8Encoding]::new($false))
}

function Write-FakeBinary($path, $version, $label) {
    $cmd = @"
@echo off
if "%~1"=="version" (
    if not "%EVENT_LOG%"=="" echo $label>>"%EVENT_LOG%"
    echo FleetPulse $version
    exit /b 0
)
exit /b 2
"@
    Set-Content -Path $path -Value $cmd -Encoding ASCII
}

function Write-Manifest($case, $mode, $parentPid, $version) {
    $service = ""
    if ($mode -eq "service") { $service = "FleetPulse" }
    $lines = @(
        "format`t1",
        "parent_pid`t$parentPid",
        "version`t$version",
        "source`t$($case.Source)",
        "target`t$($case.Target)",
        "backup`t$($case.Backup)",
        "mode`t$mode",
        "service`t$service",
        "installer`t$($case.Installer)",
        "result`t$($case.Result)",
        "temp_root`t$($case.Stage)"
    )
    Write-Utf8NoBom $case.Manifest ($lines -join "`n")
}

function New-FakeSc($case) {
    $path = Join-Path $case.BinDir "sc.cmd"
    $script = @"
@echo off
setlocal EnableDelayedExpansion
set command=%~1
set service=%~2
    if "%command%"=="query" (
    echo query>>"%EVENT_LOG%"
    set /p count=<"$($case.ManagerState)" 2>nul
    if "!count!"=="" set count=0
    if "%FAIL_STOP_CONFIRM%"=="true" (
        echo         STATE              : 4  RUNNING
        exit /b 0
    )
    if "%FAIL_ROLLBACK_STOP_CONFIRM%"=="true" (
        if !count! gtr 1 (
            echo         STATE              : 4  RUNNING
            exit /b 0
        )
    )
    if !count!==0 (
        echo         STATE              : 4  RUNNING
        exit /b 0
    )
    echo         STATE              : 1  STOPPED
    exit /b 0
)
if "%command%"=="stop" (
    echo stop>>"%EVENT_LOG%"
    set /p count=<"$($case.ManagerState)" 2>nul
    if "!count!"=="" set count=0
    set /a count=count+1
    echo !count!>"$($case.ManagerState)"
    if "%FAIL_STOP%"=="true" if !count!==1 exit /b 1
    exit /b 0
)
if "%command%"=="delete" (
    echo delete>>"%EVENT_LOG%"
    exit /b 0
)
if "%command%"=="create" (
    echo create>>"%EVENT_LOG%"
    exit /b 0
)
if "%command%"=="start" (
    echo start>>"%EVENT_LOG%"
    if not "%FAIL_START_ONCE%"=="true" exit /b 0
    if exist "$($case.ManagerState).start" exit /b 0
    echo.>"$($case.ManagerState).start"
    exit /b 1
)
exit /b 2
"@
    Set-Content -Path $path -Value $script -Encoding ASCII
    return $path
}

function New-FakeInstaller($case) {
    $path = $case.Installer
    $script = @"
param(`$BinarySource)
Add-Content -Path `$env:EVENT_LOG -Value 'installer'
if (`$env:FAIL_INSTALLER -eq 'true') { exit 1 }
Copy-Item -Path `$BinarySource -Destination `$env:TEST_TARGET -Force
"@
    Write-Utf8NoBom $path $script
    return $path
}

function New-FakeCopyCmd($case) {
    $path = Join-Path $case.BinDir "copy-item.cmd"
    $cmd = @"
@echo off
echo copy>>"%EVENT_LOG%"
copy /Y "%~2" "%~4" >nul
exit /b %ERRORLEVEL%
"@
    Set-Content -Path $path -Value $cmd -Encoding ASCII
    return $path
}

function Run-Helper($case) {
    $env:FLEETPULSE_TEST_MODE = "1"
    $env:FLEETPULSE_TEST_COMMAND_ROOT = $case.BinDir
    $env:FLEETPULSE_TEST_SC_EXE = (Join-Path $case.BinDir "sc.cmd")
    $env:FLEETPULSE_TEST_INSTALL_SCRIPT = $case.Installer
    $env:EVENT_LOG = $case.EventLog
    $env:MANAGER_STATE = $case.ManagerState
    $env:TEST_TARGET = $case.Target
    $env:TEST_BACKUP = $case.Backup
    $env:TEST_RESULT = $case.Result
    $env:TEST_MANIFEST = $case.Manifest
    $env:RELAUNCH_LOG = $case.RelaunchLog
    & $helperPath -ManifestPath $case.Manifest
    return $LASTEXITCODE
}

function Invoke-Helper($case, $expectedExit = 0) {
    $exitCode = Run-Helper $case
    if ($exitCode -ne $expectedExit) {
        throw "expected exit $expectedExit, got $exitCode"
    }
}

function Invoke-InstallerWithFakes($case, [hashtable]$params) {
    $savedTestSc = $env:FLEETPULSE_TEST_SC_EXE
    $savedTestCopy = $env:FLEETPULSE_TEST_COPY_CMD
    $savedEventLog = $env:EVENT_LOG
    $env:FLEETPULSE_TEST_SC_EXE = (Join-Path $case.BinDir "sc.cmd")
    $env:FLEETPULSE_TEST_COPY_CMD = (Join-Path $case.BinDir "copy-item.cmd")
    $env:EVENT_LOG = $case.EventLog
    try {
        & $installerPath @params
        return $LASTEXITCODE
    } finally {
        $env:FLEETPULSE_TEST_SC_EXE = $savedTestSc
        $env:FLEETPULSE_TEST_COPY_CMD = $savedTestCopy
        $env:EVENT_LOG = $savedEventLog
    }
}

function Test-Installer-Stops-Service-Before-Copy {
    $case = New-TempCase "installer-stop-order"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    $null = New-FakeSc $case
    $null = New-FakeCopyCmd $case
    $exitCode = Invoke-InstallerWithFakes $case @{
        BinarySource = $case.Source
        InstallDir = $case.CaseDir
        StateDir = $case.CaseDir
        ServiceName = "FleetPulse"
        BinaryName = "fleetpulse.cmd"
        StartService = $true
    }
    Assert-Equal 0 $exitCode "installer success exit"
    $events = Get-Content $case.EventLog -ErrorAction SilentlyContinue
    Assert-Equal "query,stop,query,copy,delete,create,start" ($events -join ",") "installer event order"
}

function Test-Installer-Skips-Stop-When-Missing {
    $case = New-TempCase "installer-no-service"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    $scPath = Join-Path $case.BinDir "sc.cmd"
    $scScript = @'
@echo off
set command=%~1
if "%command%"=="query" echo query>>"%EVENT_LOG%"
exit /b 1
'@
    Set-Content -Path $scPath -Value $scScript -Encoding ASCII
    $null = New-FakeCopyCmd $case
    $exitCode = Invoke-InstallerWithFakes $case @{
        BinarySource = $case.Source
        InstallDir = $case.CaseDir
        StateDir = $case.CaseDir
        ServiceName = "FleetPulse"
        BinaryName = "fleetpulse.cmd"
    }
    Assert-Equal 0 $exitCode "installer success exit"
    $events = Get-Content $case.EventLog -ErrorAction SilentlyContinue
    Assert-Equal 0 ($events | Where-Object { $_ -eq 'stop' } | Measure-Object).Count "no stop when service missing"
    Assert-Equal 1 ($events | Where-Object { $_ -eq 'query' } | Measure-Object).Count "single query when service missing"
}

function Test-Standalone-Success {
    $case = New-TempCase "standalone-success"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "standalone" 99999999 "v1.1.0"
    $null = New-FakeInstaller $case
    Invoke-Helper $case 0
    Assert-Equal "FleetPulse v1.1.0" ((Invoke-FakeBinary $case.Target 'version') | Select-Object -First 1).Trim() "target version after update"
    Assert-Equal "FleetPulse v1.0.0" ((Invoke-FakeBinary $case.Backup 'version') | Select-Object -First 1).Trim() "backup version retained"
    Assert-Equal "success v1.1.0" (Get-Content $case.Result -Raw).Trim() "success result"
}

function Test-Service-Success {
    $case = New-TempCase "service-success"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "service" 99999999 "v1.1.0"
    $null = New-FakeSc $case
    $null = New-FakeInstaller $case
    Invoke-Helper $case 0
    Assert-Equal "success v1.1.0" (Get-Content $case.Result -Raw).Trim() "service success result"
    $events = Get-Content $case.EventLog
    Assert-Equal "verify-old,query,stop,query,installer,verify-new,start" ($events -join ",") "service event order"
}

function Test-Verification-Failure-Rolls-Back {
    $case = New-TempCase "verify-rollback"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.2.0" "verify-new"
    Write-Manifest $case "service" 99999999 "v1.1.0"
    $null = New-FakeSc $case
    $null = New-FakeInstaller $case
    Invoke-Helper $case 1
    Assert-Equal "FleetPulse v1.0.0" ((Invoke-FakeBinary $case.Target 'version') | Select-Object -First 1).Trim() "rolled back target version"
    Assert-Equal "rolled-back version-verification-failed" (Get-Content $case.Result -Raw).Trim() "rollback result"
}

function Test-Service-Start-Failure-Rolls-Back {
    $case = New-TempCase "start-failure-rollback"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "service" 99999999 "v1.1.0"
    $null = New-FakeSc $case
    $null = New-FakeInstaller $case
    $env:FAIL_START_ONCE = "true"
    try {
        Invoke-Helper $case 1
    } finally {
        $env:FAIL_START_ONCE = ""
    }
    Assert-Equal "FleetPulse v1.0.0" ((Invoke-FakeBinary $case.Target 'version') | Select-Object -First 1).Trim() "rolled back target version"
    Assert-Equal "rolled-back service-start-failed" (Get-Content $case.Result -Raw).Trim() "rollback result"
}

function Test-Rollback-Failure-Recovery {
    $case = New-TempCase "rollback-recovery"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.2.0" "verify-new"
    Write-Manifest $case "service" 99999999 "v1.1.0"
    $null = New-FakeSc $case
    $installer = @"
param(`$BinarySource)
Add-Content -Path `$env:EVENT_LOG -Value 'installer'
Copy-Item -Path `$BinarySource -Destination `$env:TEST_TARGET -Force
"@
    Write-Utf8NoBom $case.Installer $installer
    $env:FAIL_RESTORE = "true"
    try {
        Invoke-Helper $case 2
    } finally {
        $env:FAIL_RESTORE = ""
    }
    Assert-FileContains $case.Result "recovery-required" "recovery result"
    Assert-FileContains $case.Result "target=$($case.Target)" "recovery target"
    Assert-FileContains $case.Result "backup=$($case.Backup)" "recovery backup"
}

function Test-Malformed-Manifest-Rejected {
    $case = New-TempCase "bad-manifest"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-Utf8NoBom $case.Manifest "not-a-manifest"
    Invoke-Helper $case 2
    Assert-Equal "FleetPulse v1.0.0" ((Invoke-FakeBinary $case.Target 'version') | Select-Object -First 1).Trim() "target unchanged"
}

function Test-Elevation-Relaunch-Recorded {
    $case = New-TempCase "elevation-relaunch"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "standalone" 99999999 "v1.1.0"
    $null = New-FakeInstaller $case
    $env:FLEETPULSE_TEST_ELEVATE = "true"
    try {
        Invoke-Helper $case 2
    } finally {
        $env:FLEETPULSE_TEST_ELEVATE = ""
    }
    Assert-True (Test-Path $case.RelaunchLog) "relaunch log missing"
    $cmd = Get-Content $case.RelaunchLog -Raw
    Assert-True ($cmd -match '-Verb RunAs') "missing RunAs verb"
    Assert-True ($cmd -match '-Elevated') "missing Elevated switch"
}

function Test-AccessDenied-Before-Backup-Relaunches {
    $case = New-TempCase "access-denied-relaunch"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "standalone" 99999999 "v1.1.0"
    $null = New-FakeInstaller $case
    $env:FLEETPULSE_TEST_ACCESS_DENIED = "true"
    try {
        Invoke-Helper $case 2
    } finally {
        $env:FLEETPULSE_TEST_ACCESS_DENIED = ""
    }
    Assert-True (Test-Path $case.RelaunchLog) "relaunch log missing"
    $cmd = Get-Content $case.RelaunchLog -Raw
    Assert-True ($cmd -match '-Verb RunAs') "missing RunAs verb"
    Assert-True ($cmd -match '-Elevated') "missing Elevated switch"
}

function Test-Service-PreBackup-Failure-Restores {
    $case = New-TempCase "prebackup-restore"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "service" 99999999 "v1.1.0"
    $null = New-FakeSc $case
    $null = New-FakeInstaller $case
    $env:FLEETPULSE_TEST_FAIL_BACKUP = "true"
    try {
        Invoke-Helper $case 1
    } finally {
        $env:FLEETPULSE_TEST_FAIL_BACKUP = ""
    }
    Assert-Equal "rolled-back backup-create-failed" (Get-Content $case.Result -Raw).Trim() "pre-backup failure result"
    $events = Get-Content $case.EventLog
    Assert-Equal "start" ($events | Select-Object -Last 1) "service restarted after pre-backup failure"
    Assert-Equal "FleetPulse v1.0.0" ((Invoke-FakeBinary $case.Target 'version') | Select-Object -First 1).Trim() "target unchanged"
}

function Test-Service-Already-Stopped-Succeeds {
    $case = New-TempCase "service-already-stopped"
    Write-FakeBinary $case.Target "v1.0.0" "verify-old"
    Write-FakeBinary $case.Source "v1.1.0" "verify-new"
    Write-Manifest $case "service" 99999999 "v1.1.0"
    $null = New-FakeSc $case
    $null = New-FakeInstaller $case
    Set-Content -Path $case.ManagerState -Value "1" -NoNewline
    Invoke-Helper $case 0
    Assert-Equal "success v1.1.0" (Get-Content $case.Result -Raw).Trim() "already-stopped service update succeeds"
    $events = Get-Content $case.EventLog
    Assert-Equal "verify-old,query,installer,verify-new,start" ($events -join ",") "already-stopped event order"
}

Test-Installer-Stops-Service-Before-Copy
Test-Installer-Skips-Stop-When-Missing
Test-Standalone-Success
Test-Service-Success
Test-Verification-Failure-Rolls-Back
Test-Service-Start-Failure-Rolls-Back
Test-Rollback-Failure-Recovery
Test-Malformed-Manifest-Rejected
Test-Elevation-Relaunch-Recorded
Test-AccessDenied-Before-Backup-Relaunches
Test-Service-PreBackup-Failure-Restores
Test-Service-Already-Stopped-Succeeds

Write-Host "PASS: Windows update helper and installer scenarios"
