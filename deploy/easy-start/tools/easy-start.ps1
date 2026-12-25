[CmdletBinding()]
param(
    [Parameter(Mandatory)] [ValidateSet('Host', 'Player', 'Stop', 'Firewall')] [string] $Role,
    # The remaining parameters answer the questions in advance.
    [string] $Address = '',
    [string] $ServerProgram = '',
    [switch] $NoClient,
    [switch] $NoFirewall,
    [switch] $Yes
)

$ErrorActionPreference = 'Stop'
try { [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false) } catch { }

$packageUrl = 'https://github.com/kuuhaku1314/qqtang/releases/download/v1.3.4/QQTang-Local.zip'
$packageSize = 288298460
$packageHash = 'FD9D80320605BEBBE6C5D42FA182DFBE74486405FA3718093513B10969FABEC7'
$manifestHash = 'BCCFA25E8799F2CC0F0E9B31806A288B4400B71534B5330D32153B61718E6B32'
$gmUrl = 'http://127.0.0.1:18100/gm/'
$kit = Split-Path -Parent $PSScriptRoot
$fixedServer = Join-Path $PSScriptRoot 'qqt-server-local.exe'
# The full package already contains the game with the fixed server installed.
$fullPackage = Test-Path -LiteralPath (Join-Path $PSScriptRoot 'full-package.txt')

function Write-Step([string] $Text) { Write-Host ''; Write-Host "== $Text" -ForegroundColor Cyan }
function Write-Notice([string] $Text) { Write-Host $Text -ForegroundColor Yellow }

function Confirm-Choice([string] $Question, [bool] $Default = $true) {
    if ($Yes) { return $Default }
    $hint = if ($Default) { '直接回车 = 是，输入 n = 否' } else { '直接回车 = 否，输入 y = 是' }
    $answer = (Read-Host "$Question（$hint）").Trim()
    if (-not $answer) { return $Default }
    return $answer -match '^(y|yes|是)$'
}

function Get-Sha256([string] $Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash }

# ---- game folder -----------------------------------------------------------

function Test-GameFolder([string] $Path) {
    foreach ($file in 'release-manifest.json', 'runtime\bin\qqt-launcher-core.exe', 'runtime\client-patched\Client.exe') {
        if (-not (Test-Path -LiteralPath (Join-Path $Path $file) -PathType Leaf)) { return $false }
    }
    return (Get-Sha256 (Join-Path $Path 'release-manifest.json')) -eq $manifestHash
}

function Find-GameFolder {
    if ($fullPackage) { return $kit }
    $parent = Split-Path -Parent $kit
    $candidates = @($kit, (Join-Path $kit 'QQTang-Local'))
    if ($parent) { $candidates += @($parent, (Join-Path $parent 'QQTang-Local')) }
    foreach ($candidate in $candidates) { if (Test-GameFolder $candidate) { return $candidate } }
    return $null
}

function Find-Package {
    $folders = @($kit, (Split-Path -Parent $kit), (Join-Path $env:USERPROFILE 'Downloads')) | Where-Object { $_ }
    foreach ($folder in $folders) {
        $file = Get-Item -LiteralPath (Join-Path $folder 'QQTang-Local.zip') -ErrorAction SilentlyContinue
        if ($file -and $file.Length -eq $packageSize) {
            Write-Host "找到已下载的游戏包，正在检查：$($file.FullName)"
            if ((Get-Sha256 $file.FullName) -eq $packageHash) { return $file.FullName }
            Write-Notice '这个文件不完整或被改动过，不使用。'
        }
    }
    return $null
}

