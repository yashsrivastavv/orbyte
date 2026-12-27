# CI: installs the Microsoft Store package's folder on this PC, as developer
# mode allows without a signature, and runs Orbyte from it.
$ErrorActionPreference = "Stop"
$env:ORBYTE_CORE = "0"
New-Item -Path HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock -Force | Out-Null
New-ItemProperty -Path HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock -Name AllowDevelopmentWithoutDevLicense -Value 1 -PropertyType DWORD -Force | Out-Null
Add-AppxPackage -Register (Resolve-Path dist\msix\AppxManifest.xml).Path
$p = Get-AppxPackage orbyte.Orbyte
$p | Format-List Name, Version, PackageFamilyName, Status
if (!$p) { throw "not installed" }
$aliases = "$env:LOCALAPPDATA\Microsoft\WindowsApps"
foreach ($a in "orbyte.exe", "OrbyteApp.exe") { if (!(Get-Item "$aliases\$a" -ErrorAction SilentlyContinue)) { throw "no $a alias" } }
& "$aliases\orbyte.exe" version
New-Item -ItemType Directory -Force "$env:USERPROFILE\.orbyte" | Out-Null
Set-Content "$env:USERPROFILE\.orbyte\windows-mode" native
Start-Process "shell:AppsFolder\$($p.PackageFamilyName)!Orbyte"
$ok = $false
foreach ($i in 1..40) { Start-Sleep 1; try { $t = Invoke-RestMethod http://127.0.0.1:7733/api/v1/tray -TimeoutSec 3; $ok = $true; break } catch {} }
if (!$ok) { Get-Content "$env:USERPROFILE\.orbyte\app-daemon.log" -Tail 20 -ErrorAction SilentlyContinue; Get-Process | Where-Object MainWindowTitle | Format-Table Name, MainWindowTitle; throw "the daemon did not start from the package" }
$t | ConvertTo-Json
Remove-AppxPackage $p.PackageFullName
