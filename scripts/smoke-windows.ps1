param([Parameter(Mandatory)][string]$Archive, [Parameter(Mandatory)][string]$Destination)
$ErrorActionPreference = 'Stop'
Expand-Archive -LiteralPath $Archive -DestinationPath $Destination
$exe = Get-Item (Join-Path $Destination 'Colab Tools.exe')
$bytes = [IO.File]::ReadAllBytes($exe.FullName)
$pe = [BitConverter]::ToInt32($bytes, 0x3c)
if ([BitConverter]::ToUInt32($bytes, $pe) -ne 0x4550 -or [BitConverter]::ToUInt16($bytes, $pe + 4) -ne 0x8664) {
    throw 'Expected a Windows x64 PE executable'
}
if ([Text.Encoding]::UTF8.GetString($bytes) -match '/Users/[\w.-]+/') { throw 'Local build path in executable' }
$env:COLAB_TOOLS_CONFIG_DIR = Join-Path $Destination 'Smoke profile'
$p = Start-Process -FilePath $exe.FullName -PassThru
try {
    $deadline = [DateTime]::UtcNow.AddSeconds(50)
    do {
        Start-Sleep -Milliseconds 350
        $p.Refresh()
        if ($p.HasExited) { throw "App exited before showing a window ($($p.ExitCode))" }
    } until (($p.MainWindowHandle -ne 0 -and $p.MainWindowTitle -eq 'Colab Tools') -or [DateTime]::UtcNow -gt $deadline)
    if ($p.MainWindowHandle -eq 0 -or $p.MainWindowTitle -ne 'Colab Tools') { throw 'Main window did not open' }

    Add-Type -AssemblyName System.Drawing
    Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class SmokeWindow {
    [StructLayout(LayoutKind.Sequential)] public struct Rect { public int Left, Top, Right, Bottom; }
    [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr window, out Rect rect);
    [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr window, IntPtr dc, uint flags);
    [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
}
'@
    [void][SmokeWindow]::SetProcessDPIAware()
    $rect = New-Object SmokeWindow+Rect
    if (-not [SmokeWindow]::GetWindowRect($p.MainWindowHandle, [ref]$rect)) { throw 'Cannot read window size' }
    $bitmap = New-Object Drawing.Bitmap (($rect.Right - $rect.Left), ($rect.Bottom - $rect.Top))
    $graphics = [Drawing.Graphics]::FromImage($bitmap)
    try {
        Start-Sleep -Seconds 3
        $dc = $graphics.GetHdc()
        try {
            if (-not [SmokeWindow]::PrintWindow($p.MainWindowHandle, $dc, 2)) { throw 'Window capture failed' }
        } finally { $graphics.ReleaseHdc($dc) }
        $bitmap.Save((Join-Path $Destination 'windows-main.png'), [Drawing.Imaging.ImageFormat]::Png)
        $colors = [Collections.Generic.HashSet[int]]::new()
        for ($y = 70; $y -lt $bitmap.Height - 20; $y += 5) {
            for ($x = 20; $x -lt $bitmap.Width - 20; $x += 5) { [void]$colors.Add($bitmap.GetPixel($x, $y).ToArgb()) }
        }
        if ($colors.Count -lt 16) { throw "Window content is blank ($($colors.Count) colors)" }
        Write-Host "Verified $($p.MainWindowTitle), $($bitmap.Width)x$($bitmap.Height), $($colors.Count) sampled colors"
    } finally { $graphics.Dispose(); $bitmap.Dispose() }
} finally {
    if (-not $p.HasExited) { $p.Kill(); $p.WaitForExit() }
}