function Get-Package {
    $partial = Join-Path $kit 'QQTang-Local.zip.part'
    $curl = Join-Path $env:SystemRoot 'System32\curl.exe'
    if (-not (Test-Path -LiteralPath $curl)) { throw "这台电脑缺少系统下载工具（需要 Windows 10 或更新版本）。请用浏览器下载：`n$packageUrl`n放到本文件夹后重新运行。" }
    Write-Host "正在从原作者的发布页下载游戏包（约 275 MB）。中断后重新运行会接着下载。"
    $arguments = @('--location', '--fail', '--progress-bar', '--connect-timeout', '20', '--speed-limit', '1024', '--speed-time', '30', '--continue-at', '-', '--output', $partial)
    # curl ignores the proxy configured in Windows settings.
    $target = [Uri] $packageUrl
    $proxy = [Net.WebRequest]::GetSystemWebProxy().GetProxy($target)
    if ($proxy -and $proxy.Host -ne $target.Host) { $arguments += @('--proxy', $proxy.AbsoluteUri) }
    for ($attempt = 1; $attempt -le 5; $attempt++) {
        $current = Get-Item -LiteralPath $partial -ErrorAction SilentlyContinue
        if ($current -and $current.Length -ge $packageSize) { break }
        if ($attempt -gt 1) { Write-Notice "下载中断，第 $attempt 次尝试……"; Start-Sleep -Seconds 3 }
        & $curl @arguments $packageUrl
    }
    $current = Get-Item -LiteralPath $partial -ErrorAction SilentlyContinue
    if (-not $current -or $current.Length -lt $packageSize) {
        throw "下载没有完成。可以重新运行继续下载，或用浏览器下载：`n$packageUrl`n把 QQTang-Local.zip 放到本文件夹后重新运行。"
    }
    Write-Host '正在检查下载的文件……'
    if ((Get-Sha256 $partial) -ne $packageHash) {
        Remove-Item -LiteralPath $partial -Force
        throw '下载的文件校验不通过，已删除。请重新运行。'
    }
    return $partial
}

# The 2000s client opens its files through the system's ANSI code page. A folder
# name with other characters makes it fail with an unhelpful error window.
function Assert-UsablePath([string] $Path) {
    $ansi = [Text.Encoding]::Default
    if ($ansi.CodePage -ne 65001 -and $ansi.GetString($ansi.GetBytes($Path)) -ceq $Path) { return }
    if ($Path -match '^[\x20-\x7E]+$') { return }
    throw "游戏在这个文件夹里打不开，因为路径里有这台电脑的游戏不支持的字：`n$Path`n请把整个文件夹移到只有英文和数字的位置，例如 D:\QQTang，再重新运行。"
}

function Install-Game {
    if ($fullPackage) {
        foreach ($file in 'runtime\bin\qqt-server-local.exe', 'runtime\bin\qqt-launcher-core.exe', 'runtime\client-patched\Client.exe') {
            if (-not (Test-Path -LiteralPath (Join-Path $kit $file) -PathType Leaf)) { throw "游戏文件不完整，缺少：$file`n请重新解压整个压缩包。如果又消失了，请查看安全软件的提示。" }
        }
    }
    $game = Find-GameFolder
    if ($game) { Assert-UsablePath $game; return $game }
    Assert-UsablePath $kit
    $target = Join-Path $kit 'QQTang-Local'
    if (Test-Path -LiteralPath $target) {
        throw "这里已有一个 QQTang-Local 文件夹，但它不是完整的 v1.3.4：`n$target`n请把它改名或移走后重新运行（里面的存档在 runtime\data）。"
    }
    Write-Step '第一次使用：准备游戏文件'
    $free = (New-Object IO.DriveInfo ([IO.Path]::GetPathRoot($kit))).AvailableFreeSpace
    if ($free -lt 2GB) { throw '磁盘剩余空间不足 2 GB，请换一个位置再解压运行。' }
    $package = Find-Package
    $downloaded = -not $package
    if ($downloaded) { $package = Get-Package }
    Write-Host '正在解压，需要一两分钟……'
    $partial = Join-Path $kit 'QQTang-Local.unpacking'
    if (Test-Path -LiteralPath $partial) { Remove-Item -LiteralPath $partial -Recurse -Force }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($package, $partial)
    Move-Item -LiteralPath (Join-Path $partial 'QQTang-Local') -Destination $target
    Remove-Item -LiteralPath $partial -Recurse -Force
    if (-not (Test-GameFolder $target)) { throw "解压后的游戏文件不完整：$target`n可能被安全软件拦截，请查看它的提示。" }
    if ($downloaded) { Remove-Item -LiteralPath $package -Force }
    Write-Host "游戏已准备好：$target" -ForegroundColor Green
    return $target
}

# ---- launcher --------------------------------------------------------------

function Invoke-Launcher([string] $Game, [string[]] $Arguments) {
    $core = Join-Path $Game 'runtime\bin\qqt-launcher-core.exe'
    $output = (& $core -root $Game @Arguments) -join "`n"
    try { $result = $output | ConvertFrom-Json } catch { throw "启动器没有返回结果：$output" }
    if (-not $result.ok) { throw $result.message }
    return $result
}

