param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$')]
    [string]$Version,
    [string]$BinaryDirectory = (Join-Path $PSScriptRoot '../out/windows/Release'),
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '../out/windows/installer'),
    [string]$WixPackage,
    [ValidatePattern('^[a-f0-9]{8}$')]
    [string]$TestIdentity
)

$ErrorActionPreference = 'Stop'
$parsedVersion = [version]$Version
if ($parsedVersion.Major -gt 255 -or $parsedVersion.Minor -gt 255 -or $parsedVersion.Build -gt 65535) {
    throw 'Version must fit the Windows Installer major, minor and build fields.'
}
$payload = (Resolve-Path -LiteralPath $BinaryDirectory).Path
$files = @('Remote.exe', 'remote-lan-host.exe', 'remote-nvenc-probe.exe', 'remote-audio-capture.exe', 'libopus-COPYING.txt',
    'Microsoft.Web.WebView2.Core.dll', 'Microsoft.Web.WebView2.Wpf.dll', 'WebView2Loader.dll', 'WebView2-LICENSE.txt')
foreach ($name in $files) {
    if (!(Test-Path -LiteralPath (Join-Path $payload $name) -PathType Leaf)) {
        throw "Missing Windows package file $name."
    }
}

$toolVersion = '5.0.2'
$toolHash = 'F30EF0C74E2A986126539C5780BE93AC24E8136EAF723B1937B26272703AE173'
$workRoot = (New-Item -ItemType Directory -Path (Join-Path $PSScriptRoot '../out/tools/wix') -Force).FullName
$scratch = (New-Item -ItemType Directory -Path (Join-Path $workRoot ([Guid]::NewGuid().ToString('N')))).FullName
$previousRollForward = $env:DOTNET_ROLL_FORWARD

function Confirm-WixHash([string]$Archive) {
    if ((Get-FileHash -LiteralPath $Archive -Algorithm SHA256).Hash -ne $toolHash) {
        throw "Unexpected SHA-256 for the pinned WiX $toolVersion package."
    }
}

function Get-InstallerId([string]$Label) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    try {
        $digest = $sha.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($Label))
        return [Guid]::new([byte[]]$digest[0..15]).ToString('B').ToUpperInvariant()
    } finally {
        $sha.Dispose()
    }
}

try {
    if (!$WixPackage) {
        $WixPackage = Join-Path $workRoot "wix.$toolVersion.nupkg"
        if (!(Test-Path -LiteralPath $WixPackage -PathType Leaf)) {
            $download = Join-Path $scratch 'wix.nupkg'
            $uri = "https://api.nuget.org/v3-flatcontainer/wix/$toolVersion/wix.$toolVersion.nupkg"
            Invoke-WebRequest -Uri $uri -OutFile $download -TimeoutSec 90
            Confirm-WixHash $download
            try {
                [System.IO.File]::Move($download, $WixPackage)
            } catch [System.IO.IOException] {
                if (!(Test-Path -LiteralPath $WixPackage -PathType Leaf)) { throw }
            }
        }
    }
    $archive = (Resolve-Path -LiteralPath $WixPackage).Path
    Confirm-WixHash $archive
    $tools = Join-Path $scratch 'tool'
    [System.IO.Compression.ZipFile]::ExtractToDirectory($archive, $tools)
    $compiler = Join-Path $tools 'tools/net6.0/any/wix.dll'
    $env:DOTNET_ROLL_FORWARD = 'Major'

    $product = 'Remote'
    $previousProduct = 'Romate'
    # Existing updaters verify this family and compute the new ProductCode.
    # The payload and menu components have new key paths and need new IDs.
    $family = 'Romate.Windows.x64.PerUser'
    if ($TestIdentity) {
        $product = "Remote Installer Test $TestIdentity"
        $previousProduct = "Romate Installer Test $TestIdentity"
        $family += ".Test.$TestIdentity"
    }
    $stem = $product.Replace(' ', '-')
    $output = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
    $name = "$stem-$Version-x64.msi"
    $candidate = Join-Path $scratch $name
    $source = Join-Path $PSScriptRoot '../apps/windows-host/installer/Remote.wxs'
    & dotnet $compiler build $source -arch x64 -b $payload -pdbtype none -out $candidate `
        -d "ProductName=$product" -d "PreviousProductName=$previousProduct" -d "ProductVersion=$Version" `
        -d "ProductCode=$(Get-InstallerId "$family.Product.$Version")" -d "UpgradeCode=$(Get-InstallerId "$family.Upgrade")" `
        -d "PayloadComponent=$(Get-InstallerId "$family.Remote.Payload")" -d "MenuComponent=$(Get-InstallerId "$family.Remote.Menu")" | Out-Host
    if ($LASTEXITCODE -ne 0) {
        throw "WiX $toolVersion failed with exit code $LASTEXITCODE."
    }
    $checksum = (Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash.ToLowerInvariant()
    $destination = Join-Path $output $name
    Copy-Item -LiteralPath $candidate -Destination $destination -Force
    Set-Content -LiteralPath "$destination.sha256" -Value "$checksum  $name" -Encoding ascii
    Write-Output $destination
} finally {
    $env:DOTNET_ROLL_FORWARD = $previousRollForward
    $resolvedScratch = (Resolve-Path -LiteralPath $scratch).Path
    if (!$resolvedScratch.StartsWith("$workRoot\", [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Unexpected WiX working directory.'
    }
    Remove-Item -LiteralPath $resolvedScratch -Recurse -Force
}
