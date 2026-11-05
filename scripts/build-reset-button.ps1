$ErrorActionPreference = 'Stop'
$resetProjectRoot = Split-Path -Parent $PSScriptRoot
$resetOutput = Join-Path $resetProjectRoot 'build\reset-button'
dotnet publish (Join-Path $resetProjectRoot 'desktop\reset-button\Mika.Reset.csproj') -c Release -r win-x64 --self-contained true -p:PublishSingleFile=true -p:IncludeNativeLibrariesForSelfExtract=true -p:DebugType=None -o $resetOutput --nologo
if ($LASTEXITCODE -ne 0) { throw 'RESET 应用构建失败。' }
Write-Output (Join-Path $resetOutput 'Mika.Reset.exe')
