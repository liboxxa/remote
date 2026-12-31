# Validate the final, signed trial package before publishing it. Test builds
# use the same source tree and must never leak a marker or invitation hook.
param(
    [Parameter(Mandatory)][string]$Apk,
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [switch]$IncludeScreenSharing
)
$ErrorActionPreference = 'Stop'
$apkPath = (Resolve-Path -LiteralPath $Apk).Path
$tools = Join-Path $AndroidSdk 'build-tools/35.0.0'
$assets = Join-Path $PSScriptRoot '../apps/android-controller/src/main/assets'
$files = [IO.Compression.ZipFile]::OpenRead($apkPath)
try {
    $unique = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($entry in $files.Entries) {
        if (!$unique.Add($entry.FullName)) { throw 'Duplicate file in Android package.' }
    }
    $code = @($files.Entries | Where-Object FullName -Match '^classes[0-9]*\.dex$')
    if ($code.Count -ne 1 -or $code[0].FullName -cne 'classes.dex') { throw 'Unexpected release DEX layout.' }
    $reader = [IO.StreamReader]::new($code[0].Open(), [Text.Encoding]::ASCII, $false)
    try {
        $contents = $reader.ReadToEnd()
        if ($contents -match 'invite-test|viewer-test|org\.remote\.sharingtest|RemoteRoute|RemoteLab|RemoteMarker|RemoteRepair|testRouteTiming|lab-marker') {
            throw 'Test-only hook in Android DEX.'
        }
    } finally { $reader.Dispose() }

    foreach ($asset in 'receiver.html','receiver.css','receiver.js','receiver-stats.js','desktop-input.js','file-transfer.js','handoff.js') {
        $entry = $files.GetEntry("assets/$asset")
        if (!$entry) { throw "Missing Android receiver asset $asset." }
        $stream = $entry.Open()
        try { $digest = (Get-FileHash -Algorithm SHA256 -InputStream $stream).Hash }
        finally { $stream.Dispose() }
        if ($digest -cne (Get-FileHash -Algorithm SHA256 -LiteralPath "$assets/$asset").Hash) {
            throw "Unexpected Android receiver asset $asset."
        }
    }
    $libraries = @($files.Entries | Where-Object FullName -Like 'lib/*')
    $notices = $files.GetEntry('assets/android-share-notices.txt')
    if ($IncludeScreenSharing) {
        if ($libraries.Count -ne 4 -or !$notices -or $notices.Length -lt 10000) {
            throw 'Expected four Android sender libraries and their license notices.'
        }
        foreach ($abi in 'arm64-v8a','armeabi-v7a','x86','x86_64') {
            $lib = $files.GetEntry("lib/$abi/libremote_share.so")
            if (!$lib -or $lib.Length -lt 1MB) { throw "Missing Android media runtime for $abi." }
        }
    } elseif ($libraries.Count -or $notices) {
        throw 'Unexpected sender in controller-only package.'
    }
} finally { $files.Dispose() }

$badging = & "$tools/aapt.exe" dump badging $apkPath
if ($LASTEXITCODE -or !($badging -cmatch "^package: name='org\.romate\.probe' ") -or ($badging -match '^application-debuggable')) {
    throw 'Unexpected package ID or debuggable Android application.'
}
$manifest = & "$tools/aapt.exe" dump xmltree $apkPath AndroidManifest.xml
if ($LASTEXITCODE) { throw 'Cannot decode Android manifest.' }
# The launcher is an alias so old Android home screen shortcuts still work.
# aapt's badging summary omits aliases and inline labels.
foreach ($expected in 'android:label\([^)]+\)="Remote"', 'android:name\([^)]+\)="org\.romate\.probe\.AccountActivity"',
         'android:targetActivity\([^)]+\)="org\.remote\.probe\.AccountActivity"', 'android\.intent\.category\.LAUNCHER') {
    if (!($manifest -cmatch $expected)) { throw "Missing Android label or launcher entry: $expected." }
}
foreach ($required in 'android.permission.FOREGROUND_SERVICE_MEDIA_PROJECTION','android.permission.RECORD_AUDIO',
         'android.permission.SYSTEM_ALERT_WINDOW','ShareService','ShareActivity') {
    if ([bool]($manifest -cmatch [regex]::Escape($required)) -ne [bool]$IncludeScreenSharing) {
        throw "Unexpected Android screen sharing manifest entry for $required."
    }
}
Write-Host 'Android release payload checked against the receiver sources, manifest and selected features.'
