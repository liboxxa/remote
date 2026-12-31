param(
    [Parameter(Mandatory)][string]$Directory,
    [Parameter(Mandatory)][string]$Address,
    [Parameter(Mandatory)][ValidateRange(1024,65535)][int]$Port,
    [switch]$RelayOnly
)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath "$PSScriptRoot/..").Path
$addressValue = [Net.IPAddress]::Parse($Address)
if ($addressValue.AddressFamily -ne 'InterNetwork' -or $Address -notmatch '^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)') {
    throw 'Use a private address of the isolated signaling fixture.'
}
$dir = [IO.Path]::GetFullPath($Directory)
$parent = [IO.Path]::GetFullPath("$root/out") + [IO.Path]::DirectorySeparatorChar
if (!$dir.StartsWith($parent, [StringComparison]::OrdinalIgnoreCase) -or (Test-Path -LiteralPath "$dir/scripts")) {
    throw 'Choose a fresh lab directory under out.'
}
$cert = & "$PSScriptRoot/New-SignalingTestCertificate.ps1" -Address $addressValue -Directory $dir
$value = [Security.Cryptography.X509Certificates.X509Certificate2]::CreateFromPem([IO.File]::ReadAllText($cert))
$pin = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($value.RawData)).ToLowerInvariant()
[IO.File]::WriteAllText("$dir/test.properties","origin=https://${Address}:$Port`nfingerprint=$pin`n")
$project = (New-Item -ItemType Directory -Path "$dir/apps/android-controller" -Force).FullName
$tools = (New-Item -ItemType Directory -Path "$dir/scripts").FullName
Copy-Item -LiteralPath "$root/apps/android-controller/src" -Destination $project -Recurse
$manifest = "$project/src/main/AndroidManifest.xml"
$xml = (Get-Content -LiteralPath $manifest -Raw -Encoding utf8).Replace('<application ', '<application android:debuggable="true" ').Replace('org.remote.probe.sharing', 'org.remote.sharingtest.sharing')
[IO.File]::WriteAllText($manifest, $xml)
# The disposable package and test-only private file avoid putting any
# invitation on a system clipboard or exposing it to a command line.
$source = "$project/src/main/java/org/remote/probe/ShareActivity.java"
$activity = Get-Content -LiteralPath $source -Encoding utf8 -Raw
$begin = $activity.IndexOf('        var clip = ClipData.newPlainText')
$end = $activity.IndexOf('        Toast.makeText', $begin)
if ($begin -lt 0 -or $end -le $begin) { throw 'Review the fixture copy action.' }
$write = @'
        try (var file = openFileOutput("invite-test", MODE_PRIVATE)) {
            file.write(invite.getBytes(java.nio.charset.StandardCharsets.UTF_8));
        } catch (java.io.IOException exception) { throw new IllegalStateException(exception); }
'@
[IO.File]::WriteAllText($source, $activity.Substring(0, $begin) + $write + [Environment]::NewLine + $activity.Substring($end))
$controller = "$project/src/main/java/org/remote/probe/ControllerActivity.java"
$code = [IO.File]::ReadAllText($controller)
$hook = @'
    protected String takeStartupInvitation() {
        try (var file = openFileInput("viewer-test")) {
            byte[] data = new byte[513];
            int count = file.read(data);
            if (count < 1 || count > 512) return null;
            return new String(data, 0, count, java.nio.charset.StandardCharsets.US_ASCII);
        } catch (java.io.IOException missing) {
            return null;
        } finally {
            deleteFile("viewer-test");
        }
    }
'@
$code = $code -replace '    protected String takeStartupInvitation\(\) \{\s+return null;\s+\}', $hook
if (!$code.Contains('deleteFile("viewer-test")')) { throw 'Review the test viewer injection point.' }
[IO.File]::WriteAllText($controller, $code)
if ($RelayOnly) {
    $page = "$project/src/main/assets/receiver.js"
    $js = [IO.File]::ReadAllText($page)
    $live = 'new RTCPeerConnection(certificate ?'
    if (!$js.Contains($live)) { throw 'Review test ICE policy hook.' }
    [IO.File]::WriteAllText($page, $js.Replace($live, "phone ? new RTCPeerConnection({iceServers, iceTransportPolicy:'relay'}) : " + $live))
    [IO.File]::WriteAllText("$dir/relay-only",'test fixture')
}
$builder = (Get-Content -LiteralPath "$root/scripts/Build-AndroidProbe.ps1" -Encoding utf8 -Raw).
    Replace('"$PSScriptRoot/Build-AndroidShare.ps1"', '"$PSScriptRoot/../../../scripts/Build-AndroidShare.ps1"').
    Replace("'link', '-I'", "'link', '--rename-manifest-package', 'org.remote.sharingtest', '-I'").
    Replace('$keystore = Join-Path $output.Parent.FullName ''debug.keystore''', '$keystore = Join-Path "$PSScriptRoot/../../android" ''share-test.keystore''')
if (!$builder.Contains('org.remote.sharingtest') -or !$builder.Contains('share-test.keystore')) { throw 'Unrecognized test package builder.' }
[IO.File]::WriteAllText("$tools/Build-AndroidProbe.ps1",$builder)
$apk = & "$tools/Build-AndroidProbe.ps1" -SignalProperties "$dir/test.properties" -IncludeScreenSharing -ShareAbi x86_64
$result = & "$env:ANDROID_HOME/build-tools/35.0.0/aapt.exe" dump badging $apk
if ($LASTEXITCODE -or !($result -match "^package: name='org.remote.sharingtest'") -or !($result -match "^application-debuggable")) { throw 'Wrong APK.' }
Copy-Item -LiteralPath $apk -Destination "$dir/fixture.apk"
go build -trimpath -o "$dir/viewer.exe" ./scripts/fixtures/share-viewer
if ($LASTEXITCODE) { throw 'Test receiver build failed.' }
"Built dedicated sharing fixture."
