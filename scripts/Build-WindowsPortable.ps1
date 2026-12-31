# Local distribution only. The application update feed continues to use the MSI.
param(
    [Parameter(Mandatory)][string]$BinaryDirectory,
    [Parameter(Mandatory)][ValidatePattern('^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$')]
    [string]$Version,
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '../out/release')
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem
$source = (Resolve-Path -LiteralPath $BinaryDirectory).Path
$versionInfo = [Diagnostics.FileVersionInfo]::GetVersionInfo((Join-Path $source 'Remote.exe'))
if ($versionInfo.ProductName -cne 'Remote' -or $versionInfo.ProductVersion -cne $Version -or
    $versionInfo.FileVersion -cne "$Version.0") { throw 'Unexpected desktop executable version.' }

# Never copy a profile, credentials, test programs, or other files from the directory.
$names = @('Remote.exe', 'remote-lan-host.exe', 'remote-nvenc-probe.exe',
    'remote-audio-capture.exe', 'libopus-COPYING.txt', 'Microsoft.Web.WebView2.Core.dll',
    'Microsoft.Web.WebView2.Wpf.dll', 'WebView2Loader.dll', 'WebView2-LICENSE.txt')
$hashes = [ordered]@{}
foreach ($name in $names) {
    $file = Get-Item -LiteralPath (Join-Path $source $name)
    if ($file.PSIsContainer -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $file.Length -le 0) {
        throw "Expected a regular package file for $name."
    }
    $hashes[$name] = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
}
$guide = @"
Remote $Version · Windows 10 / 11 x64 免安装运行包

将整个文件夹解压到本机可写的独立目录，再双击 Remote.exe。请保留同目录里的运行库和许可文件。控制另一台电脑需要 Microsoft Edge WebView2 运行时。

当前用户下的免安装版与安装版共用设备身份、授权和设置。之前启用的固定密码或已记住的设备仍可能生效。已有实例时会打开原窗口，请核对版本号。仅在你信任的电脑上使用。

协助时请在「远程协助」页核对对方身份和权限。没有必要时不要启用固定密码、记住设备、文件或剪贴板权限。可随时在受控端断开。

关闭窗口将最小化到系统托盘。使用结束请右键托盘图标，选择「退出 Remote」。删除解压目录不会清除当前用户的配置。程序不会随解压创建自启项。

如需保留免安装方式，退出后将新版本解压到新的空目录。应用内的「下载并安装」使用 Windows 安装包。建议长期使用者选正式 MSI 以获得空闲更新。
"@
$textFiles = [ordered]@{
    '请先阅读.txt' = $guide
    'SHA256SUMS.txt' = (($names | ForEach-Object { "$($hashes[$_])  $_" }) -join "`r`n") + "`r`n"
}
$root = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
$folder = "Remote-$Version-Windows"
$archive = Join-Path $root "$folder-免安装.zip"
if (Test-Path -LiteralPath $archive) { throw 'Refusing to overwrite an existing archive.' }
$scratch = Join-Path $root ('.portable-' + [Guid]::NewGuid().ToString('N') + '.zip')
try {
    $zip = [IO.Compression.ZipFile]::Open($scratch, 'Create', [Text.Encoding]::UTF8)
    try {
        foreach ($name in $names) {
            [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                $zip, (Join-Path $source $name), "$folder/$name", [IO.Compression.CompressionLevel]::Optimal)
        }
        foreach ($name in $textFiles.Keys) {
            $out = $zip.CreateEntry("$folder/$name").Open()
            try {
                $bytes = [Text.Encoding]::UTF8.GetBytes($textFiles[$name])
                $out.Write($bytes, 0, $bytes.Length)
            } finally { $out.Dispose() }
        }
    } finally { $zip.Dispose() }
    $contents = [IO.Compression.ZipFile]::OpenRead($scratch)
    try {
        if ($contents.Entries.Count -ne $names.Count + $textFiles.Count) { throw 'Unexpected portable file count.' }
        foreach ($name in $names) {
            $stream = $contents.GetEntry("$folder/$name").Open()
            try { $digest = (Get-FileHash -InputStream $stream -Algorithm SHA256).Hash.ToLowerInvariant() }
            finally { $stream.Dispose() }
            if ($digest -cne $hashes[$name]) { throw "Unexpected archive contents for $name." }
        }
        foreach ($name in $textFiles.Keys) {
            $reader = [IO.StreamReader]::new($contents.GetEntry("$folder/$name").Open(), [Text.Encoding]::UTF8)
            try { if ($reader.ReadToEnd() -cne $textFiles[$name]) { throw "Invalid text for $name." } }
            finally { $reader.Dispose() }
        }
    } finally { $contents.Dispose() }
    [IO.File]::Move($scratch, $archive)
    Write-Output $archive
} finally {
    if (Test-Path -LiteralPath $scratch -PathType Leaf) { Remove-Item -LiteralPath $scratch }
}
