# CI: installs Orbyte-Setup.exe on this PC and runs it natively, without WSL.
$ErrorActionPreference = "Stop"
$dir = "$env:LOCALAPPDATA\Programs\Orbyte"
$env:ORBYTE_WINDOWS_MODE = "native"
$env:ORBYTE_CORE = "0"
$env:ORBYTE_UPDATE_CHECK = "0"
function Tray { Invoke-RestMethod http://127.0.0.1:7733/api/v1/tray -TimeoutSec 3 }
# Start-Process -Wait would also wait for what the program starts, and the
# installer starts Orbyte again.
function Run($exe, $arguments) { $p = Start-Process $exe -ArgumentList $arguments -PassThru; if (!$p.WaitForExit(60000)) { throw "$exe did not finish" } }
function WaitFor($what, $seconds, [scriptblock]$test) {
  foreach ($i in 1..$seconds) { try { if (& $test) { return } } catch {}; Start-Sleep 1 }
  Get-Content "$env:USERPROFILE\.orbyte\app-daemon.log" -Tail 20 -ErrorAction SilentlyContinue
  throw "timed out: $what"
}
Run dist\Orbyte-Setup.exe /S
if (!(Test-Path "$dir\bin\orbyte.exe")) { throw "the daemon's program is not installed" }
Start-Process "$dir\Orbyte.exe" -ArgumentList --background
WaitFor "the daemon answers" 40 { (Tray).os -eq "windows" }
"Running natively: $((Tray).version)"

# Installing again over it, as an update does, while the daemon runs.
Run dist\Orbyte-Setup.exe /S
if (!(Get-ChildItem "$dir\bin\old-*.exe")) { throw "the running program was not moved aside" }
WaitFor "the icon is back" 20 { Get-Process Orbyte -ErrorAction SilentlyContinue | Where-Object Path -eq "$dir\Orbyte.exe" }
if ((Tray).os -ne "windows") { throw "the daemon did not survive the update" }
Invoke-RestMethod http://127.0.0.1:7733/api/v1/restart -Method Post -ContentType application/json -Body "{}" | Out-Null
Start-Sleep 2
WaitFor "the daemon restarted" 30 { (Tray).os -eq "windows" }
WaitFor "it runs the new program" 10 { Get-Process orbyte | Where-Object Path -eq "$dir\bin\orbyte.exe" }

Run "$dir\Uninstall.exe" "/S _?=$dir"
Start-Sleep 2
if (Test-Path "$dir\bin") { Get-ChildItem -Recurse $dir; throw "files were left behind" }
if (Get-Process | Where-Object { $_.Path -like "$dir\*" }) { throw "still running after uninstalling" }
if (!(Test-Path "$env:USERPROFILE\.orbyte")) { throw "uninstalling must keep your data" }
"Uninstalled; data kept"
