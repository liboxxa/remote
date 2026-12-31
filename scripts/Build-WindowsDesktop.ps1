param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '../out/windows/Release'),
    [switch]$Smoke,
    [string]$SignalOriginFile,
    [string]$SignalCertificate,
    [string]$SignalMigrationFile,
    [ValidatePattern('^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$')]
    [string]$Version = '0.0.0',
    [string]$UpdateConfig,
    [ValidatePattern('^[a-f0-9]{8}$')]
    [string]$TestIdentity
)

$ErrorActionPreference = 'Stop'
$parsedVersion = [version]$Version
if ($parsedVersion.Major -gt 255 -or $parsedVersion.Minor -gt 255 -or $parsedVersion.Build -gt 65535 -or
    $parsedVersion.ToString(3) -cne $Version) {
    throw 'Version must fit the Windows Installer major, minor and build fields.'
}
$framework = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319'
$source = Join-Path $PSScriptRoot '../apps/windows-host/desktop'
$destination = New-Item -ItemType Directory -Path $OutputDirectory -Force
$sdkVersion = '1.0.3856.49'
$sdkDigest = 'BC0F76EB911B569838DC4AA8F8D325269B966BEDB592863D26211AEF3A099F1A'
$sdkCache = New-Item -ItemType Directory -Path (Join-Path $PSScriptRoot '../out/tools/webview2') -Force
$sdkPackage = Join-Path $sdkCache.FullName "microsoft.web.webview2.$sdkVersion.nupkg"
if (!(Test-Path -LiteralPath $sdkPackage -PathType Leaf)) {
    $download = Join-Path $sdkCache.FullName ([Guid]::NewGuid().ToString('N') + '.nupkg')
    try {
        Invoke-WebRequest -Uri "https://api.nuget.org/v3-flatcontainer/microsoft.web.webview2/$sdkVersion/microsoft.web.webview2.$sdkVersion.nupkg" -OutFile $download -TimeoutSec 60
        if ((Get-FileHash -LiteralPath $download).Hash -ne $sdkDigest) { throw 'Unexpected WebView2 package digest.' }
        try { [IO.File]::Move($download, $sdkPackage) }
        catch [IO.IOException] { if (!(Test-Path -LiteralPath $sdkPackage -PathType Leaf)) { throw } }
    } finally { [IO.File]::Delete($download) }
}
if ((Get-FileHash -LiteralPath $sdkPackage).Hash -ne $sdkDigest) { throw 'Unexpected WebView2 package digest.' }
Add-Type -AssemblyName System.IO.Compression.FileSystem
$sdk = [IO.Compression.ZipFile]::OpenRead($sdkPackage)
try {
    $sdkFiles = @{
        'lib/net462/Microsoft.Web.WebView2.Core.dll' = 'Microsoft.Web.WebView2.Core.dll'
        'lib/net462/Microsoft.Web.WebView2.Wpf.dll' = 'Microsoft.Web.WebView2.Wpf.dll'
        'runtimes/win-x64/native/WebView2Loader.dll' = 'WebView2Loader.dll'
        'LICENSE.txt' = 'WebView2-LICENSE.txt'
    }
    foreach ($entry in $sdkFiles.GetEnumerator()) {
        [IO.Compression.ZipFileExtensions]::ExtractToFile($sdk.GetEntry($entry.Key),
            (Join-Path $destination.FullName $entry.Value), $true)
    }
} finally { $sdk.Dispose() }
$binary = Join-Path $destination.FullName $(if ($Smoke) { 'Remote.DesktopSmoke.exe' } else { 'Remote.exe' })
$references = @('System.Web.Extensions.dll', 'System.Windows.Forms.dll', 'System.Drawing.dll', 'System.Xaml.dll', 'System.Security.dll',
    'System.IO.Compression.dll', 'System.Management.dll', 'WPF/WindowsBase.dll', 'WPF/PresentationCore.dll', 'WPF/PresentationFramework.dll',
    'WPF/UIAutomationClient.dll', 'WPF/UIAutomationTypes.dll')