# Installs the fixed server once, keeping the original program and the saves.
function Update-Server([string] $Game) {
    if ($fullPackage) { return }
    $server = Join-Path $Game 'runtime\bin\qqt-server-local.exe'
    if ((Test-Path -LiteralPath $server) -and (Get-Sha256 $server) -eq (Get-Sha256 $fixedServer)) { return }
    Write-Step '更换为修复卡顿的服务端'
    if ((Invoke-Launcher $Game @('-action', 'status')).status.server_running) {
        if (-not (Confirm-Choice '旧服务端正在运行，更换时会断开所有人。现在更换吗？')) { throw '已取消。大家都退出后再运行即可。' }
        [void] (Invoke-Launcher $Game @('-action', 'stop-server'))
    }
    $data = Join-Path $Game 'runtime\data'
    if (Test-Path -LiteralPath (Join-Path $data 'qqtang.sqlite')) {
        $backup = Join-Path $Game ('runtime\data-backup-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
        Copy-Item -LiteralPath $data -Destination $backup -Recurse
        Write-Host "存档已备份到：$backup"
    }
    $original = Join-Path $Game 'runtime\bin\qqt-server-local.old.exe'
    if ((Test-Path -LiteralPath $server) -and -not (Test-Path -LiteralPath $original)) { Copy-Item -LiteralPath $server -Destination $original }
    Copy-Item -LiteralPath $fixedServer -Destination $server -Force
    if ((Get-Sha256 $server) -ne (Get-Sha256 $fixedServer)) { throw "服务端没有更换成功：$server`n可能被安全软件拦截，请查看它的提示。" }
    Write-Host '已更换。原来的程序保留为 qqt-server-local.old.exe。' -ForegroundColor Green
}

function Start-Game([string] $Game, [string] $Target) {
    Write-Host "正在启动游戏，连接 $Target ……"
    [void] (Invoke-Launcher $Game @('-action', 'start-client', '-server-ip', $Target))
    Write-Host '游戏已启动，请在游戏窗口里登录。' -ForegroundColor Green
}

# ---- host ------------------------------------------------------------------

function Get-AddressMode([string] $Value) {
    $ip = $null
    if (-not [Net.IPAddress]::TryParse($Value, [ref] $ip)) { return 'remote-host' }
    $bytes = $ip.GetAddressBytes()
    if ($bytes[0] -eq 127) { return 'local' }
    if ($bytes[0] -eq 10 -or ($bytes[0] -eq 172 -and $bytes[1] -ge 16 -and $bytes[1] -le 31) -or ($bytes[0] -eq 192 -and $bytes[1] -eq 168)) { return 'lan-host' }
    return 'remote-host'
}

function Test-Address([string] $Value) {
    if ($Value -match '^\d{1,3}(\.\d{1,3}){3}$') { $ip = $null; return [Net.IPAddress]::TryParse($Value, [ref] $ip) }
    return $Value -match '^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$' -and $Value -match '[A-Za-z]'
}

function Select-HostAddress([string] $Game) {
    if ($Address) { return $Address }
    $adapters = @(Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.IPAddress -notmatch '^(127\.|169\.254\.)' -and $_.AddressState -eq 'Preferred' } |
        Sort-Object InterfaceMetric)
    $saved = $null
    try { $saved = Get-Content -Raw -LiteralPath (Join-Path $Game 'configs\network.json') | ConvertFrom-Json } catch { }
    $previous = if ($saved -and $saved.mode -ne 'local') { [string] $saved.server_ip } else { '' }
    # A saved private address is useless once the adapter has another one.
    if ($previous -and (Get-AddressMode $previous) -eq 'lan-host' -and $adapters.IPAddress -notcontains $previous) { $previous = '' }

    Write-Step '朋友通过哪个地址连接你？'
    if ($previous) { Write-Host "  直接回车 = 和上次一样：$previous" -ForegroundColor Green }
    for ($index = 0; $index -lt $adapters.Count; $index++) {
        Write-Host ('  {0} = {1}　（{2}）' -f ($index + 1), $adapters[$index].IPAddress, $adapters[$index].InterfaceAlias)
    }
    Write-Host '  0 = 只在这台电脑上玩'
    Write-Host '  或直接输入你的公网 IP / 域名（需要在路由器上转发端口）'
    Write-Host ''
    Write-Host '同一个 Wi-Fi 或网线：选名称像“以太网”“WLAN”的。'
    Write-Host '用虚拟局域网工具：选名称里带那个工具名字的。'
    while ($true) {
        $answer = (Read-Host '请输入').Trim()
        if (-not $answer -and $previous) { return $previous }
        if ($answer -eq '0') { return '127.0.0.1' }
        if ($answer -match '^\d{1,2}$' -and [int] $answer -ge 1 -and [int] $answer -le $adapters.Count) { return $adapters[[int] $answer - 1].IPAddress }
        if (Test-Address $answer) { return $answer }
        Write-Notice '没看懂，请输入上面的序号，或完整的 IP / 域名。'
    }
}

