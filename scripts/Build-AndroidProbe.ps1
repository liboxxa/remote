param(
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [string]$JavaHome = $env:JAVA_HOME,
    [ValidatePattern('^[0-9A-Za-z][0-9A-Za-z.-]{0,31}$')]
    [string]$VersionName = '0.1-probe',
    [ValidateRange(1, 2100000000)]
    [int]$VersionCode = 1,
    [string]$SignalProperties,
    [string]$UpdateConfig,
    [switch]$IncludeScreenSharing,
    [ValidateSet('arm64-v8a','armeabi-v7a','x86','x86_64')]
    [string[]]$ShareAbi = @('arm64-v8a','armeabi-v7a','x86','x86_64')
)

$ErrorActionPreference = 'Stop'
if (!$AndroidSdk -or !$JavaHome) {
    throw 'Set ANDROID_HOME and JAVA_HOME or pass -AndroidSdk and -JavaHome.'
}
$env:JAVA_HOME = $JavaHome
$platform = Join-Path $AndroidSdk 'platforms/android-36/android.jar'
$tools = Join-Path $AndroidSdk 'build-tools/35.0.0'
$project = Join-Path $PSScriptRoot '../apps/android-controller'
$run = 'probe-' + [Guid]::NewGuid().ToString('N')
$output = New-Item -ItemType Directory -Path (Join-Path $PSScriptRoot "../out/android/$run") -Force
$classes = New-Item -ItemType Directory -Path (Join-Path $output.FullName 'classes')
$dex = New-Item -ItemType Directory -Path (Join-Path $output.FullName 'dex')

function Invoke-BuildTool {
    param([string]$Executable, [string[]]$Arguments)
    & $Executable @Arguments | Out-Host
    if ($LASTEXITCODE -ne 0) {
        throw ([System.IO.Path]::GetFileName($Executable) + " exited with $LASTEXITCODE.")
    }
}

$manifestPath = Join-Path $output.FullName 'AndroidManifest.xml'
$manifest = [xml](Get-Content -Raw -Encoding UTF8 -LiteralPath (Join-Path $project 'src/main/AndroidManifest.xml'))
$manifest.DocumentElement.SetAttribute('package', 'org.romate.probe')
if ($IncludeScreenSharing) {
    $sharing = & "$PSScriptRoot/Build-AndroidShare.ps1" -AndroidSdk $AndroidSdk -Abi $ShareAbi
} else {
    # A controller-only build has no projection service or notification permission.
    foreach ($element in @($manifest.SelectNodes('//service|//uses-permission|//activity'))) {
        if ($element.GetAttribute('name','http://schemas.android.com/apk/res/android') -in
            'org.remote.probe.ShareActivity','org.remote.probe.ShareService','android.permission.FOREGROUND_SERVICE','android.permission.RECORD_AUDIO',
            'android.permission.FOREGROUND_SERVICE_MEDIA_PROJECTION','android.permission.POST_NOTIFICATIONS',
            'android.permission.SYSTEM_ALERT_WINDOW') {
            [void]$element.ParentNode.RemoveChild($element)
        }
    }
}
if ($UpdateConfig) {
    $permission = $manifest.CreateElement('uses-permission')
    $name = $manifest.CreateAttribute('android', 'name', 'http://schemas.android.com/apk/res/android')
    $name.Value = 'android.permission.REQUEST_INSTALL_PACKAGES'
    $permission.Attributes.Append($name) | Out-Null
    $manifest.DocumentElement.InsertBefore($permission, $manifest.DocumentElement.SelectSingleNode('application')) | Out-Null
}
$manifest.Save($manifestPath)

$unsigned = Join-Path $output.FullName 'unsigned.apk'
$aligned = Join-Path $output.FullName 'aligned.apk'
$apk = Join-Path $output.FullName 'remote-probe-debug.apk'
$keystore = Join-Path $output.Parent.FullName 'debug.keystore'

