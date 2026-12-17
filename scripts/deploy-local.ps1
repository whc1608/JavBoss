<#
.SYNOPSIS
  本地构建并部署 JavBoss 定制版（Windows），替代 push + GitHub Actions + 下载产物的流程。

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File scripts\deploy-local.ps1
  powershell -ExecutionPolicy Bypass -File scripts\deploy-local.ps1 -SkipBackend   # 只更新前端
  powershell -ExecutionPolicy Bypass -File scripts\deploy-local.ps1 -NoRestart     # 只构建不重启服务
#>
[CmdletBinding()]
param(
  [string]$DeployDir = "D:\Software\javboss",
  [string]$Version = "dev-local",
  [switch]$SkipFrontend,
  [switch]$SkipBackend,
  [switch]$NoRestart,
  [int]$Parallel = 0
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
$GoBinDir = "D:\DevKit\Go\bin"
$GccBinDir = "D:\DevKit\WinLibs\mingw64\bin"
$HealthUrl = "http://127.0.0.1:8655/healthz"

function Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Fail($msg) { Write-Host "!! $msg" -ForegroundColor Red; exit 1 }

# --- 工具链 ---------------------------------------------------------------
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
  if (Test-Path (Join-Path $GoBinDir "go.exe")) { $env:PATH = "$GoBinDir;$env:PATH" }
  else { Fail "找不到 go，请确认 $GoBinDir\go.exe 存在" }
}
if (-not (Get-Command x86_64-w64-mingw32-gcc -ErrorAction SilentlyContinue)) {
  if (Test-Path (Join-Path $GccBinDir "x86_64-w64-mingw32-gcc.exe")) { $env:PATH = "$GccBinDir;$env:PATH" }
  else { Fail "找不到 MinGW gcc，请确认 $GccBinDir 存在" }
}
$env:CGO_ENABLED = "1"
$env:CC = "x86_64-w64-mingw32-gcc"
if (-not $env:GOPATH) { $env:GOPATH = "D:\DevKit\GoPath" }
if (-not $env:GOCACHE) { $env:GOCACHE = "D:\DevKit\GoCache" }
if (-not $env:GOPROXY) { $env:GOPROXY = "https://goproxy.cn,direct" }
if ($Parallel -gt 0) { $env:GOFLAGS = "-p=$Parallel" }

if (-not (Test-Path $DeployDir)) { Fail "部署目录不存在: $DeployDir" }

# --- 前端 ----------------------------------------------------------------
if (-not $SkipFrontend) {
  Step "构建前端 (web)"
  Push-Location (Join-Path $RepoRoot "web")
  try {
    if (-not (Test-Path "node_modules")) { & npm install; if ($LASTEXITCODE -ne 0) { Fail "npm install 失败" } }
    & npm run build
    if ($LASTEXITCODE -ne 0) { Fail "前端构建失败" }
  } finally { Pop-Location }
}

# --- 后端 ----------------------------------------------------------------
$builtExe = $null
if (-not $SkipBackend) {
  Step "构建后端 (cmd/server)"
  $outDir = Join-Path $env:TEMP "javboss-local-build"
  New-Item -ItemType Directory -Force $outDir | Out-Null
  $builtExe = Join-Path $outDir "javboss.exe"
  $ldflags = "-s -w -X main.buildMode=release -X javboss/internal/common.Version=$Version -H windowsgui"
  Push-Location $RepoRoot
  try {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    & go build -ldflags="$ldflags" -o $builtExe ./cmd/server
    if ($LASTEXITCODE -ne 0) { Fail "后端构建失败" }
    $sw.Stop()
    Write-Host ("    编译耗时 {0:N1}s, 产物 {1:N1} MB" -f $sw.Elapsed.TotalSeconds, ((Get-Item $builtExe).Length / 1MB))
  } finally { Pop-Location }
}

# --- 停服务 --------------------------------------------------------------
$wasRunning = $false
if (-not $NoRestart) {
  $proc = Get-Process javboss -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$DeployDir*" }
  if ($proc) {
    Step "停止 javboss (PID $($proc.Id -join ','))"
    $wasRunning = $true
    $proc | Stop-Process -Force
    for ($i = 0; $i -lt 20; $i++) {
      Start-Sleep -Milliseconds 250
      if (-not (Get-Process javboss -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$DeployDir*" })) { break }
    }
  }
}

# --- 部署 ----------------------------------------------------------------
$deployExe = Join-Path $DeployDir "javboss.exe"
if (-not $SkipBackend) {
  Step "替换 javboss.exe"
  if (Test-Path $deployExe) {
    $backup = "$deployExe.backup-$(Get-Date -f yyyyMMdd-HHmmss)"
    Copy-Item $deployExe $backup
    Write-Host "    备份: $backup"
  }
  Copy-Item $builtExe $deployExe -Force
}

if (-not $SkipFrontend) {
  Step "同步 web\dist"
  $src = Join-Path $RepoRoot "web\dist"
  $dst = Join-Path $DeployDir "web\dist"
  New-Item -ItemType Directory -Force $dst | Out-Null
  robocopy $src $dst /MIR /NFL /NDL /NJH /NJS /NC /NS /NP | Out-Null
  if ($LASTEXITCODE -ge 8) { Fail "robocopy 失败 (exit $LASTEXITCODE)" }
}

# --- 启动与校验 ----------------------------------------------------------
if (-not $NoRestart) {
  Step "启动 javboss"
  Start-Process $deployExe -WorkingDirectory $DeployDir

  Step "健康检查 $HealthUrl"
  $ok = $false
  for ($i = 0; $i -lt 40; $i++) {
    Start-Sleep -Milliseconds 500
    try {
      $resp = Invoke-WebRequest -Uri $HealthUrl -UseBasicParsing -TimeoutSec 3
      if ($resp.StatusCode -eq 200 -and $resp.Headers["X-JavBoss"]) { $ok = $true; break }
    } catch { }
  }
  if ($ok) { Write-Host "OK 部署完成，服务已就绪" -ForegroundColor Green }
  elseif ($wasRunning) { Fail "服务未在 20s 内就绪，请检查 $DeployDir\logs" }
  else { Write-Host "服务未响应健康检查（原本未运行）" -ForegroundColor Yellow }
}

Write-Host "完成。" -ForegroundColor Green