$target = if ($Smoke) { '/target:exe' } else { '/target:winexe' }
$compilerArguments = @('/nologo', $target, '/platform:x64', '/optimize+', '/codepage:65001', "/out:$binary")
$compilerArguments += $references | ForEach-Object { '/reference:' + (Join-Path $framework $_) }
foreach ($name in 'Microsoft.Web.WebView2.Core.dll','Microsoft.Web.WebView2.Wpf.dll') {
    $compilerArguments += '/reference:' + (Join-Path $destination.FullName $name)
}
$receiver = Join-Path $PSScriptRoot '../apps/android-controller/src/main/assets'
foreach ($asset in 'receiver.html','receiver.css','receiver.js','receiver-stats.js','desktop-input.js','file-transfer.js','handoff.js') {
    $compilerArguments += '/resource:' + (Join-Path $receiver $asset) + ',Remote.Receiver.' + $asset
}
$compilerArguments += '/resource:' + (Join-Path $source 'windows-receiver.js') + ',Remote.WindowsReceiver'
$compilerArguments += '/resource:' + (Join-Path $source 'MainWindow.xaml') + ',Remote.MainWindow.xaml'
if ($SignalOriginFile -and $SignalCertificate) {
    $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $SignalOriginFile).Path + ',Remote.SignalOrigin'
    $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $SignalCertificate).Path + ',Remote.SignalCertificate'
    if ($SignalMigrationFile) {
        $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $SignalMigrationFile).Path + ',Remote.SignalMigration'
    }
} elseif ($SignalOriginFile -or $SignalCertificate -or $SignalMigrationFile) {
    throw 'Supply both the signal origin file and its public certificate.'
}
if ($UpdateConfig) {
    $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $UpdateConfig).Path + ',Remote.UpdateConfig.json'
}
$compilerArguments += Join-Path $source 'DesktopHost.cs'
$compilerArguments += Join-Path $source 'Home.cs'
$compilerArguments += Join-Path $source 'NetworkPreferences.cs'
$compilerArguments += Join-Path $source 'ControllerWindow.cs'
$compilerArguments += Join-Path $source 'ControllerPanel.cs'
$compilerArguments += Join-Path $source 'ControllerKeys.cs'
$compilerArguments += Join-Path $source 'DisplayTabs.cs'
$compilerArguments += Join-Path $source 'ControllerLayout.cs'
$compilerArguments += Join-Path $source 'ViewingWall.cs'
$compilerArguments += Join-Path $source 'ControllerFiles.cs'
$compilerArguments += Join-Path $source 'FileTransfer.cs'
$compilerArguments += Join-Path $source 'SessionPackage.cs'
$compilerArguments += Join-Path $source 'HostProfile.cs'
$compilerArguments += Join-Path $source 'PrivacyPreferences.cs'
$compilerArguments += Join-Path $source 'WakeOnLan.cs'
$compilerArguments += Join-Path $source 'DeviceAliases.cs'
$compilerArguments += Join-Path $source 'HostDiagnostics.cs'
$compilerArguments += Join-Path $source 'TrafficHistory.cs'
$compilerArguments += Join-Path $source 'InstallChoices.cs'
$compilerArguments += Join-Path $source 'ReleaseUpdates.cs'
$compilerArguments += Join-Path $source 'UpdateWindow.cs'
$compilerArguments += Join-Path $source 'WindowsUpdateInstall.cs'
$compilerArguments += Join-Path $source 'LegacyUpgrade.cs'
if ($Smoke) {
    $compilerArguments += '/main:Remote.Desktop.SmokeTest'
    $compilerArguments += Join-Path $PSScriptRoot 'fixtures/windows-desktop/SmokeTest.cs'
    $compilerArguments += Join-Path $PSScriptRoot 'fixtures/windows-desktop/WindowsControllerSmoke.cs'
}
$versionFile = [IO.Path]::GetTempFileName()
$versionSource = $null
$identityFile = $null
try {
    [IO.File]::WriteAllText($versionFile, $Version, [Text.Encoding]::ASCII)
    $compilerArguments += '/resource:' + $versionFile + ',Remote.AppVersion'
    # Keep the file properties, in-app version and MSI in agreement without
    # changing the managed assembly identity used by existing clients.
    $versionSource = [IO.Path]::GetTempFileName()
    [IO.File]::WriteAllText($versionSource, @"
using System.Reflection;
[assembly: AssemblyProduct("Remote")]
[assembly: AssemblyTitle("Remote")]
[assembly: AssemblyFileVersion("$Version.0")]
[assembly: AssemblyInformationalVersion("$Version")]
"@, [Text.Encoding]::ASCII)
    $compilerArguments += $versionSource
    if ($TestIdentity) {
        $identityFile = [IO.Path]::GetTempFileName()
        [IO.File]::WriteAllText($identityFile, $TestIdentity, [Text.Encoding]::ASCII)
        $compilerArguments += '/resource:' + $identityFile + ',Remote.TestInstallerIdentity'
    }
    & (Join-Path $framework 'csc.exe') @compilerArguments
    if ($LASTEXITCODE -ne 0) { throw 'Could not build the Remote desktop application.' }
    $info = [Diagnostics.FileVersionInfo]::GetVersionInfo($binary)
    if ($info.ProductVersion -cne $Version -or $info.FileVersion -cne "$Version.0") {
        throw 'Windows file properties do not match the requested desktop version.'
    }
} finally {
    Remove-Item -LiteralPath $versionFile
    if ($versionSource) { Remove-Item -LiteralPath $versionSource }
    if ($identityFile) { Remove-Item -LiteralPath $identityFile }
}
Write-Output $binary
