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
    [string]$WixPackage,
    [uri]$SignalOrigin,
    [string]$SignalCertificate,
    [string]$UpdateConfig
)

$ErrorActionPreference = 'Stop'
$root = (New-Item -ItemType Directory -Path (Join-Path $PSScriptRoot '../out/release') -Force).FullName
$staging = (New-Item -ItemType Directory -Path (Join-Path $root ('.staging-' + [Guid]::NewGuid().ToString('N')))).FullName
try {
    $buildPayload = New-Item -ItemType Directory -Path (Join-Path $staging 'payload')
    $payload = (Resolve-Path -LiteralPath $BinaryDirectory).Path
    foreach ($file in @('romate-lan-host.exe', 'romate-nvenc-probe.exe', 'romate-audio-capture.exe', 'libopus-COPYING.txt')) {
        Copy-Item -LiteralPath (Join-Path $payload $file) -Destination $buildPayload.FullName
    }
    $windowsArgs = @{
        Version = $Version; BinaryDirectory = $buildPayload.FullName; WixPackage = $WixPackage; OutputDirectory = $staging
    }
    $androidArgs = @{
        AndroidSdk = $AndroidSdk; JavaHome = $JavaHome; VersionName = $Version; VersionCode = $AndroidVersionCode
    }
    $desktopArgs = @{ OutputDirectory = $buildPayload.FullName; Version = $Version }
    if ($UpdateConfig) {
        $desktopArgs.UpdateConfig = $UpdateConfig
        $androidArgs.UpdateConfig = $UpdateConfig
    }
    if ($SignalOrigin -or $SignalCertificate) {
        if (!$SignalOrigin -or !$SignalCertificate -or $SignalOrigin.Scheme -ne 'https' -or
            $SignalOrigin.UserInfo -or $SignalOrigin.Query -or $SignalOrigin.Fragment -or
            $SignalOrigin.AbsolutePath -ne '/' -or $SignalOrigin.Port -eq 0) {
            throw 'Supply an HTTPS signal origin and its public PEM certificate.'
        }
        $certificate = (Resolve-Path -LiteralPath $SignalCertificate).Path
        $pem = [IO.File]::ReadAllText($certificate)
        if ($pem -notmatch '\A\s*-----BEGIN CERTIFICATE-----\s*([A-Za-z0-9+/=\s]+?)\s*-----END CERTIFICATE-----\s*\z') {
            throw 'The signal certificate file must contain exactly one public certificate.'
        }
        $der = [Convert]::FromBase64String($Matches[1])
        $sha = [Security.Cryptography.SHA256]::Create()
        try { $pin = ([BitConverter]::ToString($sha.ComputeHash($der))).Replace('-', '').ToLowerInvariant() }
        finally { $sha.Dispose() }
        $origin = $SignalOrigin.GetLeftPart([UriPartial]::Authority)
        $originFile = Join-Path $staging 'signal-origin.txt'
        $properties = Join-Path $staging 'romate-signal.properties'
        Set-Content -LiteralPath $originFile -Encoding ascii -Value $origin
        Set-Content -LiteralPath $properties -Encoding ascii -Value @("origin=$origin","fingerprint=$pin")
        $desktopArgs.SignalOriginFile = $originFile
        $desktopArgs.SignalCertificate = $certificate
        $androidArgs.SignalProperties = $properties
    }
    & (Join-Path $PSScriptRoot 'Build-WindowsDesktop.ps1') @desktopArgs | Out-Host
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
