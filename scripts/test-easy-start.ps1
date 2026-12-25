# Runs the easy-start kit the way a host and a player do. CI only: it installs
# firewall rules and stops the server it started.
param([Parameter(Mandatory)] [string] $Zip)
$ErrorActionPreference = 'Stop'
$env:QQTANG_NO_PAUSE = '1'
# The runner's code page is 1252: a space and "é" must work, Chinese cannot.
$root = Join-Path $env:RUNNER_TEMP ('Jeu ' + [char] 0xE9)
Expand-Archive -LiteralPath $Zip -DestinationPath $root
$kit = Join-Path $root 'QQTang-Easy-Start'
$game = Join-Path $kit 'QQTang-Local'
$server = Join-Path $game 'runtime\bin\qqt-server-local.exe'
$address = (Get-NetIPAddress -AddressFamily IPv4 | Where-Object { $_.IPAddress -notmatch '^(127\.|169\.254\.)' -and $_.AddressState -eq 'Preferred' } | Sort-Object InterfaceMetric | Select-Object -First 1).IPAddress
function Assert([bool] $Condition, [string] $Message) { if (-not $Condition) { throw "FAILED: $Message" }; "ok: $Message" }
function Hash([string] $Path) { (Get-FileHash -LiteralPath $Path).Hash }
function Run([string] $Name, [string[]] $Arguments) {
    Write-Host "----- $Name $Arguments"
    $script:text = (& cmd.exe /d /c (Join-Path $kit "$Name.cmd") @Arguments 2>&1 | Out-String)
    $script:code = $LASTEXITCODE
    Write-Host $script:text
}

$goodKit = $kit
$kit = Join-Path $env:RUNNER_TEMP '一键联机\QQTang-Easy-Start'
Expand-Archive -LiteralPath $Zip -DestinationPath (Split-Path $kit)
Run '2-玩家启动' @('-Address', $address)
Assert ($code -eq 1 -and $text -match 'D:\\QQTang' -and -not (Test-Path "$kit\QQTang-Local*")) 'an unusable folder is explained before downloading'
$kit = $goodKit

Run '1-房主启动' @('-Address', $address, '-NoClient', '-Yes')
Assert ($code -eq 0) 'host start succeeds from an empty folder'
Assert ((Hash $server) -eq (Hash "$kit\tools\qqt-server-local.exe")) 'fixed server is installed'
Assert (Test-Path "$game\runtime\bin\qqt-server-local.old.exe") 'original server is kept'
$process = Get-Process qqt-server-local
$ports = (Get-NetTCPConnection -OwningProcess $process.Id -State Listen).LocalPort
foreach ($port in 17000, 18000, 18001, 18080, 18443) { Assert ($ports -contains $port) "TCP $port is listening" }
Assert ((Get-NetUDPEndpoint -OwningProcess $process.Id).LocalPort -contains 18000) 'UDP 18000 is listening'
$rules = @(Get-NetFirewallApplicationFilter -Program $server | Get-NetFirewallRule | Where-Object { $_.Action -eq 'Allow' -and $_.Enabled -eq 'True' })
Assert ($rules.Count -eq 2) 'firewall allows the server once per protocol'
$accounts = (Invoke-RestMethod http://127.0.0.1:18100/gm/api/accounts).accounts
Assert ($accounts.uin -contains 1000001 -and $accounts.uin -contains 1000002) 'account list has the fields the script uses'

# A second start must keep the running server, rules and saves.
Run '1-房主启动' @('-NoClient', '-Yes')
Assert ($code -eq 0 -and (Get-Process qqt-server-local).Id -eq $process.Id) 'second start keeps the server running'

# Answer the questions through the keyboard path: new account, no client.
$answers = "y`ny`n测试玩家`nabc123`nn`nn`n"
$OutputEncoding = [Text.UTF8Encoding]::new($false)
$text = ($answers | & cmd.exe /d /c (Join-Path $kit '1-房主启动.cmd') | Out-String); Write-Host $text
$accounts = (Invoke-RestMethod http://127.0.0.1:18100/gm/api/accounts).accounts
Assert ([bool] ($accounts | Where-Object { $_.uin -eq 1000003 -and $_.nickname -eq '测试玩家' })) 'a friend account is created interactively'

Run '2-玩家启动' @('-Address', '127.0.0.2.example.invalid')
Assert ($code -eq 1 -and $text -match '没有成功') 'an unreachable host gives an error'

Run '2-玩家启动' @('-Address', $address)
Assert ($code -eq 0 -and (Get-Process Client, qqt-login-immediate).Count -eq 2) 'the real client starts and waits for a login'
& "$game\runtime\bin\qqt-launcher-core.exe" -root $game -action stop-clients | Out-Null

Run '3-停止服务端' @()
Assert ($code -eq 0 -and -not (Get-Process qqt-server-local -ErrorAction SilentlyContinue)) 'stop ends the server'

# Upgrade of an existing v1.3.4 installation with saves.
Copy-Item "$game\runtime\bin\qqt-server-local.old.exe" $server -Force
Run '1-房主启动' @('-Address', $address, '-NoClient', '-Yes')
Assert ($code -eq 0 -and (Hash $server) -eq (Hash "$kit\tools\qqt-server-local.exe")) 'an original server is replaced'
Assert (Test-Path "$game\runtime\data-backup-*\qqtang.sqlite") 'saves are backed up first'
$accounts = (Invoke-RestMethod http://127.0.0.1:18100/gm/api/accounts).accounts
Assert ($accounts.uin -contains 1000003) 'saves survive the upgrade'
Run '3-停止服务端' @()
Get-NetFirewallRule -DisplayName 'QQTang server (*' | Remove-NetFirewallRule
exit 0
