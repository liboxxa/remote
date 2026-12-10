param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '../out/windows/Release'),
    [switch]$Smoke,
    [string]$SignalOriginFile,
    [string]$SignalCertificate,
    [ValidatePattern('^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$')]
    [string]$Version = '0.0.0',
    [string]$UpdateConfig,
    [ValidatePattern('^[a-f0-9]{8}$')]
    [string]$TestIdentity
)

$ErrorActionPreference = 'Stop'
$framework = Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319'
$source = Join-Path $PSScriptRoot '../apps/windows-host/desktop'
$destination = New-Item -ItemType Directory -Path $OutputDirectory -Force
$binary = Join-Path $destination.FullName $(if ($Smoke) { 'Romate.DesktopSmoke.exe' } else { 'Romate.exe' })
$references = @('System.Web.Extensions.dll', 'System.Windows.Forms.dll', 'System.Drawing.dll', 'System.Xaml.dll', 'System.Security.dll',
    'WPF/WindowsBase.dll', 'WPF/PresentationCore.dll', 'WPF/PresentationFramework.dll',
    'WPF/UIAutomationClient.dll', 'WPF/UIAutomationTypes.dll')
$target = if ($Smoke) { '/target:exe' } else { '/target:winexe' }
$compilerArguments = @('/nologo', $target, '/platform:x64', '/optimize+', '/codepage:65001', "/out:$binary")
$compilerArguments += $references | ForEach-Object { '/reference:' + (Join-Path $framework $_) }
$compilerArguments += '/resource:' + (Join-Path $source 'MainWindow.xaml') + ',Romate.MainWindow.xaml'
if ($SignalOriginFile -and $SignalCertificate) {
    $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $SignalOriginFile).Path + ',Romate.SignalOrigin'
    $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $SignalCertificate).Path + ',Romate.SignalCertificate'
} elseif ($SignalOriginFile -or $SignalCertificate) {
    throw 'Supply both the signal origin file and its public certificate.'
}
if ($UpdateConfig) {
    $compilerArguments += '/resource:' + (Resolve-Path -LiteralPath $UpdateConfig).Path + ',Romate.UpdateConfig.json'
}
$compilerArguments += Join-Path $source 'DesktopHost.cs'
$compilerArguments += Join-Path $source 'FileTransfer.cs'
$compilerArguments += Join-Path $source 'HostProfile.cs'
$compilerArguments += Join-Path $source 'DeviceAliases.cs'
$compilerArguments += Join-Path $source 'HostDiagnostics.cs'
$compilerArguments += Join-Path $source 'InstallChoices.cs'
$compilerArguments += Join-Path $source 'ReleaseUpdates.cs'
$compilerArguments += Join-Path $source 'UpdateWindow.cs'
$compilerArguments += Join-Path $source 'WindowsUpdateInstall.cs'
if ($Smoke) {
    $compilerArguments += '/main:Romate.Desktop.SmokeTest'
    $compilerArguments += Join-Path $PSScriptRoot 'fixtures/windows-desktop/SmokeTest.cs'
}
$versionFile = [IO.Path]::GetTempFileName()
$identityFile = $null
try {
    [IO.File]::WriteAllText($versionFile, $Version, [Text.Encoding]::ASCII)
    $compilerArguments += '/resource:' + $versionFile + ',Romate.AppVersion'
    if ($TestIdentity) {
        $identityFile = [IO.Path]::GetTempFileName()
        [IO.File]::WriteAllText($identityFile, $TestIdentity, [Text.Encoding]::ASCII)
        $compilerArguments += '/resource:' + $identityFile + ',Romate.TestInstallerIdentity'
    }
    & (Join-Path $framework 'csc.exe') @compilerArguments
    if ($LASTEXITCODE -ne 0) { throw 'Could not build the Romate desktop application.' }
} finally {
    Remove-Item -LiteralPath $versionFile
    if ($identityFile) { Remove-Item -LiteralPath $identityFile }
}
Write-Output $binary
