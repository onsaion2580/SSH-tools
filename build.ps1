# 构建 SSH Console（Go + WebView2 版）
# 用法：  .\build.ps1
$ErrorActionPreference = "Stop"

# 优先用 PATH 里的 go；没有就依次找几个常见安装位置
$goExe = $null
$cmd = Get-Command go.exe -ErrorAction SilentlyContinue
if ($cmd) {
    $goExe = $cmd.Source
} else {
    $candidates = @(
        "$env:ProgramFiles\Go\bin\go.exe",
        "$env:LOCALAPPDATA\Programs\Go\bin\go.exe",
        "$env:USERPROFILE\go\bin\go.exe",
        "D:\dev\go\bin\go.exe"
    )
    foreach ($p in $candidates) {
        if (Test-Path -LiteralPath $p) { $goExe = $p; break }
    }
}
if (-not $goExe) {
    Write-Host "未找到 Go，请先安装 Go 1.26+ 并把它加入 PATH（国内可用清华镜像）。" -ForegroundColor Red
    exit 1
}
$env:Path = [System.IO.Path]::GetDirectoryName($goExe) + ";" + $env:Path
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.google.cn"

Set-Location $PSScriptRoot
New-Item -ItemType Directory -Force -Path dist | Out-Null

Write-Host "正在编译 ..." -ForegroundColor Cyan
& $goExe build -trimpath -ldflags="-H windowsgui -s -w" -o dist\SSH-Console.exe .
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$f = Get-Item dist\SSH-Console.exe
Write-Host ("完成：{0}  {1:N2} MB" -f $f.FullName, ($f.Length / 1MB)) -ForegroundColor Green
