param(
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [string]$JavaHome = $env:JAVA_HOME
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
$manifest.Save($manifestPath)

$unsigned = Join-Path $output.FullName 'unsigned.apk'
$aligned = Join-Path $output.FullName 'aligned.apk'
$apk = Join-Path $output.FullName 'romate-probe-debug.apk'
$keystore = Join-Path $output.FullName 'debug.keystore'

Invoke-BuildTool (Join-Path $tools 'aapt2.exe') @(
    'link', '-I', $platform, '--manifest', $manifestPath,
    '-A', (Join-Path $project 'src/main/assets'), '--min-sdk-version', '30',
    '--target-sdk-version', '36', '--version-code', '1', '--version-name', '0.1-probe',
    '-o', $unsigned
)
$sources = @(Get-ChildItem -LiteralPath (Join-Path $project 'src/main/java') -Recurse -Filter '*.java' -File |
    Select-Object -ExpandProperty FullName)
Invoke-BuildTool (Join-Path $JavaHome 'bin/javac.exe') (
    @('-encoding', 'UTF-8', '--release', '17', '-classpath', $platform, '-d', $classes.FullName) + $sources
)
$classFiles = @(Get-ChildItem -LiteralPath $classes.FullName -Recurse -Filter '*.class' -File |
    Select-Object -ExpandProperty FullName)
Invoke-BuildTool (Join-Path $tools 'd8.bat') (
    @('--lib', $platform, '--min-api', '30', '--output', $dex.FullName) + $classFiles
)
$archive = [System.IO.Compression.ZipFile]::Open($unsigned, [System.IO.Compression.ZipArchiveMode]::Update)
try {
    [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
        $archive, (Join-Path $dex.FullName 'classes.dex'), 'classes.dex',
        [System.IO.Compression.CompressionLevel]::NoCompression
    ) | Out-Null
} finally {
    $archive.Dispose()
}

Invoke-BuildTool (Join-Path $tools 'zipalign.exe') @('-f', '4', $unsigned, $aligned)
# 本地验证 APK 使用一次性调试密钥，口令为公开的开发默认值。
Invoke-BuildTool (Join-Path $JavaHome 'bin/keytool.exe') @(
    '-genkeypair', '-keystore', $keystore, '-storetype', 'PKCS12', '-storepass', 'android',
    '-alias', 'romate-probe', '-keyalg', 'RSA', '-keysize', '2048', '-validity', '30',
    '-dname', 'CN=Romate Phase 0 Debug'
)
Invoke-BuildTool (Join-Path $tools 'apksigner.bat') @(
    'sign', '--ks', $keystore, '--ks-pass', 'pass:android', '--out', $apk, $aligned
)
Invoke-BuildTool (Join-Path $tools 'apksigner.bat') @('verify', '--verbose', $apk)
Write-Output $apk