function Get-FirewallRules([string] $Program) {
    @(Get-NetFirewallApplicationFilter -Program $Program -ErrorAction SilentlyContinue | Get-NetFirewallRule |
        Where-Object { $_.Direction -eq 'Inbound' -and $_.Enabled -eq 'True' })
}

# Runs elevated. It touches only rules for this one server program.
function Set-Firewall([string] $Program) {
    Get-FirewallRules $Program | Where-Object { $_.Action -eq 'Block' } | Disable-NetFirewallRule
    $common = @{ Direction = 'Inbound'; Action = 'Allow'; Profile = 'Any'; Program = $Program }
    [void] (New-NetFirewallRule @common -DisplayName 'QQTang server (TCP)' -Protocol TCP -LocalPort 17000, 18000, 18001, 18080, 18443)
    [void] (New-NetFirewallRule @common -DisplayName 'QQTang server (UDP)' -Protocol UDP -LocalPort 18000)
}

function Test-Firewall([string] $Program) {
    $rules = Get-FirewallRules $Program
    return @($rules | Where-Object { $_.Action -eq 'Allow' }).Count -ge 2 -and @($rules | Where-Object { $_.Action -eq 'Block' }).Count -eq 0
}

function Request-Firewall([string] $Program) {
    if ($NoFirewall -or (Test-Firewall $Program)) { return }
    Write-Step 'Windows 防火墙'
    Write-Host '需要允许朋友连接这个服务端，否则他们进不来。'
    Write-Host '只会放行这一个程序的游戏端口，不会关闭防火墙。Windows 会弹窗请你确认。'
    if (-not (Confirm-Choice '现在放行吗？')) { Write-Notice '已跳过。朋友连不上时，重新运行并选择放行。'; return }
    try {
        $arguments = '-NoProfile -ExecutionPolicy Bypass -File "{0}" -Role Firewall -ServerProgram "{1}"' -f $PSCommandPath, $Program
        Start-Process powershell.exe -ArgumentList $arguments -Verb RunAs -WindowStyle Hidden -Wait
    }
    catch { }
    if (Test-Firewall $Program) { Write-Host '已放行。' -ForegroundColor Green }
    else { Write-Notice '没有放行成功。朋友连不上时，请重新运行并在弹窗里选“是”。' }
}

function Add-FriendAccounts {
    if ($Yes) { return }
    $accounts = $null
    try { $accounts = (Invoke-RestMethod -Uri ($gmUrl + 'api/accounts') -TimeoutSec 5).accounts }
    catch { Write-Notice "账号请在管理页面里添加：$gmUrl"; return }
    Write-Step '游戏账号'
    Write-Host '每个人要用不同的账号。现有账号：'
    foreach ($account in $accounts) { Write-Host "  $($account.uin)　$($account.nickname)" }
    Write-Host '自带的 1000001 和 1000002，初始密码是 123456。'
    while (Confirm-Choice '要新建一个账号吗？' $false) {
        $nickname = (Read-Host '昵称').Trim()
        $password = (Read-Host '密码（6 到 16 位字母或数字，不要用 QQ 密码）').Trim()
        $number = [uint32] ((@($accounts.uin) + 1000002 | Measure-Object -Maximum).Maximum + 1)
        $body = [Text.Encoding]::UTF8.GetBytes((@{ uin = $number; nickname = $nickname; gender = 0; password = $password } | ConvertTo-Json))
        try {
            [void] (Invoke-RestMethod -Method Post -Uri ($gmUrl + 'api/accounts') -ContentType 'application/json; charset=utf-8' -Body $body -TimeoutSec 10)
            Write-Host "已建好，账号：$number" -ForegroundColor Green
            $accounts = (Invoke-RestMethod -Uri ($gmUrl + 'api/accounts') -TimeoutSec 5).accounts
        }
        catch { Write-Notice '没有建成。昵称不能为空或太长，密码要 6 到 16 位字母或数字。' }
    }
}

