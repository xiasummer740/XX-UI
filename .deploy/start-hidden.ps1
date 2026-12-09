# 无窗口启动 console 程序（本机验收专用）
# 背景：x-ui 测试实例是 console 子系统程序，用 Start-Process 直起会弹出黑框窗口，老板明确禁止弹到桌面。
# 2026-12-09 本机一次性实测记录（测试 exe 已删，不可复跑，非可复验事实）：
#   - Start-Process（含 -WindowStyle Hidden / -RedirectStandard*）→ 仍弹黑框
#   - wscript + VBS(sh.Run ... ,0,False)                        → 进程即刻退出，退出码/日志未留存
#   - -H windowsgui 链接的产物                                   → 同样即刻退出，退出码未留存
#   - .NET ProcessStartInfo{UseShellExecute=$false; CreateNoWindow=$true} → 起得来，端口正常监听，无窗口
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
if ($null -eq $EnvVars) { $EnvVars = @{} }

# 端口已被别的进程占着就先停手：否则我们会误报启动成功，而自己的进程 bind 失败退化成孤儿
$busy = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue
if ($busy) {
    Write-Output "FAIL: 端口 $Port 已被 pid=$($busy[0].OwningProcess) 占用，先释放或换 -Port"
    exit 1
}

$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $Exe
$psi.WorkingDirectory = $WorkDir
$psi.UseShellExecute = $false
$psi.CreateNoWindow = $true          # 关键：不分配控制台窗口
foreach ($k in $EnvVars.Keys) { $psi.EnvironmentVariables[$k] = [string]$EnvVars[$k] }

$proc = [System.Diagnostics.Process]::Start($psi)

$deadline = (Get-Date).AddSeconds($TimeoutSec)
$mine = $null
while ((Get-Date) -lt $deadline) {
    if ($proc.HasExited) { break }
    # 必须校验监听者就是本次起的进程，避免把别人的监听当成自己的
    $mine = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue |
        Where-Object { $_.OwningProcess -eq $proc.Id }
    if ($mine) { break }
    Start-Sleep -Milliseconds 500
}

if ($proc.HasExited) {
    Write-Output "FAIL: 进程已退出 exitcode=$($proc.ExitCode)（看 $WorkDir\log\*.log）"
    exit 1
}
if (-not $mine) {
    # 按端口反查一起收：万一被启程序 spawn 出持有监听的子进程，只杀父 pid 会留孤儿
    Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue |
        Where-Object { $_.OwningProcess -eq $proc.Id } |
        ForEach-Object { Stop-Process -Id $_.OwningProcess -Force -ErrorAction SilentlyContinue }
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    $null = $proc.WaitForExit(5000)
    $state = if ($proc.HasExited) { "已结束 pid=$($proc.Id)" } else { "未能结束 pid=$($proc.Id)，请手工 Stop-Process" }
    Write-Output "FAIL: $Port 未在 $TimeoutSec 秒内由 pid=$($proc.Id) 监听，$state"
    exit 1
}

Write-Output "OK: pid=$($proc.Id) 端口=$Port 已监听（归属校验通过） 可执行=$Exe"
