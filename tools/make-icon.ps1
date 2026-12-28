param(
    [string]$src = (Join-Path $PSScriptRoot "..\assets\mytx.png"),
    [string]$ico = (Join-Path $PSScriptRoot "..\assets\app.ico"),
    [string]$preview = (Join-Path $PSScriptRoot "..\assets\app-icon-preview.png"),
  [switch]$plate   # 加这个开关才会垫深色圆角底板；默认完全按原图自己的圆角与透明区生成
)
Add-Type -AssemblyName System.Drawing

$srcImg = [System.Drawing.Image]::FromFile($src)

# 生成指定尺寸的图标位图：默认只做缩放，保留原图自己的圆角与透明外缘
function New-Frame {
  param([int]$size)
  $bmp = New-Object System.Drawing.Bitmap($size, $size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
  $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
  $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
  $g.CompositingQuality = [System.Drawing.Drawing2D.CompositingQuality]::HighQuality
  $g.Clear([System.Drawing.Color]::Transparent)

  if ($plate) {
    $r = [int]($size * 0.22)
    $rect = New-Object System.Drawing.Rectangle(0, 0, ($size - 1), ($size - 1))
    $path = New-Object System.Drawing.Drawing2D.GraphicsPath
    $d = $r * 2
    $path.AddArc($rect.X, $rect.Y, $d, $d, 180, 90)
    $path.AddArc($rect.Right - $d, $rect.Y, $d, $d, 270, 90)
    $path.AddArc($rect.Right - $d, $rect.Bottom - $d, $d, $d, 0, 90)
    $path.AddArc($rect.X, $rect.Bottom - $d, $d, $d, 90, 90)
    $path.CloseFigure()
    $brush = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
      (New-Object System.Drawing.Point(0, 0)),
      (New-Object System.Drawing.Point($size, $size)),
      [System.Drawing.Color]::FromArgb(255, 26, 42, 60),
      [System.Drawing.Color]::FromArgb(255, 13, 22, 33))
    $g.FillPath($brush, $path)
    $brush.Dispose(); $path.Dispose()
    $pad = [int]($size * 0.12)
    $g.DrawImage($srcImg, $pad, $pad, ($size - $pad * 2), ($size - $pad * 2))
  } else {
    # 铺满整个画布：原图自己的圆角 / 透明边就是最终轮廓
    $g.DrawImage($srcImg, 0, 0, $size, $size)
  }
  $g.Dispose()
  return $bmp
}

$sizes = @(16, 24, 32, 48, 64, 128, 256)
$pngs = @()
foreach ($s in $sizes) {
  $bmp = New-Frame $s
  $ms = New-Object System.IO.MemoryStream
  $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
  $bmp.Dispose()
  $pngs += ,($ms.ToArray())
  $ms.Dispose()
}

# 预览：棋盘格(看透明) / 浅色任务栏 / 深色 三种底并排
$big = New-Frame 256
$cell = 280
$pv = New-Object System.Drawing.Bitmap(($cell * 3), $cell, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
$pg = [System.Drawing.Graphics]::FromImage($pv)
$pg.Clear([System.Drawing.Color]::White)
$sq = 20
for ($y = 0; $y -lt $cell; $y += $sq) {
  for ($x = 0; $x -lt $cell; $x += $sq) {
    if (([int]($x / $sq) + [int]($y / $sq)) % 2 -eq 0) { $c = [System.Drawing.Color]::White } else { $c = [System.Drawing.Color]::FromArgb(255, 226, 226, 226) }
    $br = New-Object System.Drawing.SolidBrush($c)
    $pg.FillRectangle($br, $x, $y, $sq, $sq)
    $br.Dispose()
  }
}
$b2 = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 243, 243, 243))
$pg.FillRectangle($b2, $cell, 0, $cell, $cell)
$b2.Dispose()
$b3 = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 32, 32, 32))
$pg.FillRectangle($b3, ($cell * 2), 0, $cell, $cell)
$b3.Dispose()
$pg.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
for ($i = 0; $i -lt 3; $i++) { $pg.DrawImage($big, ($i * $cell + 12), 12, ($cell - 24), ($cell - 24)) }
$pg.Dispose()
$pv.Save($preview, [System.Drawing.Imaging.ImageFormat]::Png)
$pv.Dispose(); $big.Dispose()

# 写 ICO（每档都是带透明通道的 PNG 条目）
$fs = [System.IO.File]::Create($ico)
$bw = New-Object System.IO.BinaryWriter($fs)
$bw.Write([UInt16]0); $bw.Write([UInt16]1); $bw.Write([UInt16]$sizes.Count)
$offset = 6 + 16 * $sizes.Count
for ($i = 0; $i -lt $sizes.Count; $i++) {
  $s = $sizes[$i]; $data = $pngs[$i]
  $bw.Write([Byte]($(if ($s -ge 256) { 0 } else { $s })))
  $bw.Write([Byte]($(if ($s -ge 256) { 0 } else { $s })))
  $bw.Write([Byte]0); $bw.Write([Byte]0)
  $bw.Write([UInt16]1); $bw.Write([UInt16]32)
  $bw.Write([UInt32]$data.Length); $bw.Write([UInt32]$offset)
  $offset += $data.Length
}
foreach ($d in $pngs) { $bw.Write($d) }
$bw.Flush(); $bw.Close(); $fs.Close()
$srcImg.Dispose()
Write-Output ("ico: {0} ({1:N0} bytes)  preview: {2}  plate={3}" -f $ico, (Get-Item $ico).Length, $preview, [bool]$plate)