function Start-Hosting {
    $game = Install-Game
    Update-Server $game
    $status = (Invoke-Launcher $game @('-action', 'status')).status
    if ($status.server_running -and -not $Address -and (Confirm-Choice "服务端已在运行（地址 $($status.settings.server_ip)）。继续用它吗？")) {
        $target = [string] $status.settings.server_ip
    }
    else {
        $target = Select-HostAddress $game
        $mode = Get-AddressMode $target
        if ($status.server_running) { [void] (Invoke-Launcher $game @('-action', 'stop-server')) }
        if ($mode -ne 'local') { Request-Firewall (Join-Path $game 'runtime\bin\qqt-server-local.exe') }
        Write-Step '启动服务端'
        [void] (Invoke-Launcher $game @('-action', 'start-server', '-mode', $mode, '-server-ip', $target))
        Write-Host '服务端已启动。' -ForegroundColor Green
    }
    Add-FriendAccounts
    if ((Get-AddressMode $target) -ne 'local') {
        Write-Step '把下面这行发给朋友'
        Write-Host "  服务器地址：$target" -ForegroundColor Green
        Write-Host '  朋友双击“2-玩家启动”，输入这个地址就能进。'
    }
    if ((Get-AddressMode $target) -eq 'remote-host') {
        Write-Notice '如果这是公网地址：路由器要转发 TCP 17000、18000、18001、18080、18443 和 UDP 18000。'
        Write-Notice "并请在管理页面改掉自带账号的初始密码：$gmUrl"
    }
    Write-Host ''
    if (-not $NoClient -and (Confirm-Choice '现在启动你自己的游戏吗？')) {
        try { Start-Game $game $target }
        catch {
            Write-Notice $_.Exception.Message
            if ((Get-AddressMode $target) -eq 'remote-host') { Write-Notice '有些路由器不允许从家里访问自己的公网地址。朋友能进而你进不去时，改用虚拟局域网工具。' }
            throw '服务端仍在运行，但你自己的游戏没有启动成功。'
        }
    }
    Write-Host ''
    Write-Host '关掉这个窗口不会停止服务端。不玩了请双击“3-停止服务端”。'
}

# ---- player ----------------------------------------------------------------

function Start-Playing {
    $game = Install-Game
    $target = $Address
    if (-not $target) {
        $previous = ''
        try { $previous = [string] (Get-Content -Raw -LiteralPath (Join-Path $game 'configs\network.json') | ConvertFrom-Json).client_server_ip } catch { }
        if ($previous -eq '127.0.0.1') { $previous = '' }
        Write-Step '输入房主发给你的服务器地址'
        if ($previous) { Write-Host "  直接回车 = 和上次一样：$previous" -ForegroundColor Green }
        while (-not $target) {
            $answer = (Read-Host '服务器地址').Trim()
            if (-not $answer) { $answer = $previous }
            if (Test-Address $answer) { $target = $answer } else { Write-Notice '地址不对，应该像 192.168.1.10 或 play.example.com。' }
        }
    }
    Start-Game $game $target
}

function Stop-Hosting {
    $game = Find-GameFolder
    if (-not $game) { throw '没有找到游戏文件夹，这里还没有启动过服务端。' }
    [void] (Invoke-Launcher $game @('-action', 'stop-server'))
    Write-Host '服务端已停止，存档已保存。' -ForegroundColor Green
}

try {
    switch ($Role) {
        'Host' { Start-Hosting }
        'Player' { Start-Playing }
        'Stop' { Stop-Hosting }
        'Firewall' { Set-Firewall $ServerProgram }
    }
    exit 0
}
catch {
    Write-Host ''
    Write-Host "没有成功：$($_.Exception.Message)" -ForegroundColor Red
    exit 1
}
