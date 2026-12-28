# 构建 SSH Console（Go + WebView2 版）
# 用法：.\build.ps1（需先安装 Go 并加入 PATH）
$ErrorActionPreference = "Stop"
$goCmd = Get-Command go -ErrorAction SilentlyContinue
if ($goCmd) {
    $goBin = Split-Path -Parent $goCmd.Source
} else {
    $fallback = Join-Path $env:ProgramFiles "Go\bin\go.exe"
    if (Test-Path $fallback) { $goBin = Split-Path -Parent $fallback }
    else { Write-Host "未找到 Go 工具链，请安装 Go 或将 go 加入 PATH" -ForegroundColor Red; exit 1 }
}
$env:Path = "$goBin;" + $env:Path
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.google.cn"

Set-Location $PSScriptRoot
New-Item -ItemType Directory -Force -Path dist | Out-Null

Write-Host "正在编译 ..." -ForegroundColor Cyan
go build -trimpath -ldflags="-H windowsgui -s -w" -o dist\SSH-Console.exe .
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$f = Get-Item dist\SSH-Console.exe
Write-Host ("完成：{0}  {1:N2} MB" -f $f.FullName, ($f.Length / 1MB)) -ForegroundColor Green