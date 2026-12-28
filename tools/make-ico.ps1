param(
    [string]$src = (Join-Path $PSScriptRoot "..\assets\mytx.png"),
    [string]$out = (Join-Path $PSScriptRoot "..\assets\app.ico")
)
Add-Type -AssemblyName System.Drawing

$img = [System.Drawing.Image]::FromFile($src)
# 角像素透明度自检
$bmp0 = New-Object System.Drawing.Bitmap($img)
$c = $bmp0.GetPixel(0, 0)
Write-Output ("corner pixel: A={0} R={1} G={2} B={3}" -f $c.A, $c.R, $c.G, $c.B)
$bmp0.Dispose()

$sizes = @(16, 24, 32, 48, 64, 128, 256)
$pngs = @()
foreach ($s in $sizes) {
  $bmp = New-Object System.Drawing.Bitmap($s, $s, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
  $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
  $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
  $g.CompositingQuality = [System.Drawing.Drawing2D.CompositingQuality]::HighQuality
  $g.Clear([System.Drawing.Color]::Transparent)
  $g.DrawImage($img, 0, 0, $s, $s)
  $g.Dispose()
  $ms = New-Object System.IO.MemoryStream
  $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
  $bmp.Dispose()
  $pngs += ,($ms.ToArray())
  $ms.Dispose()
}
$img.Dispose()

$fs = [System.IO.File]::Create($out)
$bw = New-Object System.IO.BinaryWriter($fs)
$bw.Write([UInt16]0)          # reserved
$bw.Write([UInt16]1)          # type = icon
$bw.Write([UInt16]$sizes.Count)
$offset = 6 + 16 * $sizes.Count
for ($i = 0; $i -lt $sizes.Count; $i++) {
  $s = $sizes[$i]
  $data = $pngs[$i]
  $bw.Write([Byte]($(if ($s -ge 256) { 0 } else { $s })))  # width
  $bw.Write([Byte]($(if ($s -ge 256) { 0 } else { $s })))  # height
  $bw.Write([Byte]0)          # colors
  $bw.Write([Byte]0)          # reserved
  $bw.Write([UInt16]1)        # planes
  $bw.Write([UInt16]32)       # bpp
  $bw.Write([UInt32]$data.Length)
  $bw.Write([UInt32]$offset)
  $offset += $data.Length
}
foreach ($d in $pngs) { $bw.Write($d) }
$bw.Flush(); $bw.Close(); $fs.Close()
Write-Output ("ico written: {0}  {1:N0} bytes, sizes: {2}" -f $out, (Get-Item $out).Length, ($sizes -join ","))
