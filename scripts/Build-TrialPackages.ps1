param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$')]
    [string]$Version,
    [Parameter(Mandatory)]
    [ValidateRange(2, 2100000000)]
    [int]$AndroidVersionCode,
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [string]$JavaHome = $env:JAVA_HOME,
    [string]$BinaryDirectory = (Join-Path $PSScriptRoot '../out/windows/Release'),
    [string]$WixPackage
)

$ErrorActionPreference = 'Stop'
$root = (New-Item -ItemType Directory -Path (Join-Path $PSScriptRoot '../out/release') -Force).FullName
$staging = (New-Item -ItemType Directory -Path (Join-Path $root ('.staging-' + [Guid]::NewGuid().ToString('N')))).FullName
try {
    $windowsArgs = @{
        Version = $Version; BinaryDirectory = $BinaryDirectory; WixPackage = $WixPackage; OutputDirectory = $staging
    }
    $androidArgs = @{
        AndroidSdk = $AndroidSdk; JavaHome = $JavaHome; VersionName = $Version; VersionCode = $AndroidVersionCode
    }
    $msi = & (Join-Path $PSScriptRoot 'Build-WindowsInstaller.ps1') @windowsArgs
    $apk = & (Join-Path $PSScriptRoot 'Build-AndroidProbe.ps1') @androidArgs
    $windowsName = Split-Path -Leaf $msi
    $androidName = "Romate-$Version-Android.apk"
    $stagedAndroid = Join-Path $staging $androidName
    Copy-Item -LiteralPath $apk -Destination $stagedAndroid
    $manifest = Join-Path $staging 'SHA256SUMS.txt'
    @($msi, $stagedAndroid) | ForEach-Object {
        $hash = (Get-FileHash -LiteralPath $_ -Algorithm SHA256).Hash.ToLowerInvariant()
        "$hash  $(Split-Path -Leaf $_)"
    } | Set-Content -LiteralPath $manifest -Encoding ascii

    $destination = (New-Item -ItemType Directory -Path (Join-Path $root $Version) -Force).FullName
    Copy-Item -LiteralPath $msi,$stagedAndroid,$manifest -Destination $destination -Force
    foreach ($name in @($windowsName, $androidName, 'SHA256SUMS.txt')) {
        Write-Output (Join-Path $destination $name)
    }
} finally {
    $resolvedStaging = (Resolve-Path -LiteralPath $staging).Path
    if (!$resolvedStaging.StartsWith("$root\", [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Unexpected package staging directory.'
    }
    Remove-Item -LiteralPath $resolvedStaging -Recurse -Force
}
