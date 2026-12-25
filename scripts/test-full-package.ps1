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

# Public mode: the host's own game must stay on this computer. 203.0.113.0/24 is
# a documentation range, so anything sent to the public address would fail.
Run '1-房主启动' @('-Address', '203.0.113.9', '-Yes')
Assert ($code -eq 0 -and @(Get-Process Client).Count -eq 1) 'the host game starts without reaching the public address'
$udp = @(Get-NetUDPEndpoint -LocalPort 18000 | ForEach-Object LocalAddress)
"UDP 18000 is bound to: $($udp -join ', ')"
Assert ($udp -contains '127.0.0.2' -and ($udp -contains '::' -or $udp -contains '0.0.0.0')) 'the host has its own UDP address'
Run '4-联机检查' @()
Assert ($code -eq 0 -and $text -match '还没有人登录过') 'the check works before anybody logged in'
& $core -root $game -action stop-clients | Out-Null
Run '2-玩家启动' @('-Address', $address, '-Yes')
Assert ($code -eq 0 -and $text -match '动作数据正常：延迟约 \d+ 毫秒.*丢包 0%') 'the player sees that UDP works'
& $core -root $game -action stop-clients | Out-Null

# What friends experience when only the TCP ports are forwarded.
New-NetFirewallRule -DisplayName 'QQTang test block' -Direction Inbound -Action Block -Protocol UDP -LocalPort 18000 -Program $installed | Out-Null
New-NetFirewallRule -DisplayName 'QQTang test block out' -Direction Outbound -Action Block -Protocol UDP -RemotePort 18000 | Out-Null
Run '2-玩家启动' @('-Address', $address, '-Yes')
"with UDP blocked: $(if ($text -match '动作数据不通') { 'reported' } else { 'not reported (loopback may bypass the firewall)' })"
Get-NetFirewallRule -DisplayName 'QQTang test block*' | Remove-NetFirewallRule
& $core -root $game -action stop-clients | Out-Null
& $core -root $game -action stop-server | Out-Null
Run '2-玩家启动' @('-Address', $address, '-Yes')
Assert ($text -match '动作数据不通') 'a missing UDP answer is explained'

# The report on a log with one good, one blocked and one split player.
$log = "$game\runtime\logs\server-local.jsonl"
@(
    '{"event":"listener_started","result":"directory-http-local-ui"}', '{"event":"listener_started","result":"p2p-capture-host"}'
    '{"event":"account_auth_message","account_id":"1000001","result":"received","remote_address":"127.0.0.1:1"}'
    '{"event":"legacy_udp_presence","account_id":"1000001","result":"presence_registered","remote_address":"127.0.0.1:2"}'
    '{"event":"udp_uplink_quality","account_id":"1000001","result":"received_900_lost_100"}'
    '{"event":"room_peer_udp_multicast_routed_summary","account_id":"1000001","result":"target_player_2_packets_30_bytes_9"}'
    '{"event":"account_auth_message","account_id":"1000002","result":"received","remote_address":"203.0.113.77:1"}'
    '{"event":"match_udp_status","account_id":"1000002","result":"missing","remote_address":"203.0.113.77:1"}'
    '{"event":"account_auth_message","account_id":"1000003","result":"received","remote_address":"203.0.113.88:1"}'
    '{"event":"legacy_udp_presence","account_id":"1000003","result":"lease_touched_unregistered","remote_address":"198.51.100.4:1"}'
    '{"event":"legacy_udp_presence","account_id":"1000004","result":"presence_registered","remote_address":"192.168.1.1:5"}'
    '{"event":"udp_endpoint_shared","account_id":"1000004","result":"with_1000002","remote_address":"192.168.1.1:5"}'
) | Add-Content $log -Encoding utf8
Run '4-联机检查' @()
Assert ($code -eq 0 -and $text -match '丢包：10%' -and $text -match '没有转发 UDP 18000' -and $text -match '198\.51\.\*\.\*' -and $text -match '和账号 1000002 混在了一起' -and $text -notmatch '113\.77|113\.88|100\.4') 'the report names each problem and hides addresses'

Remove-Item $installed
Run '1-房主启动' @('-Address', $address, '-Yes')
Assert ($code -eq 1 -and $text -match '不完整') 'a missing file is explained'
Get-NetFirewallRule -DisplayName 'QQTang server (*' | Remove-NetFirewallRule
exit 0
