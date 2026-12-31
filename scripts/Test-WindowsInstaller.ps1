param(
    [string]$BinaryDirectory = (Join-Path $PSScriptRoot '../out/windows/Release'),
    [string]$WixPackage
)

$ErrorActionPreference = 'Stop'
$identity = [Guid]::NewGuid().ToString('N').Substring(0, 8)
$testName = "Remote Installer Test $identity"
# Windows Installer may reject the package (1620) and log (1622) if
# the workspace puts out on a separate volume using a junction.
$output = Join-Path $PSScriptRoot '../out'
if (Test-Path -LiteralPath $output -PathType Container) {
    $folder = Get-Item -LiteralPath $output
    if ($folder.LinkType -eq 'Junction') {
        $output = (Get-Item -LiteralPath (@($folder.Target)[0]) -ErrorAction Stop).FullName
    }
}
$root = (New-Item -ItemType Directory -Path (Join-Path $output "windows/installer-test-$identity")).FullName
$payload = (New-Item -ItemType Directory -Path (Join-Path $root 'payload')).FullName
$local = [Environment]::GetFolderPath('LocalApplicationData')
$installed = Join-Path $local "Programs/$testName"
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) "$testName.lnk"
$desktopLink = Join-Path ([Environment]::GetFolderPath('DesktopDirectory')) "$testName.lnk"
$startupLink = Join-Path ([Environment]::GetFolderPath('Startup')) "$testName.lnk"
$profile = Join-Path $local $testName
$marker = Join-Path $profile "installer-test-$identity.txt"
$uninstall = @(
    'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*'
)
$files = @('Remote.exe', 'remote-lan-host.exe', 'remote-nvenc-probe.exe', 'remote-audio-capture.exe', 'libopus-COPYING.txt',
    'Microsoft.Web.WebView2.Core.dll', 'Microsoft.Web.WebView2.Wpf.dll', 'WebView2Loader.dll', 'WebView2-LICENSE.txt')
foreach ($file in $files) {
    Copy-Item -LiteralPath (Join-Path $BinaryDirectory $file) -Destination $payload
}

function Get-TestRegistration {
    Get-ItemProperty -Path $uninstall -ErrorAction SilentlyContinue |
        Where-Object DisplayName -eq $testName
}

function Invoke-Msi([string]$Action, [string]$Target, [string]$LogName) {
    if ($Action -eq '/i' -and !(Test-Path -LiteralPath $Target -PathType Leaf)) {
        throw "No MSI for $LogName in $root."
    }
    $log = Join-Path $root "$LogName.log"
    $installer = Join-Path $env:WINDIR 'System32/msiexec.exe'
    $command = @($Action, ('"' + $Target + '"'), '/qn', '/norestart', '/L*v', ('"' + $log + '"'))
    $code = (Start-Process -FilePath $installer -ArgumentList $command -Wait -PassThru -WindowStyle Hidden).ExitCode
    Write-Host "Windows Installer $LogName returned $code."
    return $code
}

function Confirm-Installation([string]$Version) {
    $entry = @(Get-TestRegistration)
    if ($entry.Count -ne 1 -or $entry[0].DisplayVersion -ne $Version) {
        throw "Expected one current-user installation of the test version $Version."
    }
    $installer = New-Object -ComObject WindowsInstaller.Installer
    # Context 2 is the Windows Installer current-user unmanaged context.
    if (@($installer.ProductsEx($entry[0].PSChildName, '', 2)).Count -ne 1) {
        throw 'Windows Installer did not register the package in the current-user context.'
    }
    foreach ($file in $files) {
        $installedPath = Join-Path $installed $file
        $builtPath = Join-Path $payload $file
        if ((Get-FileHash -LiteralPath $installedPath).Hash -ne (Get-FileHash -LiteralPath $builtPath).Hash) {
            throw "Installed file did not match the package source: $file."
        }
    }
    $shell = New-Object -ComObject WScript.Shell
    if (!(Test-Path -LiteralPath $shortcut -PathType Leaf) -or
        $shell.CreateShortcut($shortcut).TargetPath -ne (Join-Path $installed 'Remote.exe')) {
        throw 'Start menu shortcut does not point to the installed app.'
    }
    if ((Get-Content -LiteralPath $marker -Raw).Trim() -ne $identity) {
        throw 'The installer changed the application profile.'
    }
}

