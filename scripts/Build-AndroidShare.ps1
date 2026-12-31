param(
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [ValidateSet('arm64-v8a','armeabi-v7a','x86','x86_64')]
    [string[]]$Abi = @('arm64-v8a','armeabi-v7a','x86','x86_64')
)

# One Go library per supported Android ABI. No projection code is loaded
# by the ordinary WebView controller process.
$ErrorActionPreference = 'Stop'
$ndk = Join-Path $AndroidSdk 'ndk/28.2.13676358/toolchains/llvm/prebuilt/windows-x86_64/bin'
$cc = Join-Path $ndk 'clang.exe'
$reader = Join-Path $ndk 'llvm-readelf.exe'
if (!(Test-Path -LiteralPath $cc -PathType Leaf)) {
    throw 'Android screen sharing requires Android NDK 28.2.13676358 (sdkmanager --install "ndk;28.2.13676358").'
}
$targets = @{
    'arm64-v8a' = 'arm64','aarch64-linux-android30'
    'armeabi-v7a' = 'arm','armv7a-linux-androideabi30'
    'x86' = '386','i686-linux-android30'
    'x86_64' = 'amd64','x86_64-linux-android30'
}
$root = (Resolve-Path -LiteralPath "$PSScriptRoot/..").Path
$output = New-Item -ItemType Directory -Path (Join-Path $root ('out/android/share-' + [guid]::NewGuid().ToString('N'))) -Force
$saved = @{}
foreach ($key in 'GOOS','GOARCH','GOARM','CGO_ENABLED','CC') {
    $saved[$key] = [Environment]::GetEnvironmentVariable($key)
}
Push-Location -LiteralPath $root
try {
    # Pion stdnet's existing Android provider depends on private Go runtime
    # symbols. Use the platform getifaddrs API for this target only.
    $mod = Join-Path $output.FullName 'mobile.mod'
    Copy-Item -LiteralPath "$root/go.mod" -Destination $mod
    Copy-Item -LiteralPath "$root/go.sum" -Destination "$($output.FullName)/mobile.sum"
    go mod edit "-modfile=$mod" "-replace=github.com/wlynxg/anet=$root/apps/android-controller/share/interfaces"
    if ($LASTEXITCODE) { throw 'Cannot configure Android network interfaces.' }
    $env:GOOS = 'android'
    $env:CGO_ENABLED = '1'
    $env:GOARM = '7'
    foreach ($name in $Abi) {
        $env:GOARCH = $targets[$name][0]
        $env:CC = '"' + $cc + '" --target=' + $targets[$name][1]
        $dir = New-Item -ItemType Directory -Path (Join-Path $output.FullName $name)
        $lib = Join-Path $dir.FullName 'libremote_share.so'
        go build -trimpath -mod=readonly "-modfile=$mod" -buildvcs=false -buildmode=c-shared -ldflags '-s -w -extldflags=-Wl,-z,max-page-size=16384' -o $lib ./apps/android-controller/share
        if ($LASTEXITCODE) { throw "Sharing library build failed for $name." }
        $headers = & $reader --program-headers --wide $lib
        if ($LASTEXITCODE -or !($headers -match '^\s*LOAD\s') -or
            ($headers -match '^\s*LOAD\s' | Where-Object { $_ -notmatch '0x(4000|8000|10000)\s*$' })) {
            throw "Invalid ELF load alignment for $name."
        }
        $symbols = & $reader --dyn-syms --wide $lib
        if ($LASTEXITCODE -or @($symbols -match 'Java_org_remote_probe_ShareTransport_(create|answer|state|frame|close|audio|audioRequest|audioError|revokeAudio|setPointer|takePointer)$').Count -ne 11) {
            throw "Invalid JNI interface for $name."
        }
        Write-Host "Verified $name JNI exports and ELF alignment"
    }
    $modules = go list -deps -mod=readonly "-modfile=$mod" -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./apps/android-controller/share
    if ($LASTEXITCODE) { throw 'Cannot list the Android sender dependencies.' }
    $notices = [Text.StringBuilder]::new()
    $goRoot = go env GOROOT
    [void]$notices.AppendLine('Go runtime and standard library').AppendLine([IO.File]::ReadAllText("$goRoot/LICENSE"))
    foreach ($entry in ($modules | Where-Object { $_ } | Sort-Object -Unique)) {
        $id, $directory = $entry.Split('|')
        if ($id.StartsWith('github.com/wlynxg/anet ')) {
            if ((Resolve-Path -LiteralPath $directory).Path -ne (Resolve-Path -LiteralPath "$root/apps/android-controller/share/interfaces").Path) {
                throw 'Unexpected network interface adapter.'
            }
            continue
        }
        [void]$notices.AppendLine($id).AppendLine([IO.File]::ReadAllText("$directory/LICENSE"))
    }
    [void]$notices.AppendLine('Android NDK 28.2.13676358 toolchain notices').AppendLine(
        [IO.File]::ReadAllText("$AndroidSdk/ndk/28.2.13676358/NOTICE.toolchain"))
    [IO.File]::WriteAllText("$($output.FullName)/android-share-notices.txt", $notices.ToString())
} finally {
    foreach ($key in $saved.Keys) { [Environment]::SetEnvironmentVariable($key, $saved[$key]) }
    Pop-Location
}
Write-Output $output.FullName
