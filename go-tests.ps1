#!/usr/bin/env pwsh

# Sliver Implant Framework
# Copyright (C) 2019  Bishop Fox
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU General Public License as published by
# the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU General Public License for more details.
#
# You should have received a copy of the GNU General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.

[CmdletBinding()]
param(
    [switch]$SkipGenerate,
    [switch]$UnitOnly,
    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$RemainingArgs
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

foreach ($arg in $RemainingArgs) {
    switch ($arg) {
        "--skip-generate" {
            $SkipGenerate = $true
            continue
        }
        "--unit-only" {
            $UnitOnly = $true
            $SkipGenerate = $true
            continue
        }
        default {
            throw "Unknown argument: $arg"
        }
    }
}

if ($UnitOnly) {
    $SkipGenerate = $true
}

$script:TestTmpRoot = $null
$script:CreatedTestRoot = $false

function Invoke-ExternalCommand {
    param(
        [Parameter(Mandatory = $true)]
        [string]$FilePath,
        [string[]]$Arguments = @(),
        [hashtable]$Environment = @{}
    )

    $previous = @{}
    try {
        foreach ($name in $Environment.Keys) {
            $previous[$name] = [System.Environment]::GetEnvironmentVariable($name, "Process")
            [System.Environment]::SetEnvironmentVariable($name, $Environment[$name], "Process")
        }

        & $FilePath @Arguments
        if ($LASTEXITCODE -ne 0) {
            throw "Command exited with code ${LASTEXITCODE}: $FilePath $($Arguments -join ' ')"
        }
    } catch {
        Write-Host $_
        throw
    } finally {
        foreach ($name in $Environment.Keys) {
            [System.Environment]::SetEnvironmentVariable($name, $previous[$name], "Process")
        }
    }
}

function Write-FailureLogs {
    $logPath = Join-Path $env:SLIVER_ROOT_DIR "logs\sliver.log"
    if (Test-Path -LiteralPath $logPath) {
        Get-Content -LiteralPath $logPath -ErrorAction SilentlyContinue
    }
}

function Invoke-TestStep {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Name,
        [Parameter(Mandatory = $true)]
        [scriptblock]$Action
    )

    Write-Host ""
    Write-Host "==> $Name"
    try {
        & $Action
        return
    } catch {
        Write-FailureLogs
        throw "Test step failed: $Name"
    }
}

function Test-SkipPackage {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Package,
        [string]$Tags = ""
    )

    $goListArgs = @("list", "-e", "-f", "{{if .Error}}{{.Error}}{{end}}")
    if ($Tags) {
        $goListArgs += "-tags=$Tags"
    }
    $goListArgs += $Package

    $goListError = & go @goListArgs 2>$null
    $goListText = ($goListError | Out-String)
    if ($goListText -like "*build constraints exclude all Go files*") {
        Write-Host ""
        Write-Host "==> Skipping $Package (unsupported on current platform)"
        return $true
    }

    return $false
}

