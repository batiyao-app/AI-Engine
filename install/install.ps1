# Batiyao AI Engine installer for Windows:
#
#   irm https://batiyao.com/engine/install.ps1 | iex
#
# Downloads the latest release, checks its checksum and that Batiyao signed it,
# puts batiyao-engine on your PATH, gives this machine its
# Batiyao identity (you approve it in your browser), enrols your MCP server's
# tools if $env:BATIYAO_MCP names it, and runs the engine at every logon.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$bin = "batiyao-engine-windows-$arch.exe"
$base = 'https://github.com/batiyao-app/AI-Engine/releases/latest/download'
$dir = Join-Path $env:LOCALAPPDATA 'BatiyaoEngine'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$exe = Join-Path $dir 'batiyao-engine.exe'
Write-Host "Downloading $bin..."
$tmp = "$exe.download"
Invoke-WebRequest "$base/$bin" -OutFile $tmp -UseBasicParsing
$sums = (Invoke-WebRequest "$base/SHA256SUMS" -UseBasicParsing).Content
if ($sums -is [byte[]]) { $sums = [System.Text.Encoding]::UTF8.GetString($sums) }
$line = ($sums -split "`n") | Where-Object { $_ -match " $([regex]::Escape($bin))\s*$" } | Select-Object -First 1
if (-not $line) { throw "No checksum for $bin in the release." }
$want = ($line -split '\s+')[0].ToLower()
$got = (Get-FileHash $tmp -Algorithm SHA256).Hash.ToLower()
if ($got -ne $want) { Remove-Item $tmp; throw 'Checksum does not match; not installing.' }
# Only builds Batiyao signed (every build whose release signature verified).
$signed = (Invoke-WebRequest 'https://api.batiyao.com/api/v1/engine/releases' -UseBasicParsing).Content
if (-not $signed.Contains('"' + $bin + '":"' + $got + '"')) { Remove-Item $tmp; throw "This build isn't one Batiyao signed; not installing (a new release may not be signed yet: try again later)." }
# A running engine holds its .exe open: stop it before replacing it.
if (Get-ScheduledTask -TaskName 'Batiyao AI Engine' -ErrorAction SilentlyContinue) { Stop-ScheduledTask -TaskName 'Batiyao AI Engine' }
Get-Process batiyao-engine -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Seconds 1
Move-Item -Force $tmp $exe
$env:BATIYAO_ENGINE_HOME = Join-Path $env:APPDATA 'batiyao-engine'
# batiyao-engine works right away: in this window, and (User PATH, added
# once) in every new one.
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not (($userPath -split ';') -contains $dir)) {
  [Environment]::SetEnvironmentVariable('Path', ((@($userPath, $dir) | Where-Object { $_ }) -join ';'), 'User')
}
if (-not (($env:Path -split ';') -contains $dir)) { $env:Path = "$env:Path;$dir" }
& $exe version
& $exe enrol
if ($LASTEXITCODE -ne 0) { throw 'Enrolment did not finish.' }
if ($env:BATIYAO_MCP) { & $exe add $env:BATIYAO_MCP }
# The background task, always: the engine waits for an identity and tools,
# and starts taking calls once they're there.
$action = New-ScheduledTaskAction -Execute $exe -Argument 'run'
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName 'Batiyao AI Engine' -Action $action -Trigger $trigger -Settings $settings -Force | Out-Null
[Environment]::SetEnvironmentVariable('BATIYAO_ENGINE_HOME', $env:BATIYAO_ENGINE_HOME, 'User')
Start-ScheduledTask -TaskName 'Batiyao AI Engine'
Write-Host 'Running in the background (Task Scheduler: Batiyao AI Engine).'
Write-Host ''
Write-Host 'Next, connect your ChatGPT plan. First turn on device code sign-in at'
Write-Host 'https://chatgpt.com/#settings/Security, then run:'
Write-Host '  batiyao-engine add chatgpt --account codex --device-code'
Write-Host "See what's enrolled with: batiyao-engine list"