Invoke-BuildTool (Join-Path $tools 'aapt2.exe') @(
    'link', '-I', $platform, '--manifest', $manifestPath,
    '-A', (Join-Path $project 'src/main/assets'), '--min-sdk-version', '30',
    '--target-sdk-version', '36', '--version-code', $VersionCode.ToString(), '--version-name', $VersionName,
    '-o', $unsigned
)
$sources = @(Get-ChildItem -LiteralPath (Join-Path $project 'src/main/java') -Recurse -Filter '*.java' -File |
    Select-Object -ExpandProperty FullName)
Invoke-BuildTool (Join-Path $JavaHome 'bin/javac.exe') (
    @('-encoding', 'UTF-8', '--release', '17', '-classpath', $platform, '-d', $classes.FullName) + $sources
)
# Passing every absolute .class path through d8.bat can exceed cmd.exe's
# 8191-character limit, especially in a separate instrumented build tree.
$classArchive = Join-Path $output.FullName 'classes.jar'
[System.IO.Compression.ZipFile]::CreateFromDirectory($classes.FullName, $classArchive)
Invoke-BuildTool (Join-Path $tools 'd8.bat') @(
    '--lib', $platform, '--min-api', '30', '--output', $dex.FullName, $classArchive
)
$archive = [System.IO.Compression.ZipFile]::Open($unsigned, [System.IO.Compression.ZipArchiveMode]::Update)
try {
    [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
        $archive, (Join-Path $dex.FullName 'classes.dex'), 'classes.dex',
        [System.IO.Compression.CompressionLevel]::NoCompression
    ) | Out-Null
    if ($IncludeScreenSharing) {
        foreach ($abi in $ShareAbi) {
            [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                $archive, "$sharing/$abi/libremote_share.so", "lib/$abi/libremote_share.so",
                [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
        }
        [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
            $archive, "$sharing/android-share-notices.txt", 'assets/android-share-notices.txt',
            [System.IO.Compression.CompressionLevel]::Optimal) | Out-Null
    }
    if ($SignalProperties) {
        [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
            $archive, (Resolve-Path -LiteralPath $SignalProperties).Path, 'assets/remote-signal.properties',
            [System.IO.Compression.CompressionLevel]::NoCompression) | Out-Null
    }
    if ($UpdateConfig) {
        [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
            $archive, (Resolve-Path -LiteralPath $UpdateConfig).Path, 'assets/remote-update.json',
            [System.IO.Compression.CompressionLevel]::NoCompression) | Out-Null
    }
} finally {
    $archive.Dispose()
}

Invoke-BuildTool (Join-Path $tools 'zipalign.exe') @('-f', '4', $unsigned, $aligned)
# 工作区的验证 APK 复用同一个调试密钥。并发构建只安装一份完整的密钥文件。
if (!(Test-Path -LiteralPath $keystore -PathType Leaf)) {
    $candidate = Join-Path $output.FullName 'debug.keystore'
    try {
        Invoke-BuildTool (Join-Path $JavaHome 'bin/keytool.exe') @(
            '-genkeypair', '-keystore', $candidate, '-storetype', 'PKCS12', '-storepass', 'android',
            '-alias', 'remote-probe', '-keyalg', 'RSA', '-keysize', '2048', '-validity', '10000',
            '-dname', 'CN=Remote Debug'
        )
        try {
            [System.IO.File]::Move($candidate, $keystore)
        } catch [System.IO.IOException] {
            if (!(Test-Path -LiteralPath $keystore -PathType Leaf)) { throw }
        }
    } finally {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            Remove-Item -LiteralPath $candidate
        }
    }
}
Invoke-BuildTool (Join-Path $tools 'apksigner.bat') @(
    # Each workspace keystore has a single signer. Existing workspaces retain the original alias and certificate.
    'sign', '--ks', $keystore, '--ks-pass', 'pass:android',
    '--out', $apk, $aligned
)
Invoke-BuildTool (Join-Path $tools 'apksigner.bat') @('verify', '--verbose', $apk)
Write-Output $apk