function Get-TestDirectories {
    Get-ChildItem -Path @("client", "docs", "implant", "protobuf", "server", "test", "util") -Recurse -Filter "*_test.go" -File |
        ForEach-Object {
            [string](Resolve-Path -LiteralPath $_.DirectoryName -Relative).Replace("\", "/")
        } |
        Sort-Object -Unique
}

function Get-ServerBinaryPath {
    # PowerShell launches extensionless files through ShellExecute on Windows,
    # without waiting for completion or updating LASTEXITCODE.
    $binaryName = if ($isWindowsPlatform) { "sliver-server.exe" } else { "sliver-server" }
    $candidates = @(Join-Path $PWD.Path $binaryName)

    foreach ($candidate in $candidates) {
        if (Test-Path -LiteralPath $candidate) {
            return $candidate
        }
    }

    return $null
}

function Invoke-UnpackServerAssets {
    $serverBinary = Get-ServerBinaryPath
    if ($serverBinary) {
        try {
            Invoke-ExternalCommand -FilePath $serverBinary -Arguments @("unpack", "--force")
            return
        } catch {
            Write-Host "sliver-server unpack failed, falling back to go run ./server unpack --force"
        }
    }

    Invoke-ExternalCommand -FilePath "go" -Arguments @("run", "-tags=server,go_sqlite", "./server", "unpack", "--force")
}

function Stop-TestProcesses {
    if (-not $script:CreatedTestRoot -or -not $script:TestTmpRoot) {
        return
    }

    try {
        $escapedRoot = [Regex]::Escape($script:TestTmpRoot)
        $relatedProcesses = Get-CimInstance Win32_Process -ErrorAction Stop |
            Where-Object {
                $_.ParentProcessId -eq $PID -or
                ($_.CommandLine -and $_.CommandLine -match $escapedRoot)
            } |
            Sort-Object ProcessId -Unique

        foreach ($proc in $relatedProcesses) {
            Stop-Process -Id $proc.ProcessId -Force -ErrorAction SilentlyContinue
        }
    } catch {
        # Best-effort cleanup only.
    }
}

function Remove-TestRoot {
    if (-not $script:CreatedTestRoot -or -not $script:TestTmpRoot) {
        return
    }

    for ($attempt = 0; $attempt -lt 5; $attempt++) {
        try {
            Remove-Item -LiteralPath $script:TestTmpRoot -Recurse -Force -ErrorAction Stop
        } catch {
            Start-Sleep -Seconds 1
        }

        if (-not (Test-Path -LiteralPath $script:TestTmpRoot)) {
            return
        }
    }

    if (Test-Path -LiteralPath $script:TestTmpRoot) {
        Write-Warning "Failed to fully clean temp dir: $script:TestTmpRoot"
    }
}

function Initialize-WindowsRustLinker {
    $rustc = Get-Command rustc -ErrorAction SilentlyContinue
    if (-not $rustc) {
        return
    }
    $rustcInfo = @(& $rustc.Source -vV)
    $rustcExit = $LASTEXITCODE
    $hostLine = $rustcInfo | Where-Object { $_ -match '^host:\s+' } | Select-Object -First 1
    if ($rustcExit -ne 0 -or -not $hostLine) {
        throw "Cannot identify the installed Rust host"
    }
    $rustHost = $hostLine.Substring(5).Trim()
    if (-not $rustHost.EndsWith('-pc-windows-msvc')) {
        return
    }
    $targetArch = switch (($rustHost -split '-')[0]) {
        'x86_64' { 'amd64' }
        'aarch64' { 'arm64' }
        'i686' { 'x86' }
        default { throw "Unsupported MSVC Rust host: $rustHost" }
    }
    # VsDevCmd documents amd64 host tools for amd64 and arm64 targets.
    $hostArch = 'amd64'
    $programFilesX86 = [System.Environment]::GetEnvironmentVariable('ProgramFiles(x86)')
    if (-not $programFilesX86) {
        throw 'ProgramFiles(x86) is missing; cannot locate Visual Studio'
    }
    $vswhere = Join-Path $programFilesX86 'Microsoft Visual Studio\Installer\vswhere.exe'
    if (-not (Test-Path -LiteralPath $vswhere)) {
        throw "Visual Studio locator is missing: $vswhere"
    }
    $vswhereArgs = @('-latest', '-products', '*', '-property', 'installationPath')
    if ($targetArch -ne 'arm64') {
        $vswhereArgs += @('-requires', 'Microsoft.VisualStudio.Component.VC.Tools.x86.x64')
    }
    $vsInstall = & $vswhere @vswhereArgs
    if ($LASTEXITCODE -ne 0 -or -not $vsInstall) {
        throw 'Visual Studio with MSVC tools is required for native Rust tests'
    }
    $vsDevCmd = Join-Path $vsInstall 'Common7\Tools\VsDevCmd.bat'
    if (-not (Test-Path -LiteralPath $vsDevCmd)) {
        throw "Visual Studio developer command is missing: $vsDevCmd"
    }

    # Import the compiler environment into this PowerShell process. RustConfig.Env
    # passes these four variables to the isolated Mage process and Cargo.
    $devEnv = & cmd.exe /d /c ('"{0}" -no_logo -arch={1} -host_arch={2} >nul && set' -f $vsDevCmd, $targetArch, $hostArch)
    if ($LASTEXITCODE -ne 0) {
        throw "Visual Studio developer command failed: $vsDevCmd"
    }
    foreach ($line in $devEnv) {
        if ($line -match '^(PATH|INCLUDE|LIB|LIBPATH)=(.*)$') {
            if ($Matches[1] -eq 'PATH') {
                $env:PATH = $Matches[2]
            } else {
                [System.Environment]::SetEnvironmentVariable($Matches[1], $Matches[2], 'Process')
            }
        }
    }
    $linkers = @(& where.exe link.exe)
    $linkLookupExit = $LASTEXITCODE
    $linker = $linkers | Select-Object -First 1
    $vcTools = Join-Path $vsInstall 'VC\Tools\MSVC'
    if ($linkLookupExit -ne 0 -or -not $linker -or -not $linker.StartsWith($vcTools, [System.StringComparison]::OrdinalIgnoreCase)) {
        throw "MSVC link.exe is not first on PATH; found $linker"
    }
    Write-Host "Using MSVC linker: $linker"
}

try {
    Write-Host "----------------------------------------------------------------"
    Write-Host "WARNING: Running unit tests on slow systems can take a LONG time"
    Write-Host "         Recommended to only run on 16+ CPU cores and 32Gb+ RAM"
    Write-Host "----------------------------------------------------------------"

    # The server package embeds this generated archive. Prepare it before
    # the isolated test home hides the Cargo cache.
    Invoke-ExternalCommand -FilePath "go" -Arguments @("run", "-mod=vendor", "./util/cmd/vendor-archive") -Environment @{ GOOS = ""; GOARCH = "" }

    $tags = "osusergo,netgo,go_sqlite"

    # Mage builds run Go from deeply nested temporary working directories.
    $testTempDir = [System.IO.Path]::GetTempPath()
    if ($env:RUNNER_TEMP) {
        $testTempDir = $env:RUNNER_TEMP
    }
    $script:TestTmpRoot = Join-Path $testTempDir ("slv-" + [System.IO.Path]::GetRandomFileName())
    New-Item -ItemType Directory -Path $script:TestTmpRoot | Out-Null
    $script:CreatedTestRoot = $true

    $env:SLIVER_ROOT_DIR = Join-Path $script:TestTmpRoot "sliver"
    $env:SLIVER_CLIENT_DIR = Join-Path $script:TestTmpRoot "sliver-client"
    $env:SLIVER_CLIENT_ROOT_DIR = $env:SLIVER_CLIENT_DIR
    # Keep the installed rustup toolchains visible when HOME is isolated.
    if (-not $env:RUSTUP_HOME) {
        $rustupUserHome = if ($env:USERPROFILE) { $env:USERPROFILE } else { $env:HOME }
        if ($rustupUserHome) {
            $rustupHome = Join-Path $rustupUserHome ".rustup"
            if (Test-Path -LiteralPath (Join-Path $rustupHome "toolchains")) {
                $env:RUSTUP_HOME = $rustupHome
            }
        }
    }
    $env:HOME = Join-Path $script:TestTmpRoot "home"
    $env:XDG_CONFIG_HOME = Join-Path $script:TestTmpRoot "xdg-config"
    $env:XDG_CACHE_HOME = Join-Path $script:TestTmpRoot "xdg-cache"
    $env:XDG_DATA_HOME = Join-Path $script:TestTmpRoot "xdg-data"
    $env:TMPDIR = Join-Path $script:TestTmpRoot "tmp"
    $env:TMP = $env:TMPDIR
    $env:TEMP = $env:TMPDIR
    $env:GOCACHE = Join-Path $script:TestTmpRoot "go-cache"
    $env:GOTMPDIR = Join-Path $script:TestTmpRoot "g"
    if ($env:GOFLAGS) {
        $env:GOFLAGS = ($env:GOFLAGS.Trim() + " -mod=vendor").Trim()
    } else {
        $env:GOFLAGS = "-mod=vendor"
    }

    @(
        $env:SLIVER_ROOT_DIR,
        $env:SLIVER_CLIENT_DIR,
        $env:HOME,
        $env:XDG_CONFIG_HOME,
        $env:XDG_CACHE_HOME,
        $env:XDG_DATA_HOME,
        $env:TMPDIR,
        $env:GOCACHE,
        $env:GOTMPDIR
    ) | ForEach-Object {
        New-Item -ItemType Directory -Path $_ -Force | Out-Null
    }

    $isWindowsPlatform = [System.Runtime.InteropServices.RuntimeInformation]::IsOSPlatform(
        [System.Runtime.InteropServices.OSPlatform]::Windows
    )
    if ($isWindowsPlatform) {
        Initialize-WindowsRustLinker
    }
    $sliverGoBin = Join-Path $env:SLIVER_ROOT_DIR "go\bin"
    if (-not $isWindowsPlatform) {
        $env:PATH = [string]::Join([System.IO.Path]::PathSeparator, @($sliverGoBin, $env:PATH))
    }

    Write-Host "Using isolated temp directories:"
    Write-Host "  SLIVER_ROOT_DIR=$env:SLIVER_ROOT_DIR"
    Write-Host "  SLIVER_CLIENT_DIR=$env:SLIVER_CLIENT_DIR"

    Invoke-TestStep -Name "unpack server assets" -Action {
        Invoke-UnpackServerAssets
        foreach ($tool in @("go", "garble")) {
            $toolName = if ($isWindowsPlatform) { "$tool.exe" } else { $tool }
            $toolPath = Join-Path $sliverGoBin $toolName
            if (-not (Test-Path -LiteralPath $toolPath -PathType Leaf)) {
                throw "Server asset unpack did not create $toolPath"
            }
        }
    }

    $testDirs = @(Get-TestDirectories)
    $clientTestPkgs = @()
    $implantTestPkgs = @()
    $serverUtilTestPkgs = @()
    $untaggedTestPkgs = @()
    $e2eSupportTestPkgs = @()

    foreach ($testDir in $testDirs) {
        $pkg = if ($testDir.StartsWith(".")) { $testDir } else { "./$testDir" }
        switch -Wildcard ($pkg) {
            "./server/c2" { continue }
            "./client/*" {
                $clientTestPkgs += $pkg
                continue
            }
            "./implant/*" {
                $implantTestPkgs += $pkg
                continue
            }
            "./server/*" {
                $serverUtilTestPkgs += $pkg
                continue
            }
            "./util*" {
                $serverUtilTestPkgs += $pkg
                continue
            }
            "./docs" {
                $untaggedTestPkgs += $pkg
                continue
            }
            "./protobuf/*" {
                $untaggedTestPkgs += $pkg
                continue
            }
            "./test/e2e" {
                $e2eSupportTestPkgs += $pkg
                continue
            }
            "./test/e2e/*" {
                $e2eSupportTestPkgs += $pkg
                continue
            }
            default {
                throw "No test runner configured for discovered package: $pkg"
            }
        }
    }

    foreach ($pkg in $clientTestPkgs) {
        if (Test-SkipPackage -Package $pkg -Tags "client,$tags") {
            continue
        }

        Invoke-TestStep -Name $pkg -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-tags=client,$tags", $pkg)
        }
    }

    foreach ($pkg in $e2eSupportTestPkgs) {
        if (Test-SkipPackage -Package $pkg -Tags "client,$tags") {
            continue
        }

        Invoke-TestStep -Name $pkg -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-tags=client,$tags", $pkg)
        }
    }

    foreach ($pkg in $implantTestPkgs) {
        if (Test-SkipPackage -Package $pkg) {
            continue
        }

        Invoke-TestStep -Name $pkg -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("test", $pkg)
        }
    }

    foreach ($pkg in $untaggedTestPkgs) {
        if (Test-SkipPackage -Package $pkg) {
            continue
        }

        Invoke-TestStep -Name $pkg -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("test", $pkg)
        }
    }

    # Includes generation helpers without the sliver_generate compilation tests.
    foreach ($pkg in $serverUtilTestPkgs) {
        if (Test-SkipPackage -Package $pkg -Tags "server,$tags") {
            continue
        }

        switch ($pkg) {
            "./server/assets/traffic-encoders" {
                Invoke-TestStep -Name $pkg -Action {
                    Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-timeout", "10m", "-tags=server,$tags", $pkg)
                }
                continue
            }
            "./server/encoders" {
                Invoke-TestStep -Name $pkg -Action {
                    Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-timeout", "10m", "-tags=server,$tags", $pkg)
                }
                continue
            }
            "./server/rpc" {
                Invoke-TestStep -Name $pkg -Action {
                    Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-vet=off", "-timeout", "30m", "-tags=server,$tags", $pkg)
                }
                continue
            }
            default {
                Invoke-TestStep -Name $pkg -Action {
                    Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-tags=server,$tags", $pkg)
                }
            }
        }
    }

    Invoke-TestStep -Name "./server/c2" -Action {
        Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-tags=server,$tags", "./server/c2")
    }

    if ($UnitOnly) {
        Write-Host ""
        Write-Host "Skipping ./server/c2 e2e tests (--unit-only)"
    } else {
        Invoke-TestStep -Name "./server/c2 (e2e yamux)" -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-tags=server,$tags,sliver_e2e", "./server/c2", "-run", "Test(MTLS|WG)Yamux_", "-count=1")
        }
        Invoke-TestStep -Name "./server/c2 (e2e dns)" -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("test", "-tags=server,$tags,sliver_e2e", "./server/c2", "-run", "TestDNS_", "-count=1")
        }
    }

    if (-not $SkipGenerate) {
        # The package tests above no longer need their Go build cache. Reclaim it
        # before the cross-platform generation matrix starts so long CI runs do
        # not exhaust the runner's disk while retaining the implant compiler cache.
        Invoke-TestStep -Name "clean Go build cache" -Action {
            Invoke-ExternalCommand -FilePath "go" -Arguments @("clean", "-cache")
        }

        $generateGoMaxProcs = if ($env:SLIVER_GENERATE_GOMAXPROCS) { $env:SLIVER_GENERATE_GOMAXPROCS } else { "2" }
        $generateGoP = if ($env:SLIVER_GENERATE_GO_P) { $env:SLIVER_GENERATE_GO_P } else { "1" }
        $generateTestParallel = if ($env:SLIVER_GENERATE_TEST_PARALLEL) { $env:SLIVER_GENERATE_TEST_PARALLEL } else { "1" }

        Invoke-TestStep -Name "./server/generate" -Action {
            Invoke-ExternalCommand -FilePath "go" `
                -Arguments @("test", "-timeout", "6h", "-p", $generateGoP, "-parallel", $generateTestParallel, "-tags=server,$tags,sliver_generate", "./server/generate") `
                -Environment @{
                    GOMAXPROCS = $generateGoMaxProcs
                    GOPROXY    = "off"
                }
        }

        # The ordinary package pass already ran the untagged catalog test.
        Invoke-TestStep -Name "./server/generate/zergbuild" -Action {
            Invoke-ExternalCommand -FilePath "go" `
                -Arguments @("test", "-timeout", "6h", "-p", $generateGoP, "-parallel", $generateTestParallel, "-tags=server,$tags,sliver_generate", "-skip", '^TestZergCatalogBuildMatrix$', "./server/generate/zergbuild") `
                -Environment @{
                    GOMAXPROCS = $generateGoMaxProcs
                    GOPROXY    = "off"
                }
        }

        # Keep the tagged RPC builds in the same generation gate as Unix.
        # Each case has its own timeout and build workspace.
        $rpcGenerateTests = @(
            "TestExecuteBuildSliverNativeExecutable",
            "TestGenerateRetainedWorkspace",
            "TestGenerateLegacySliverObfuscatedDarwinRetainsWorkspace",
            "TestOnDemandShellcodeBuildRecord",
            "TestM4GenerateShellcodeFinalParity",
            "TestM4GenerateStageFinalParity",
            "TestGenerateSpoofMetadataAppliesPETimestampOverBufnet",
            "TestM6AuthoredProfileBuildFreezesSnapshot",
            "TestM6MigratedProfileBuildPreservesLegacyConfig",
            "TestM7MinimalCoreAdvertisedTargets",
            "TestM7MinimalCoreLiveMTLSPing",
            "TestM7MinimalCoreLiveMTLSBeaconPing",
            "TestM7RemoteMinimalCoreLiveWorker",
            "TestM7RemoteMinimalCoreSeparateProcessWorker"
        )
        foreach ($rpcGenerateTest in $rpcGenerateTests) {
            Invoke-TestStep -Name "./server/rpc ($rpcGenerateTest)" -Action {
                Invoke-ExternalCommand -FilePath "go" `
                    -Arguments @("test", "-vet=off", "-timeout", "30m", "-p", $generateGoP, "-parallel", $generateTestParallel, "-tags=server,$tags,sliver_generate", "-run", "^${rpcGenerateTest}$", "-count=1", "./server/rpc") `
                    -Environment @{
                        GOMAXPROCS = $generateGoMaxProcs
                        GOPROXY    = "off"
                    }
            }
        }
    } else {
        Write-Host ""
        if ($UnitOnly) {
            Write-Host "Skipping ./server/generate compilation tests (--unit-only)"
        } else {
            Write-Host "Skipping ./server/generate compilation tests (--skip-generate)"
        }
    }
} finally {
    Stop-TestProcesses
    Remove-TestRoot
}
