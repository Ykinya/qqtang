# Unpacks the full package like a player would and starts everything in it.
param([Parameter(Mandatory)] [string] $Zip, [Parameter(Mandatory)] [string] $Server)
$ErrorActionPreference = 'Stop'
$env:QQTANG_NO_PAUSE = '1'
$root = Join-Path $env:RUNNER_TEMP 'player'
[IO.Compression.ZipFile]::ExtractToDirectory((Resolve-Path $Zip), $root)
$game = Join-Path $root 'QQTang-Full'
$installed = Join-Path $game 'runtime\bin\qqt-server-local.exe'
$core = Join-Path $game 'runtime\bin\qqt-launcher-core.exe'
$address = (Get-NetIPAddress -AddressFamily IPv4 | Where-Object { $_.IPAddress -notmatch '^(127\.|169\.254\.)' -and $_.AddressState -eq 'Preferred' } | Sort-Object InterfaceMetric | Select-Object -First 1).IPAddress
function Assert([bool] $Condition, [string] $Message) { if (-not $Condition) { throw "FAILED: $Message" }; "ok: $Message" }
function Run([string] $Name, [string[]] $Arguments) {
    Write-Host "----- $Name $Arguments"
    $script:text = (& cmd.exe /d /c (Join-Path $game "$Name.cmd") @Arguments 2>&1 | Out-String)
    $script:code = $LASTEXITCODE
    Write-Host $script:text
}
Assert ((Get-FileHash $installed).Hash -eq (Get-FileHash $Server).Hash) 'the package contains the fixed server'
Assert (@(Get-ChildItem $game -Recurse -Filter '*.sqlite*').Count -eq 0) 'the package contains no saves'

# Host: starts the server and then, without -NoClient, the host's own game.
Run '1-房主启动' @('-Address', $address, '-Yes')
Assert ($code -eq 0 -and $text -notmatch '下载') 'the host starts without downloading'
$process = Get-Process qqt-server-local
Assert ($process.Path -eq $installed) 'the running server is the fixed one'
$ports = (Get-NetTCPConnection -OwningProcess $process.Id -State Listen).LocalPort
Assert (@(17000, 18000, 18001, 18080, 18443 | Where-Object { $ports -notcontains $_ }).Count -eq 0) 'all TCP ports are listening'
Assert ((Get-NetUDPEndpoint -OwningProcess $process.Id).LocalPort -contains 18000) 'UDP 18000 is listening'
Assert (@(Get-Process Client).Count -eq 1) 'the host game is running'
Run '2-玩家启动' @('-Address', $address)
Assert ($code -eq 0 -and @(Get-Process Client).Count -eq 2) 'a player game is running'
Assert (@(Get-Process qqt-login-immediate).Count -eq 2) 'both games wait for a login'
& $core -root $game -action stop-clients | Out-Null
Run '3-停止服务端' @()
Assert ($code -eq 0 -and -not (Get-Process qqt-server-local -ErrorAction SilentlyContinue)) 'stop ends the server'
Assert (@(Get-ChildItem "$game\runtime\data" -Filter '*.sqlite').Count -eq 1) 'saves are written inside the package'

# QQTang-Launcher.exe drives this controller, so its buttons use the same server.
$result = & $core -root $game -action start-server | ConvertFrom-Json
Assert ($result.ok -and (Get-Process qqt-server-local).Path -eq $installed) 'the original launcher starts the fixed server'
& $core -root $game -action stop-server | Out-Null

Remove-Item $installed
Run '1-房主启动' @('-Address', $address, '-Yes')
Assert ($code -eq 1 -and $text -match '不完整') 'a missing file is explained'
Get-NetFirewallRule -DisplayName 'QQTang server (*' | Remove-NetFirewallRule
exit 0
