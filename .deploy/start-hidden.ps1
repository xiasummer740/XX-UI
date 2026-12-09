# 无窗口启动 console 程序（本机验收专用）
# 背景：x-ui 测试实例是 console 子系统程序，用 Start-Process 直起会弹出黑框窗口，老板明确禁止弹到桌面。
# 实测结论（2026-12-09）：
#   - Start-Process（含 -WindowStyle Hidden / -RedirectStandard*）→ 仍弹黑框
#   - wscript + VBS(sh.Run ... ,0,False)                        → 进程起不来（隐藏控制台下立刻退出）
#   - -H windowsgui 链接的产物                                   → 也起不来（疑似依赖控制台句柄）
#   - .NET ProcessStartInfo{UseShellExecute=$false; CreateNoWindow=$true} → ✅ 无窗口且端口正常监听
# 用法：
#   .\.deploy\start-hidden.ps1 -Exe .\.e2e-tmp\x-ui-new-1209.exe -WorkDir .\.e2e-tmp -Port 22000
# 停止：Stop-Process -Id <返回的 pid> -Force
# 收尾：验收跑完立刻删掉测试 exe（`rm .e2e-tmp\x-ui-*.exe`）—— 它没有代码签名，双击会弹「无法验证发布者」吓到老板。
param(
    [Parameter(Mandatory = $true)][string]$Exe,
    [string]$WorkDir = (Get-Location).Path,
    [int]$Port = 22000,
    [int]$TimeoutSec = 40,
    [hashtable]$EnvVars = @{ XUI_DB_FOLDER = 'db'; XUI_BIN_FOLDER = 'bin'; XUI_LOG_FOLDER = 'log' }
)

$Exe = (Resolve-Path $Exe).Path
$WorkDir = (Resolve-Path $WorkDir).Path

$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $Exe
$psi.WorkingDirectory = $WorkDir
$psi.UseShellExecute = $false
$psi.CreateNoWindow = $true          # 关键：不分配控制台窗口
foreach ($k in $EnvVars.Keys) { $psi.EnvironmentVariables[$k] = [string]$EnvVars[$k] }

$proc = [System.Diagnostics.Process]::Start($psi)

$deadline = (Get-Date).AddSeconds($TimeoutSec)
$listen = $null
while ((Get-Date) -lt $deadline) {
    if ($proc.HasExited) { break }
    $listen = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue
    if ($listen) { break }
    Start-Sleep -Milliseconds 500
}

if ($proc.HasExited) {
    Write-Output "FAIL: 进程已退出 exitcode=$($proc.ExitCode)（看 $WorkDir\log\*.log）"
    exit 1
}
if (-not $listen) {
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    Write-Output "FAIL: $Port 未在 $TimeoutSec 秒内监听，已结束进程 $($proc.Id)"
    exit 1
}

Write-Output "OK: pid=$($proc.Id) 端口=$Port 已监听 可执行=$Exe"
