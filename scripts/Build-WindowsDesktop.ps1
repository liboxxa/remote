param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '../out/windows/Release'),
    [switch]$Smoke,
    [string]$SignalOriginFile,
    [string]$SignalCertificate,
    [ValidatePattern('^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$')]
    [string]$Version = '0.0.0',
    [string]$UpdateConfig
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
if ($Smoke) {
    $compilerArguments += '/main:Romate.Desktop.SmokeTest'
    $compilerArguments += Join-Path $PSScriptRoot 'fixtures/windows-desktop/SmokeTest.cs'
}
$versionFile = [IO.Path]::GetTempFileName()
try {
    [IO.File]::WriteAllText($versionFile, $Version, [Text.Encoding]::ASCII)
    $compilerArguments += '/resource:' + $versionFile + ',Romate.AppVersion'
    & (Join-Path $framework 'csc.exe') @compilerArguments
    if ($LASTEXITCODE -ne 0) { throw 'Could not build the Romate desktop application.' }
} finally {
    Remove-Item -LiteralPath $versionFile
}
Write-Output $binary
