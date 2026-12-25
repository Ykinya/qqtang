# Merges the easy-start scripts and the fixed server into the unpacked v1.3.4
# package. Every other file stays byte-identical to upstream.
param(
    [Parameter(Mandatory)] [string] $Server,
    [Parameter(Mandatory)] [string] $Output,
    [string] $Work = (Join-Path $env:RUNNER_TEMP 'full')
)
$ErrorActionPreference = 'Stop'
$repository = Split-Path -Parent $PSScriptRoot
$url = 'https://github.com/kuuhaku1314/qqtang/releases/download/v1.3.4/QQTang-Local.zip'
$hash = 'FD9D80320605BEBBE6C5D42FA182DFBE74486405FA3718093513B10969FABEC7'
New-Item -ItemType Directory $Work | Out-Null
$zip = Join-Path $Work 'upstream.zip'
curl.exe -sSfL --retry 3 -o $zip $url
if ($LASTEXITCODE -or (Get-FileHash $zip).Hash -ne $hash) { throw 'upstream package is missing or changed' }
[IO.Compression.ZipFile]::ExtractToDirectory($zip, $Work)
$package = Join-Path $Work 'QQTang-Full'
Move-Item (Join-Path $Work 'QQTang-Local') $package

# The Linux servers do not have the fixes, so they must not be in a fixed package.
Remove-Item -Recurse "$package/start-server-linux-*.sh", "$package/runtime/bin/qqt-server-linux-*", "$package/runtime/onnxruntime/linux-*", "$package/configs/server-directory-local-ui-linux-*.json"
Copy-Item $Server "$package/runtime/bin/qqt-server-local.exe" -Force
Copy-Item "$repository/deploy/easy-start/*.cmd" $package
Copy-Item "$repository/deploy/easy-start/tools" $package -Recurse
Set-Content "$package/tools/full-package.txt" 'QQTang v1.3.4 full package' -Encoding ascii
$guide = Get-Content -Raw -Encoding utf8 "$repository/deploy/easy-start/完整包使用说明.md"
[IO.File]::WriteAllText("$package/使用说明.txt", ($guide -replace "\r?\n", "`r`n"), [Text.UTF8Encoding]::new($true))

$manifestPath = "$package/release-manifest.json"
$upstream = @{}
foreach ($file in (Get-Content -Raw -Encoding utf8 $manifestPath | ConvertFrom-Json).files) { $upstream[$file.path] = $file.sha256 }
Remove-Item $manifestPath
$files = foreach ($file in Get-ChildItem $package -Recurse -File -Force | Sort-Object FullName) {
    [ordered]@{ path = $file.FullName.Substring((Get-Item $package).FullName.Length + 1).Replace('\', '/'); size = $file.Length; sha256 = (Get-FileHash -LiteralPath $file.FullName).Hash.ToLowerInvariant() }
}
$changed = @($files | Where-Object { $upstream[$_.path] -ne $_.sha256 } | ForEach-Object { $_.path })
$present = @{}; foreach ($file in $files) { $present[$file.path] = $true }
$removed = @($upstream.Keys | Where-Object { -not $present[$_] })
"changed or added: $($changed.Count)"; $changed
"removed: $($removed.Count)"; $removed
$expected = 'runtime/bin/qqt-server-local.exe', '1-房主启动.cmd', '2-玩家启动.cmd', '3-停止服务端.cmd', '4-联机检查.cmd', '使用说明.txt', 'tools/easy-start.ps1', 'tools/full-package.txt'
if (Compare-Object $expected $changed) { throw 'the package differs from upstream in unexpected files' }
if ($removed | Where-Object { $_ -notmatch 'linux' }) { throw 'upstream files are missing' }
$manifest = [ordered]@{ schema_version = 1; generated_utc = [DateTime]::UtcNow.ToString('o'); package_name = 'QQTang-Full'; files = @($files) }
[IO.File]::WriteAllText($manifestPath, ($manifest | ConvertTo-Json -Depth 5))
if (Test-Path $Output) { Remove-Item $Output }
[IO.Compression.ZipFile]::CreateFromDirectory($package, [IO.Path]::GetFullPath($Output, $PWD.Path), 'Optimal', $true)
Get-Item $Output | Select-Object Name, Length
"SHA256 $((Get-FileHash $Output).Hash.ToLowerInvariant())"
