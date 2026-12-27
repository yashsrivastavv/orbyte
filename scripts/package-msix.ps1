# Builds dist\Orbyte.msix for the Microsoft Store from dist\msix, the folder
# scripts/package-windows.sh fills. Runs on Windows with the Windows SDK.
# The package is not signed: the Store does that. Upload it in Partner Center.
$ErrorActionPreference = "Stop"
Set-Location (Join-Path $PSScriptRoot "..")
$bin = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin\10.*\x64\makeappx.exe" |
  Sort-Object { [version]$_.Directory.Parent.Name } | Select-Object -Last 1 | ForEach-Object { $_.DirectoryName }
if (!$bin) { throw "the Windows SDK is not installed" }
$layout = (Resolve-Path dist\msix).Path
$cfg = Join-Path $env:TEMP "orbyte-pri.xml"
& "$bin\makepri.exe" createconfig /cf $cfg /dq en-US /o | Out-Null
# One package holds every icon size: no separate resource packages.
$x = [xml](Get-Content $cfg)
$n = $x.resources.SelectSingleNode("packaging")
if ($n) { $x.resources.RemoveChild($n) | Out-Null; $x.Save($cfg) }
& "$bin\makepri.exe" new /pr $layout /cf $cfg /mn "$layout\AppxManifest.xml" /of "$layout\resources.pri" /o | Out-Null
if ($LASTEXITCODE) { throw "makepri failed" }
& "$bin\makeappx.exe" pack /d $layout /p dist\Orbyte.msix /o | Select-Object -Last 3
if ($LASTEXITCODE) { throw "makeappx failed" }
Get-Item dist\Orbyte.msix
