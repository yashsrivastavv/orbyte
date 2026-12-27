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
if (!(Get-Item "$aliases\orbyte.exe" -ErrorAction SilentlyContinue)) { throw "no orbyte alias" }
$v = & "$aliases\orbyte.exe" version
"orbyte version: $v"
if ("$v" -notmatch "^orbyte ") { throw "the orbyte alias does not run the command line" }
if (@((Get-AppxPackageManifest $p).Package.Applications.Application).Count -ne 1) { throw "the Store refuses hidden apps: one Application only" }
New-Item -ItemType Directory -Force "$env:USERPROFILE\.orbyte" | Out-Null
Set-Content "$env:USERPROFILE\.orbyte\windows-mode" native
# Started as the Start menu does it, so what the test needs goes in the user's
# own environment: a stand-in agent that shows its task, and a program named
# claude, or the app would ask for Claude Code.
$stub = Join-Path $env:TEMP "stub"
New-Item -ItemType Directory -Force $stub | Out-Null
Copy-Item "$env:SystemRoot\System32\where.exe" "$stub\claude.exe"
[Environment]::SetEnvironmentVariable("ORBYTE_AGENT_CMD", "cmd.exe /k echo", "User")
[Environment]::SetEnvironmentVariable("ORBYTE_CORE", "0", "User")
[Environment]::SetEnvironmentVariable("Path", "$([Environment]::GetEnvironmentVariable('Path', 'User'));$stub", "User")
Start-Process "shell:AppsFolder\$($p.PackageFamilyName)!Orbyte"
$ok = $false
foreach ($i in 1..40) { Start-Sleep 1; try { $t = Invoke-RestMethod http://127.0.0.1:7733/api/v1/tray -TimeoutSec 3; $ok = $true; break } catch {} }
if (!$ok) { Get-Content "$env:USERPROFILE\.orbyte\app-daemon.log" -Tail 20 -ErrorAction SilentlyContinue; Get-Process | Where-Object MainWindowTitle | Format-Table Name, MainWindowTitle; throw "the daemon did not start from the package" }
$t | ConvertTo-Json
$w = $null
foreach ($i in 1..20) { $w = Get-Process Orbyte -ErrorAction SilentlyContinue | Where-Object MainWindowTitle -eq "Orbyte"; if ($w) { break }; Start-Sleep 1 }
if (!$w) { throw "Orbyte's own window did not open" }
Get-Process orbyte | Format-List Path

# An agent started by the packaged daemon, in its own terminal and worktree.
$repo = Join-Path $env:TEMP "msix-repo"
git init -q -b main $repo
git -C $repo -c user.email=a@b -c user.name=a commit -q --allow-empty -m init
$body = @{ repo = $repo; prompt = "hello-from-the-store" } | ConvertTo-Json
$s = Invoke-RestMethod http://127.0.0.1:7733/api/v1/sessions -Method Post -ContentType application/json -Body $body
$seen = $false
foreach ($i in 1..20) {
  Start-Sleep 1
  $screen = (Invoke-RestMethod "http://127.0.0.1:7733/api/v1/sessions/$($s.id)/screen").screen
  if ($screen -match "hello-from-the-store") { $seen = $true; break }
}
if (!$seen) { $screen; Get-Content "$env:USERPROFILE\.orbyte\app-daemon.log" -Tail 10; throw "the agent did not start" }
"An agent runs from the package"
Invoke-RestMethod "http://127.0.0.1:7733/api/v1/sessions/$($s.id)/kill" -Method Post -ContentType application/json -Body "{}" | Out-Null
Invoke-RestMethod http://127.0.0.1:7733/api/v1/shutdown -Method Post -ContentType application/json -Body "{}" | Out-Null
Remove-AppxPackage $p.PackageFullName
