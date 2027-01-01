# Build separate, instrumented test binaries. Never add the feedback sampler
# to a release APK or to the installed capture process.
param(
    [string]$Source = (Join-Path $PSScriptRoot '..'),
    [string]$CMake = 'cmake',
    [string]$NvencHeaders = (Join-Path $PSScriptRoot '../out/nvenc-headers'),
    [ValidateRange(1, 2100000000)][int]$VersionCode = 55,
    [ValidateSet('Desktop', 'FullHD', 'Native')][string]$Scene = 'Desktop',
    [switch]$ColorPatch,
    [switch]$ScrollText,
    [switch]$PixelReadback,
    [switch]$FullViewport,
    [switch]$TouchMarkers,
    [switch]$RouteTiming,
    [switch]$EncoderOnly,
    [switch]$AndroidOnly
)
$ErrorActionPreference = 'Stop'
if ($EncoderOnly -and $AndroidOnly) { throw 'Select at least one test component.' }
if ($EncoderOnly -and $TouchMarkers) { throw 'Touch markers require the test APK.' }
if ($ColorPatch -and ($AndroidOnly -or $Scene -ne 'Native')) { throw 'Color patch requires an encoder with -Scene Native.' }
if ($ScrollText -and (!$EncoderOnly -or $Scene -ne 'Native' -or $ColorPatch)) {
    throw 'ScrollText requires -EncoderOnly -Scene Native without ColorPatch.'
}
$root = (Resolve-Path -LiteralPath $Source).Path
$fixture = Join-Path $PSScriptRoot 'fixtures/weak-link'
$lab = New-Item -Type Directory -Path (Join-Path $PSScriptRoot ("../out/feedback-" + [guid]::NewGuid().ToString('N')))
function Set-FixtureText([string]$File, [string]$Needle, [string]$Replacement) {
    $text = [IO.File]::ReadAllText($File)
    if (!$text.Contains($Needle) -or $text.IndexOf($Needle) -ne $text.LastIndexOf($Needle)) {
        throw "Review the feedback probe overlay in $File"
    }
    [IO.File]::WriteAllText($File, $text.Replace($Needle, $Replacement), [Text.UTF8Encoding]::new($false))
}
$encoder = $null
$apk = $null
if (!$AndroidOnly) {
    $native = New-Item -Type Directory -Path (Join-Path $lab.FullName 'native')
    $build = Join-Path $lab.FullName 'build'
    $input = Join-Path $root 'apps/windows-host'
    Copy-Item -Path "$input/*.cpp","$input/*.h","$input/CMakeLists.txt" -Destination $native.FullName
    $cpp = Join-Path $native.FullName 'nvenc_probe.cpp'
    if ($ColorPatch) {
        # Fine red/blue detail, fixed coordinates shared with Test-NvencTextQuality.py.
        Set-FixtureText $cpp '0xff000000 | (level * 0x010101);' '(y >= 96 && y < 352 && x >= 128 && x < 384) ? (ink ? 0xFFEB2A22u : 0xFF116ADAu) : (0xff000000 | (level * 0x010101));'
    }
    if ($Scene -ne 'Native') {
        # At rest, wait one second for further input before idle pacing, like
        # a desktop with a cursor. Scroll text only during seconds 20 to 44.
        $size = if ($Scene -eq 'FullHD') { '1920, 1080' } else { '2560, 1600' }
        Set-FixtureText $cpp 'FrameSize desktopSize = ultraHDRequested' "FrameSize desktopSize = textPattern ? FrameSize{$size} : ultraHDRequested"
        Set-FixtureText $cpp 'idlePattern || mode == Mode::textPatternStream' 'idlePattern || textPattern'
        Set-FixtureText $cpp 'milliseconds(videoCursor ? 1000 : 200)' 'milliseconds((videoCursor || textPattern) ? 1000 : 200)'
        Set-FixtureText $cpp '(motionText && frames % 10 == 0)' '(motionText && frames % 10 == 0 && Clock::now()-start >= std::chrono::seconds(20) && Clock::now()-start < std::chrono::seconds(44))'
    }
    $call = 'if (updated) drawTextPattern(context.Get(), surface, motionText ? (frames / 10 % 2) * 3 : 0);'
    if ($ScrollText) {
        # Distinguish this isolated fixture from an ordinary text stream.
        Set-FixtureText $cpp 'std::cout.write("RMA7", 4)' 'std::cout.write("RMS7", 4)'
        Set-FixtureText $cpp 'bool haveDesktop = false;' 'ComPtr<ID3D11Texture2D> scrollBase; bool haveDesktop = false;'
        Set-FixtureText $cpp $call ([IO.File]::ReadAllText((Join-Path $fixture 'scroll_text.inc')))
    } else {
        $header = [IO.File]::ReadAllText((Join-Path $fixture 'marker.h'))
        # In the isolated pipe, the high nibble of the size word carries the
        # actual marker rendered into this access unit. Strip before validation.
        Set-FixtureText $cpp 'void writeAccessUnit(' 'unsigned feedbackCode = 0; void writeAccessUnit('
        Set-FixtureText $cpp 'writeWord(bytes);' 'writeWord(bytes | (feedbackCode << 28));'
        Set-FixtureText $cpp 'void drawTextPattern(' ($header + ([char]10) + 'void drawTextPattern(')
        Set-FixtureText $cpp $call ($call + ' static FeedbackMarker marker; if (motionText && marker.marker) { updated |= marker.draw(context.Get(), surface, updated); feedbackCode = marker.previous; }')
    }
    $fixtures = (Resolve-Path "$PSScriptRoot/fixtures").Path.Replace('\', '/')
    $cmakeFile = Join-Path $native.FullName 'CMakeLists.txt'
    foreach ($sourceName in 'mouseless_desktop.cpp', 'desktop_stream.cpp') {
        Set-FixtureText $cmakeFile "../../scripts/fixtures/$sourceName" ('"' + $fixtures + '/' + $sourceName + '"')
    }
    & $CMake -S $native.FullName -B $build -G 'Visual Studio 17 2022' -A x64 "-DREMOTE_NVENC_INCLUDE_DIR=$NvencHeaders" | Out-Host
    if ($LASTEXITCODE) { throw 'Could not configure the isolated encoder build.' }
    & $CMake --build $build --config Release --target remote-nvenc-probe | Out-Host
    if ($LASTEXITCODE) { throw 'Could not build the isolated encoder.' }
    $encoder = Join-Path $build 'Release/remote-nvenc-probe.exe'
}
if (!$EncoderOnly) {
    $staging = New-Item -Type Directory -Path (Join-Path $lab.FullName 'apps/android-controller')
    Copy-Item -LiteralPath "$root/apps/android-controller/src" -Destination $staging.FullName -Recurse
    $bridge = Join-Path $staging.FullName 'src/main/java/org/remote/probe/ControllerActivity.java'
    $testVersion = '0.1-feedback-test'
    if ($TouchMarkers) {
        # Select absolute touch before the first frame in the test APK only.
        # UIAutomator can take longer than the entire first bandwidth drop.
        $connect = 'receiver.evaluateJavascript("window.connectReceiver('
        Set-FixtureText $bridge $connect ('mouseMode = false; ' + $connect)
        $testVersion = '0.1-touch-feedback'
    }
    Set-FixtureText $bridge 'private final class ReceiverBridge {' @'
private final class ReceiverBridge {
    @JavascriptInterface public void testRouteTiming(String data) {
        if (data != null && data.length() <= 480 && data.matches("[a-z0-9=,]+")) {
            android.util.Log.i("RemoteRoute", data);
        }
    }
    @JavascriptInterface public void testRepair(int mode, int incoming, int discarded, int nack) {
        android.util.Log.i("RemoteRepair", mode + " " + incoming + " " + discarded + " " + nack);
    }
    @JavascriptInterface public void testVideoFormats(boolean high, boolean hevc, boolean av1, boolean fec) {
        android.util.Log.i("RemoteLab", "WebRTC high=" + high + " hevc=" + hevc + " av1=" + av1 + " fec=" + fec);
    }
    @JavascriptInterface public void testStamp(double stamp, double at) {
        if (stamp >= 0 && stamp <= 4294967295L && Double.isFinite(at)) {
            android.util.Log.i("RemoteMarker", "4 " + Math.round(stamp) + " " + Math.round(at));
        }
    }
    @JavascriptInterface public void testMarker(int kind, int code, double sample) {
        if ((kind >= 0 && kind <= 3 || kind >= 5 && kind <= 7) && code >= 0 && code < 16 && Double.isFinite(sample)) {
            android.util.Log.i("RemoteMarker", kind + " " + code + " " + Math.round(sample));
        }
    }
'@
    $receiver = Join-Path $staging.FullName 'src/main/assets/receiver.js'
    $inputScript = Join-Path $staging.FullName 'src/main/assets/desktop-input.js'
    # The legacy controller has no operation timing. Record a duration
    # only for a cursor packet already matched by the product logic.
    $clickReply = 'clickReplies.push({ at, ms: Math.round(ms) });'
    if ([IO.File]::ReadAllText($inputScript).Contains($clickReply)) {
        Set-FixtureText $inputScript $clickReply ($clickReply + ' RemoteLink.testMarker(6, 0, ms);')
    }
    $picture = 'sample.row.ms = Math.round(ms);'
    if ([IO.File]::ReadAllText($inputScript).Contains($picture)) {
        Set-FixtureText $inputScript $picture ('{ ' + $picture + ' RemoteLink.testMarker(7, sample.row.exact ? 1 : 0, ms); }')
    }
    if ($RouteTiming) {
        $handoff = Join-Path $staging.FullName 'src/main/assets/handoff.js'
        # Keep measurements in the renderer's clock. One bridge call after
        # recovery avoids a round trip to Java in the middle of each step.
        Set-FixtureText $handoff 'if (receiver.input.active) receiver.input.release();' 'testRouteTime("commit"); if (receiver.input.active) receiver.input.release();'
        Set-FixtureText $handoff "if (!sendSession(path.control, 'path/commit/'" "testRouteTime('released'); if (!sendSession(path.control, 'path/commit/'"
        Set-FixtureText $handoff 'path.committing = true;' 'path.committing = true; testRouteTime("sent");'
        Set-FixtureText $receiver 'receiver.playoutSample = null;' 'receiver.playoutSample = null; testRouteTime("mute");'
        Set-FixtureText $receiver 'receiver.input.transport(false);' 'testRouteTime("suspending"); receiver.input.transport(false); testRouteTime("suspended");'
        Set-FixtureText $receiver 'receiver.files.pause();' 'testRouteTime("files"); receiver.files.pause(); testRouteTime("paused");'
        Set-FixtureText $handoff 'holdReceiver(receiver, false);' 'holdReceiver(receiver, false); testRouteTime("held");'
        Set-FixtureText $handoff 'const previous = receiver.peer;' 'testRouteTime("active"); const previous = receiver.peer;'
        Set-FixtureText $handoff 'receiver.bindActivePeer(path.peer);' 'receiver.bindActivePeer(path.peer); testRouteTime("bound");'
        if ([IO.File]::ReadAllText($handoff).Contains('receiver.input.handoffSync(path.inputSync);')) {
            Set-FixtureText $handoff 'receiver.input.handoffSync(path.inputSync);' '{ receiver.input.handoffSync(path.inputSync); testRouteTime("sync"); }'
            Set-FixtureText $inputScript 'acceptSync(event.data);' 'testRouteTime("ordinary"); acceptSync(event.data);'
        }
        Set-FixtureText $handoff 'if (!sendSession(receiver.control, ''path/ack/''' 'testRouteTime("ack"); if (!sendSession(receiver.control, ''path/ack/'''
        Set-FixtureText $handoff 'previous.close();' 'testRouteTime("close"); previous.close(); testRouteTime("closed");'
        Set-FixtureText $receiver 'receiver.probeSequence = sequence;' 'receiver.probeSequence = sequence; if (routeSample?.log.has("ack")) testRouteTime("pulse");'
        Set-FixtureText $receiver 'pending.visible = true;' '{pending.visible = true; testRouteTime("visible");}'
        Set-FixtureText $receiver 'receiver.input.transport(true);' 'receiver.input.transport(true); testRouteTime("input");'
        Set-FixtureText $inputScript "if (event.data === 'enabled') {" "if (event.data === 'enabled') { testRouteTime('enabled');"
        Add-Content -LiteralPath $handoff -Encoding UTF8 -Value @'

let routeSample;
function testRouteTime(stage) {
    const t = performance.now();
    if (stage === 'commit') {
        const sample = routeSample = { start: t, log: new Map() };
        setTimeout(() => {
            RemoteLink.testRouteTiming([...sample.log].map(([name, ms]) => name + '=' + ms).join(','));
            if (sample === routeSample) routeSample = null;
        }, 3200);
    }
    if (routeSample && !routeSample.log.has(stage)) routeSample.log.set(stage, Math.round(t - routeSample.start));
}
'@
    }
    if ($FullViewport) {
        # Isolate encoder/transport stress from the emulator's small display.
        Set-FixtureText $receiver 'receiver.viewportSupported = true;' 'receiver.viewportSupported = false;'
    }
    $sampler = if ($PixelReadback) { 'marker.js' } else { 'stamps.js' }
    Add-Content -LiteralPath $receiver -Encoding UTF8 -Value ([Environment]::NewLine + ';' +
        [IO.File]::ReadAllText((Join-Path $fixture $sampler)))
    $tools = New-Item -Type Directory -Path (Join-Path $lab.FullName 'scripts')
    $builder = Join-Path $tools.FullName 'Build-AndroidProbe.ps1'
    Copy-Item -LiteralPath "$PSScriptRoot/Build-AndroidProbe.ps1" -Destination $builder
    Set-FixtureText $builder '$keystore = Join-Path $output.Parent.FullName' '$keystore = Join-Path "$PSScriptRoot/../../android"'
    $apk = & $builder -VersionCode $VersionCode -VersionName $testVersion
}
[pscustomobject]@{ Encoder = $encoder; Apk = $apk }
