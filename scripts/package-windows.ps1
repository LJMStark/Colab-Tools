# Build the portable x64 release with its icon and Windows version metadata.
$ErrorActionPreference = 'Stop'
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $version = (Get-Content mygo.json -Raw | ConvertFrom-Json).version
    $env:CGO_ENABLED = '0'
    $env:GOFLAGS = '-trimpath'
    go tool mygo build -platform windows/amd64 -skip-installer -o build/win .
    if ($LASTEXITCODE -ne 0) { throw "MyGo build exited with $LASTEXITCODE" }
    $exe = Get-Item 'build/win/windows-amd64/Colab Tools.exe'
    $zip = "build/Colab-Tools-v$version-Windows-x86_64.zip"
    Compress-Archive -LiteralPath $exe.FullName -DestinationPath $zip -Force
    Get-FileHash -Algorithm SHA256 $zip
} finally {
    Pop-Location
}