function Confirm-OptionalShortcuts {
    $shell = New-Object -ComObject WScript.Shell
    foreach ($link in @($desktopLink, $startupLink)) {
        if (!(Test-Path -LiteralPath $link -PathType Leaf) -or
            $shell.CreateShortcut($link).TargetPath -ne (Join-Path $installed 'Remote.exe')) {
            throw 'The installer option did not create a shortcut to the installed app.'
        }
    }
}

$arguments = @{
    BinaryDirectory = $payload; OutputDirectory = $root; WixPackage = $WixPackage; TestIdentity = $identity
}
$build = Join-Path $PSScriptRoot 'Build-WindowsInstaller.ps1'
$createdProfileFolder = !(Test-Path -LiteralPath $profile -PathType Container)
[void](New-Item -ItemType Directory -Path $profile -Force)
Set-Content -LiteralPath $marker -Value $identity
try {
    $first = & $build @arguments -Version '0.1.0'
    if ((Invoke-Msi '/i' $first 'install') -ne 0) {
        throw "Initial installation failed. See $root\install.log."
    }
    Confirm-Installation '0.1.0'
    $app = Join-Path $installed 'Remote.exe'
    $choices = @('--finish-install', ('"' + $testName + '"'), 'desktop=1', 'startup=1', 'launch=')
    $result = Start-Process -FilePath $app -ArgumentList $choices -WindowStyle Hidden -Wait -PassThru
    if ($result.ExitCode -ne 0) { throw 'Applying the installer options failed.' }
    Confirm-OptionalShortcuts
    Add-Content -LiteralPath (Join-Path $payload 'libopus-COPYING.txt') -Value "Installer test payload $identity"
    $second = & $build @arguments -Version '0.1.1'
    $savedSource = Join-Path $root 'previous-installer-away.msi'
    Move-Item -LiteralPath $first -Destination $savedSource
    if ((Invoke-Msi '/i' $second 'upgrade') -ne 0) {
        throw "In-place upgrade without the old MSI failed. See $root\upgrade.log."
    }
    Confirm-Installation '0.1.1'
    Confirm-OptionalShortcuts
    $missing = Join-Path $installed 'remote-nvenc-probe.exe'
    Move-Item -LiteralPath $missing -Destination (Join-Path $root 'installed-encoder-away.exe')
    if ((Invoke-Msi '/i' $second 'repair') -ne 0) {
        throw "Same-version repair failed. See $root\repair.log."
    }
    Confirm-Installation '0.1.1'
    Confirm-OptionalShortcuts
    Move-Item -LiteralPath $savedSource -Destination $first
    if ((Invoke-Msi '/i' $first 'downgrade') -notin 1603,1638) {
        throw 'Windows Installer did not reject the previous version.'
    }
    Confirm-Installation '0.1.1'

    $smoke = & (Join-Path $PSScriptRoot 'Build-WindowsDesktop.ps1') -OutputDirectory $root -Smoke
    $installedSmoke = Join-Path $installed 'Remote.DesktopSmoke.exe'
    Copy-Item -LiteralPath $smoke -Destination $installedSmoke
    try {
        & $installedSmoke (Join-Path $root 'smoke') | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'The installed Windows host failed its smoke test.' }
    } finally {
        Remove-Item -LiteralPath $installedSmoke
    }

    if ((Invoke-Msi '/x' $second 'uninstall') -ne 0) {
        throw "Uninstall failed. See $root\uninstall.log."
    }
    if ((Get-TestRegistration) -or (Test-Path -LiteralPath $shortcut) -or
        (Test-Path -LiteralPath $desktopLink) -or (Test-Path -LiteralPath $startupLink) -or
        (Test-Path -LiteralPath $installed) -or (Get-Content -LiteralPath $marker -Raw).Trim() -ne $identity) {
        throw 'Uninstall kept application files or changed the application profile.'
    }
    Write-Output 'Verified per-user install, upgrade without the old MSI, same-version repair, shortcuts, downgrade rejection and uninstall.'
} finally {
    foreach ($registration in @(Get-TestRegistration)) {
        if ($registration.PSChildName -match '^\{[0-9A-Fa-f-]{36}\}$') {
            $cleanup = Invoke-Msi '/x' $registration.PSChildName 'cleanup'
            if ($cleanup -notin 0,1605) {
                Write-Warning "Could not remove the isolated MSI test product. See $root\cleanup.log."
            }
        }
    }
    if (Test-Path -LiteralPath $marker -PathType Leaf) { Remove-Item -LiteralPath $marker }
    if ($createdProfileFolder -and (Test-Path -LiteralPath $profile -PathType Container)) {
        try { [System.IO.Directory]::Delete($profile) } catch [System.IO.IOException] { }
    }
}
