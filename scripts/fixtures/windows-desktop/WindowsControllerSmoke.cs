using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Reflection;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;
using Microsoft.Web.WebView2.Wpf;

namespace Romate.Desktop
{
    internal static class WindowsControllerSmoke
    {
        private static readonly JavaScriptSerializer Json = new JavaScriptSerializer();

        internal static int Run(string program)
        {
            var values = Json.Deserialize<Dictionary<string, object>>(Console.ReadLine());
            string turn = values.ContainsKey("turn") ? (string)values["turn"] : "";
            var app = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
            var owner = new Window { Width = 100, Height = 100, ShowInTaskbar = false };
            owner.Show();
            owner.Hide();
            var controller = new ControllerWindow(owner, program, (string)values["signal"], (string)values["certificate"],
                (string)values["profile"], null, "", () => !values.ContainsKey("mute"));
            controller.WindowStartupLocation = WindowStartupLocation.Manual;
            controller.Left = 16; controller.Top = 16; controller.Width = 800; controller.Height = 540;
            var code = Field<TextBox>(controller, "codeInput");
            var password = Field<PasswordBox>(controller, "password");
            var status = Field<TextBlock>(controller, "status");
            var traffic = Field<TextBlock>(controller, "trafficStatus");
            string profile = (string)values["profile"];
            var browser = Field<WebView2>(controller, "browser");
            var settings = Field<System.Windows.Controls.Primitives.ToggleButton>(controller, "settings");
            var startup = new System.Diagnostics.Stopwatch();
            if (values.ContainsKey("measure") && (bool)values["measure"]) {
                browser.CoreWebView2InitializationCompleted += delegate {
                    Console.WriteLine("WebView2 initialized at {0} ms.", startup.ElapsedMilliseconds);
                };
                browser.NavigationCompleted += delegate {
                    Console.WriteLine("Receiver page ready at {0} ms.", startup.ElapsedMilliseconds);
                };
                bool visible = false, offered = false, queued = false;
                MonitorStartup(controller, delegate {
                    if (!queued && Field<object>(controller, "pendingCandidates") != null) {
                        queued = true;
                        Console.WriteLine("Candidate configuration pending page at {0} ms.", startup.ElapsedMilliseconds);
                    }
                    if (!visible && browser.IsVisible) {
                        visible = true;
                        Console.WriteLine("Passed candidate configuration to receiver at {0} ms.", startup.ElapsedMilliseconds);
                    }
                    if (!offered && status.Text.Contains("正在等待 Windows")) {
                        offered = true;
                        Console.WriteLine("Sent offer at {0} ms.", startup.ElapsedMilliseconds);
                    }
                    return Field<bool>(controller, "sharing") || startup.ElapsedMilliseconds >= 15000;
                });
            }
            controller.ConnectedDevice += delegate {
                Console.WriteLine("Start to first video report: {0} ms.", startup.ElapsedMilliseconds);
            };
            Exception failure = null;
            var deadline = DateTime.UtcNow.AddSeconds(45);
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(200) };
            controller.Closed += delegate {
                if (failure == null) {
                    try {
                        var history = Json.Deserialize<List<TrafficHistory.Record>>(File.ReadAllText(Path.Combine(profile, "traffic-history.json")));
                        if (history.Count == 0 || history[0].Bytes <= 0 || (history[0].RelayBytes > 0) != (turn != "") || history[0].Sharing)
                            throw new InvalidOperationException("Windows saved inconsistent direct or TURN controller traffic.");
                    } catch (Exception error) { failure = error; }
                }
                app.Shutdown(failure == null ? 0 : 1);
            };
            timer.Tick += async delegate {
                if (DateTime.UtcNow > deadline) {
                    failure = new InvalidOperationException("Windows receiver timed out: " + status.Text);
                    timer.Stop(); controller.Close(); return;
                }
                if ((!status.Text.StartsWith("键鼠控制") && !status.Text.StartsWith("仅观看")) || !status.Text.Contains(" FPS")) return;
                string faults = values.ContainsKey("faults") ? (string)values["faults"] : "";
                if (faults.Length != 0 && (ReadLiveLog(faults) != "NMC" || !status.Text.StartsWith("键鼠控制"))) return;
                timer.Stop();
                bool viewing = values.ContainsKey("viewOnly") && (bool)values["viewOnly"];
                bool inputExpected = !viewing;
                try {
                    if (status.Text.StartsWith("键鼠控制") != inputExpected || !status.Text.Contains((string)values["route"]))
                        throw new InvalidOperationException("Unexpected Windows session authorization or path: " + status.Text);
                    if (traffic.Visibility != Visibility.Visible || traffic.Text.Contains("—") || !traffic.Text.EndsWith("服务器≈0 B"))
                        throw new InvalidOperationException("Unreported Windows direct traffic: " + traffic.Text);
                    Console.WriteLine("Windows decoded video and showed the authorized scope and ICE route.");
                    var privacy = Field<Button>(controller, "privacy");
                    if (viewing && privacy.Visibility != Visibility.Collapsed)
                        throw new InvalidOperationException("A view-only controller offered a privacy request.");
                    bool testPrivacy = values.ContainsKey("privacy") && (bool)values["privacy"];
                    if (testPrivacy) {
                        settings.IsChecked = true;
                        controller.UpdateLayout();
                        await CheckPrivacy(controller, privacy, false);
                        privacy.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        await CheckPrivacy(controller, privacy, true);
                    }
                    if (values.ContainsKey("restart") && (bool)values["restart"]) {
                        await VerifyRestart(browser, turn != "");
                        string route = turn == "" ? "直连 UDP" : "中继 " + turn.ToUpperInvariant();
                        for (int i = 0; i < 60 && !status.Text.Contains(route); i++) await Task.Delay(100);
                        if (!status.Text.Contains(route) || (turn != "" && traffic.Text.EndsWith("服务器≈0 B")))
                            throw new InvalidOperationException("Unexpected route after restart: " + status.Text);
                        Console.WriteLine("Windows resumed on " + route + ".");
                    }
                    if (testPrivacy) {
                        await CheckPrivacy(controller, privacy, true);
                        privacy.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        await CheckPrivacy(controller, privacy, false);
                        settings.IsChecked = false;
                        controller.UpdateLayout();
                        Console.WriteLine("Windows session settings confirmed privacy on and off.");
                    }
                    if (values.ContainsKey("audio") && (bool)values["audio"]) {
                        var sound = Field<CheckBox>(controller, "sound");
                        settings.IsChecked = true;
                        controller.UpdateLayout();
                        if (!settings.IsEnabled || !sound.IsVisible)
                            throw new InvalidOperationException("Session settings did not expose the playback switch.");
                        bool shouldPlay = !viewing && !values.ContainsKey("mute");
                        if (sound.IsEnabled == viewing || (sound.IsChecked == true) != shouldPlay)
                            throw new InvalidOperationException("Unexpected Windows audio grant or switch state.");
                        string playing = await browser.ExecuteScriptAsync(
                            "(() => { const v = document.querySelector('video'); return !v.muted && !v.paused; })()");
                        if ((playing == "true") != shouldPlay)
                            throw new InvalidOperationException("Windows player did not apply the audio preference.");
                        if (shouldPlay) {
                            sound.IsChecked = false;
                            for (int i = 0; i < 20 && await browser.ExecuteScriptAsync("document.querySelector('video').muted") != "true"; i++)
                                await System.Threading.Tasks.Task.Delay(50);
                            if (await browser.ExecuteScriptAsync("document.querySelector('video').muted") != "true")
                                throw new InvalidOperationException("Disabling playback in the sidebar did not mute the receiver.");
                        }
                        settings.IsChecked = false;
                        controller.UpdateLayout();
                        Console.WriteLine("Windows receiver applied the approved playback preference.");
                    }
                    if (values.ContainsKey("freeze") && (bool)values["freeze"]) {
                        await browser.ExecuteScriptAsync(@"window.afterFreeze = false; (async () => {
                            const sample = async () => [...(await session.peer.getStats()).values()].find(
                                x => x.type === 'inbound-rtp' && x.kind === 'video')?.framesDecoded || 0;
                            const first = await sample();
                            for (let i = 0; i < 36; i++) {
                                await new Promise(resolve => setTimeout(resolve, 300));
                                if (await sample() > Math.max(first + 2, 5)) { window.afterFreeze = true; return; }
                            }
                        })()");
                        for (int i = 0; i < 48 && await browser.ExecuteScriptAsync("window.afterFreeze") != "true"; i++)
                            await Task.Delay(250);
                        if (await browser.ExecuteScriptAsync("window.afterFreeze") != "true")
                            throw new InvalidOperationException("Only the first frame decoded.");
                        Console.WriteLine("The same WebView2 session decoded new frames after the first capture process stalled.");
                    }
                    bool uhd120 = values.ContainsKey("uhd120") && (bool)values["uhd120"];
                    if (uhd120 || (inputExpected && values.ContainsKey("x"))) {
                        settings.IsChecked = true;
                        var fps = Field<ComboBox>(controller, "fpsChoice");
                        var rate = Field<ComboBox>(controller, "rateChoice");
                        var size = Field<ComboBox>(controller, "resolutionChoice");
                        if (!fps.IsEnabled || !rate.IsEnabled || !size.IsEnabled)
                            throw new InvalidOperationException("Session settings did not expose the negotiated video choices.");
                        bool supports60 = await browser.ExecuteScriptAsync("session.qualityTiers.includes('4')") == "true";
                        bool supports120 = await browser.ExecuteScriptAsync("session.qualityTiers.includes('3')") == "true";
                        string fpsMode = supports120 ? "3" : supports60 ? "4" : "2";
                        size.SelectedValue = "2";
                        rate.SelectedValue = "2";
                        fps.SelectedValue = fpsMode;
                        // The selection can be echoed before a slower MFT has produced the new IDR.
                        // Wait for its actual size and the display boundary before injecting any input.
                        string selected = "session.videoSettings?.fps === '" + fpsMode +
                            "' && session.videoSettings?.rate === '2' && session.resolutionMode === '2'" +
                            " && session.appliedResolution?.tier === '2' && !session.displayWaiting" +
                            " && screenVideo.videoWidth === session.appliedResolution.width" +
                            " && screenVideo.videoHeight === session.appliedResolution.height";
                        for (int i = 0; i < 100 && await browser.ExecuteScriptAsync(selected) != "true"; i++)
                            await Task.Delay(100);
                        if (await browser.ExecuteScriptAsync(selected) != "true")
                            throw new InvalidOperationException("Windows sidebar choices were not acknowledged: " +
                                await browser.ExecuteScriptAsync("[session.qualityTiers,session.videoSettings,session.resolutionMode,session.appliedResolution,session.displayWaiting,screenVideo.videoWidth,screenVideo.videoHeight]"));
                        Console.WriteLine("Windows sidebar selected the highest resolution, clear quality and {0} FPS.", supports120 ? 120 : supports60 ? 60 : 30);
                        Console.WriteLine("Windows decoder offer and decoded size: " + await browser.ExecuteScriptAsync(
                            "[session.ultraHD120, session.ultraHD60, document.querySelector('video').videoWidth, document.querySelector('video').videoHeight]"));
                        settings.IsChecked = false;
                        controller.UpdateLayout();
                        if (uhd120) {
                            await browser.ExecuteScriptAsync(@"window.uhdMeasurement = null; (async () => {
                              const video = document.querySelector('video');
                              const sample = async () => [...(await session.peer.getStats()).values()].find(
                                x => x.type === 'inbound-rtp' && x.kind === 'video' && x.framesDecoded);
                              const first = await sample();
                              await new Promise(resolve => setTimeout(resolve, 3000));
                              const last = await sample();
                              window.uhdMeasurement = [video.videoWidth, video.videoHeight, ((last.framesDecoded - first.framesDecoded) * 1000) /
                                (last.timestamp - first.timestamp)];
                            })()");
                            string metrics = "null";
                            for (int i = 0; i < 50 && metrics == "null"; i++) {
                                await Task.Delay(100);
                                metrics = await browser.ExecuteScriptAsync("window.uhdMeasurement");
                            }
                            var measured = Json.Deserialize<List<double>>(metrics);
                            if (measured == null || measured.Count != 3) throw new InvalidOperationException("No WebRTC decode samples.");
                            if (!supports120 || measured[0] != 3840 || measured[1] != 2160 || measured[2] < 1)
                                throw new InvalidOperationException("No decoded 4K120 session: " + metrics);
                            Console.WriteLine("WebView2 decoded 3840x2160 at {0:F1} FPS with 120 FPS selected.", measured[2]);
                        }
                    }
                    if (viewing && values.ContainsKey("observe"))
                        await ObserveVideo(browser, Convert.ToInt32(values["observe"], CultureInfo.InvariantCulture));
                    if (inputExpected && values.ContainsKey("x")) {
                        int x = Convert.ToInt32(values["x"], CultureInfo.InvariantCulture);
                        int y = Convert.ToInt32(values["y"], CultureInfo.InvariantCulture);
                        int width = Convert.ToInt32(values["width"], CultureInfo.InvariantCulture);
                        int height = Convert.ToInt32(values["height"], CultureInfo.InvariantCulture);
                        await VerifyInput(browser, x, y, width, height, (string)values["events"], values.ContainsKey("measure") && (bool)values["measure"]);
                        Console.WriteLine("Windows viewer sent a click and typed into the dedicated Windows editor.");
                    }
                } catch (Exception error) { failure = error; }
                controller.Close();
            };
            controller.ContentRendered += delegate {
                code.Text = (string)values["code"];
                password.Password = values.ContainsKey("password") ? (string)values["password"] : "";
                bool automatic = values.ContainsKey("automatic") && (bool)values["automatic"];
                bool request = values.ContainsKey("approval") && (bool)values["approval"];
                startup.Start();
                typeof(ControllerWindow).GetMethod("Start", BindingFlags.NonPublic | BindingFlags.Instance)
                    .Invoke(controller, new object[] { automatic, request });
                timer.Start();
            };
            controller.Show();
            var result = app.Run();
            if (failure != null) Console.Error.WriteLine(failure.Message);
            return result;
        }

        private static T Field<T>(ControllerWindow controller, string name)
        {
            return (T)typeof(ControllerWindow).GetField(name, BindingFlags.NonPublic | BindingFlags.Instance).GetValue(controller);
        }

        private static void MonitorStartup(ControllerWindow controller, Func<bool> sample)
        {
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(40) };
            timer.Tick += delegate { if (sample()) timer.Stop(); };
            controller.Closed += delegate { timer.Stop(); };
            timer.Start();
        }

        private static async Task VerifyInput(WebView2 browser, int x, int y, int width, int height, string events, bool measure)
        {
            string first = ReadLiveLog(events).Split('\n')[0].TrimEnd('\r');
            if (!first.StartsWith("window ", StringComparison.Ordinal))
                throw new InvalidOperationException("Missing test editor window.");
            var editor = new IntPtr(Int64.Parse(first.Substring(7), CultureInfo.InvariantCulture));
            // WebView2 applies dock layout changes asynchronously. Wait for its viewport and input grant together.
            string ready = String.Format(CultureInfo.InvariantCulture,
                "session.input.active && Math.abs(window.innerWidth - {0}) < 2", browser.ActualWidth);
            for (int i = 0; i < 80; i++) {
                if (await browser.ExecuteScriptAsync(ready) == "true") break;
                if (i == 79) throw new InvalidOperationException("Input or the WebView2 viewport did not resume after closing settings.");
                await Task.Delay(100);
            }
            string expression = String.Format(CultureInfo.InvariantCulture, @"(() => {{
                const v = document.querySelector('video'), b = v.getBoundingClientRect();
                const s = Math.min(b.width / v.videoWidth,b.height / v.videoHeight);
                const w = v.videoWidth*s,h = v.videoHeight*s;
                return [b.left+(b.width-w)/2+({0}/{2})*w,b.top+(b.height-h)/2+({1}/{3})*h];
            }})()", x, y, width, height);
            var local = Json.Deserialize<double[]>(await browser.ExecuteScriptAsync(expression));
            CheckEditor(editor, x, y, false);
            CheckEditor(editor, x + 96, y, false);
            await VerifyVideoCursor(browser, local, x, y, width, height, measure, editor);
            if (measure) await MeasureMotion(browser, local, width);
            foreach (string type in new[] { "mouseMoved", "mousePressed", "mouseReleased" }) {
                if (type == "mousePressed") CheckEditor(editor, x, y, false);
                await browser.CoreWebView2.CallDevToolsProtocolMethodAsync("Input.dispatchMouseEvent",
                    Json.Serialize(new { type, x = local[0], y = local[1], button = type == "mouseMoved" ? "none" : "left", clickCount = 1 }));
            }
            await AwaitEvent(events, "left-up");
            CheckEditor(editor, x, y, true);
            await browser.ExecuteScriptAsync(@"for (const character of 'romate-smoke') {
                const video = document.querySelector('video');
                const code = character === '-' ? 'Minus' : 'Key' + character.toUpperCase();
                for (const type of ['keydown','keyup']) video.dispatchEvent(new KeyboardEvent(type, { code, key: character, bubbles: true }));
            } ");
            await AwaitEvent(events, "expected-text");
        }

        private static async Task VerifyRestart(WebView2 browser, bool requireRelay)
        {
            for (int i = 0; i < 50 && await browser.ExecuteScriptAsync("session.canRestart && session.input.active") != "true"; i++)
                await Task.Delay(100);
            // Drop only probe replies in this WebView. A first restart always
            // checks direct again. Keep the outage through that first answer
            // for the TURN cases; do not override the real ICE configuration.
            string started = await browser.ExecuteScriptAsync(@"(() => {
                if (!session.canRestart || !session.input.active) return false;
                window.originalSession = session;
                window.originalRound = session.nextRound;
                const resumeRound = originalRound + " + (requireRelay ? "2" : "1") + @";
                const handle = receiveProbe;
                receiveProbe = (receiver, channel, message) => {
                    if (receiver === originalSession && receiver.nextRound < resumeRound &&
                        typeof message === 'string' && message.startsWith('probe/')) return true;
                    if (receiver.nextRound >= resumeRound) receiveProbe = handle;
                    return handle(receiver, channel, message);
                };
                return true;
            })()");
            if (started != "true") throw new InvalidOperationException("Windows could not arm ICE restart.");
            bool suspended = false;
            var timer = System.Diagnostics.Stopwatch.StartNew();
            while (timer.ElapsedMilliseconds < 24000) {
                string result = await browser.ExecuteScriptAsync(@"(() => {
                    if (!session || session !== originalSession) return -1;
                    if (session.recovering) return session.input.active ? -1 : 1;
                    return session.nextRound > originalRound && session.input.active ? 2 : 0;
                })()");
                if (result == "-1") throw new InvalidOperationException("Lost session identity or failed to fence input.");
                if (result == "1") suspended = true;
                if (result == "2" && suspended) {
                    Console.WriteLine("Original Windows session resumed after ICE restart and input synchronization in {0} ms.", timer.ElapsedMilliseconds);
                    return;
                }
                await Task.Delay(100);
            }
            throw new InvalidOperationException("Windows did not restore its approved session after heartbeat loss.");
        }

        private static async Task MeasureMotion(WebView2 browser, double[] local, int width)
        {
            double scale = Json.Deserialize<double>(await browser.ExecuteScriptAsync(String.Format(CultureInfo.InvariantCulture,
                "Math.min(screenVideo.clientWidth / screenVideo.videoWidth, screenVideo.clientHeight / screenVideo.videoHeight) * screenVideo.videoWidth / {0}", width)));
            await browser.ExecuteScriptAsync(@"window.motion = null; (async () => {
                const sample = async () => [...(await session.peer.getStats()).values()].find(
                    x => x.type === 'inbound-rtp' && x.kind === 'video' && x.framesDecoded);
                const a = await sample();
                await new Promise(resolve => setTimeout(resolve, 5000));
                const b = await sample();
                const d = field => b[field] - a[field];
                const frames = d('framesDecoded');
                window.motion = [screenVideo.videoWidth, screenVideo.videoHeight, 1000 * frames / d('timestamp'),
                    d('framesDropped'), 1000 * d('totalDecodeTime') / frames,
                    1000 * d('jitterBufferDelay') / d('jitterBufferEmittedCount')];
            })()");
            var elapsed = System.Diagnostics.Stopwatch.StartNew();
            while (elapsed.ElapsedMilliseconds < 5250) {
                double offset = (48 + 48 * Math.Sin(elapsed.Elapsed.TotalSeconds * 8)) * scale;
                await browser.CoreWebView2.CallDevToolsProtocolMethodAsync("Input.dispatchMouseEvent",
                    Json.Serialize(new { type = "mouseMoved", x = local[0] + offset, y = local[1] }));
                await Task.Delay(8);
            }
            string metrics = await browser.ExecuteScriptAsync("window.motion");
            var measured = Json.Deserialize<List<double>>(metrics);
            if (measured == null || measured.Count != 6 || measured[2] < 1)
                throw new InvalidOperationException("No WebRTC motion samples: " + metrics);
            Console.WriteLine("Motion {0}x{1} over 5 s: {2:F1} decoded FPS, {3} dropped, {4:F2} ms decode, {5:F2} ms jitter buffer.",
                measured[0], measured[1], measured[2], measured[3], measured[4], measured[5]);
        }

        private static async Task ObserveVideo(WebView2 browser, int seconds)
        {
            if (seconds <= 0) return;
            if (seconds > 600) throw new ArgumentOutOfRangeException("seconds");
            await browser.ExecuteScriptAsync(@"window.observation = null; window.decodeLog = []; (async () => {
                const peer = session.peer;
                const sample = async () => [...(await peer.getStats()).values()].find(
                    x => x.type === 'inbound-rtp' && x.kind === 'video' && x.framesDecoded);
                const a = await sample();
                let b = a, lowest = Infinity, ordinal = 0;
                while (b.timestamp - a.timestamp < " + seconds * 1000 + @") {
                    await new Promise(resolve => setTimeout(resolve, 1000));
                    const c = await sample();
                    if (session?.peer !== peer || session.input.active || c?.id !== a.id ||
                        peer.connectionState !== 'connected') {
                        window.decodeLog.push(['peer or permission changed', peer.connectionState, !!session?.input.active]);
                        window.observation = []; return;
                    }
                    if (++ordinal % 20 === 0 || c.framesDecoded - b.framesDecoded < 2)
                        window.decodeLog.push([ordinal, c.timestamp - b.timestamp, c.framesDecoded, c.framesDecoded - b.framesDecoded,
                            c.framesReceived - b.framesReceived, c.packetsReceived - b.packetsReceived, c.packetsLost - b.packetsLost,
                            c.keyFramesDecoded, c.framesDropped, c.freezeCount, c.decoderImplementation]);
                    lowest = Math.min(lowest, 1000 * (c.framesDecoded - b.framesDecoded) / (c.timestamp - b.timestamp));
                    b = c;
                }
                window.observation = [screenVideo.videoWidth, screenVideo.videoHeight,
                    (b.framesDecoded - a.framesDecoded) * 1000 / (b.timestamp - a.timestamp),
                    lowest, b.framesDropped - a.framesDropped];
            })().catch(e => { window.decodeLog.push([e.name]); window.observation = []; })");
            var until = DateTime.UtcNow.AddSeconds(seconds + 6);
            while (DateTime.UtcNow < until) {
                await Task.Delay(500);
                string progress = await browser.ExecuteScriptAsync("window.decodeLog.splice(0)");
                if (progress != "[]") Console.WriteLine("Decode checkpoints: " + progress);
                string metrics = await browser.ExecuteScriptAsync("window.observation");
                if (metrics == "null") continue;
                var measured = Json.Deserialize<List<double>>(metrics);
                if (measured == null || measured.Count != 5 || measured[3] <= 0)
                    throw new InvalidOperationException("Lost continuous video or view-only scope: " + metrics);
                Console.WriteLine("Continuous view-only {0}x{1}, {2} s: {3:F1} FPS, minimum one-second window {4:F1} FPS, {5} dropped.",
                    measured[0], measured[1], seconds, measured[2], measured[3], measured[4]);
                return;
            }
            throw new InvalidOperationException("View-only observation timed out.");
        }

        private static Task<double> PointerArrival(System.Diagnostics.Stopwatch clock, int x, int y)
        {
            // The WPF dispatcher and Task.Delay(1) can add an entire scheduler
            // tick after the movement. Only the opt-in, 24-move test polls here.
            return Task.Run(() => {
                NativePoint position;
                while (clock.ElapsedMilliseconds < 2000) {
                    if (GetPhysicalCursorPos(out position) && Math.Abs(position.X - x) <= 8 && Math.Abs(position.Y - y) <= 8)
                        return clock.Elapsed.TotalMilliseconds;
                    if (clock.ElapsedMilliseconds < 12) System.Threading.Thread.SpinWait(320);
                    else System.Threading.Thread.Sleep(1);
                }
                return -1.0;
            });
        }

        private static async Task VerifyVideoCursor(WebView2 browser, double[] local, int x, int y, int width, int height,
                                                    bool measure, IntPtr editor)
        {
            // Both locations are inside the empty target editor. Sample the decoded video, excluding local UI cursors.
            double scale = Json.Deserialize<double>(await browser.ExecuteScriptAsync(String.Format(CultureInfo.InvariantCulture,
                "Math.min(screenVideo.clientWidth / screenVideo.videoWidth, screenVideo.clientHeight / screenVideo.videoHeight) * screenVideo.videoWidth / {0}", width)));
            string sample = String.Format(CultureInfo.InvariantCulture, @"(() => {{
                const video = document.querySelector('video'), c = document.createElement('canvas');
                c.width = c.height = 40;
                const ctx = c.getContext('2d', {{willReadFrequently:true}});
                return [0, 96].map(dx => {{
                    ctx.drawImage(video, Math.round(({0}+dx)*video.videoWidth/{2})-18,
                        Math.round({1}*video.videoHeight/{3})-18,40,40,0,0,40,40);
                    const p = ctx.getImageData(0,0,40,40).data;
                    let low=255, high=0;
                    for (let i=0; i<p.length; i+=4) {{ low=Math.min(low,p[i]); high=Math.max(high,p[i]); }}
                    return high-low;
                }});
            }})()", x, y, width, height);
            var arrivals = new List<double>();
            var returned = new List<double>();
            var presented = new List<double>();
            if (measure) {
                // Time the video in the same browser clock as pointer dispatch.
                // Reading the pixels and polling via WPF can add substantial latency.
                string armed = await browser.ExecuteScriptAsync(@"(() => {
                    const video = document.querySelector('video');
                    if (typeof video.requestVideoFrameCallback !== 'function') return false;
                    window.armCursorSample = point => {
                        window.cursorSample = null;
                        video.addEventListener('pointermove', () => {
                            const start = performance.now();
                            function check(now) {
                                const contrast = " + sample + @";
                                if (contrast[point] >= 80 && contrast[1-point] <= 40)
                                    window.cursorSample = [now - start, ...contrast];
                                else if (now - start < 4500) video.requestVideoFrameCallback(check);
                            }
                            video.requestVideoFrameCallback(check);
                        }, { once: true });
                    };
                    return true;
                })()");
                if (armed != "true") throw new InvalidOperationException("The measurement requires a WebView2 video frame callback.");
            }
            for (int i = 0; i < (measure ? 26 : 2); i++) {
                int point = i % 2;
                int target = x + point * 96;
                if (i >= 2) await browser.ExecuteScriptAsync("window.armCursorSample(" + point + ")");
                CheckEditor(editor, target, y, false);
                var clock = System.Diagnostics.Stopwatch.StartNew();
                var arrival = i >= 2 ? PointerArrival(clock, target, y) : null;
                await browser.CoreWebView2.CallDevToolsProtocolMethodAsync("Input.dispatchMouseEvent",
                    Json.Serialize(new { type = "mouseMoved", x = local[0] + point * 96 * scale, y = local[1] }));
                if (arrival != null) {
                    double elapsed = await arrival;
                    if (elapsed < 0) throw new InvalidOperationException("The host pointer did not move.");
                    arrivals.Add(elapsed);
                }
                var until = DateTime.UtcNow.AddSeconds(5);
                while (true) {
                    var contrast = i < 2 ? Json.Deserialize<int[]>(await browser.ExecuteScriptAsync(sample)) : null;
                    if (contrast != null && contrast[point] >= 80 && contrast[1-point] <= 40) break;
                    if (i >= 2) {
                        var result = Json.Deserialize<double[]>(await browser.ExecuteScriptAsync("window.cursorSample"));
                        if (result != null && result.Length == 3 && result[0] >= 0 &&
                            result[1+point] >= 80 && result[2-point] <= 40) {
                            presented.Add(result[0]);
                            break;
                        }
                    }
                    if (DateTime.UtcNow >= until) {
                        if (contrast == null) contrast = Json.Deserialize<int[]>(await browser.ExecuteScriptAsync(sample));
                        NativePoint pos;
                        GetPhysicalCursorPos(out pos);
                        throw new InvalidOperationException("Missing or stale remote Windows cursor in WebView2: " +
                            String.Join(",", contrast) + "; native=" + pos.X + "," + pos.Y + "; expected=" + (x+point*96) + "," + y +
                            "; extra layer hidden=" + await browser.ExecuteScriptAsync("document.querySelector('#remote-cursor').hidden"));
                    }
                    await Task.Delay(i >= 2 ? 2 : 100);
                }
                if (i >= 2) returned.Add(clock.Elapsed.TotalMilliseconds);
            }
            if (measure) {
                arrivals.Sort();
                presented.Sort();
                returned.Sort();
                Console.WriteLine("24 WebView2 moves to host pointer incl. dispatch/poll: median {0:F1} ms, P95 {1:F1} ms.",
                    (arrivals[11] + arrivals[12]) / 2, arrivals[22]);
                Console.WriteLine("24 WebView2 pointer events to video callback with decoded cursor: median {0:F1} ms, P95 {1:F1} ms.",
                    (presented[11] + presented[12]) / 2, presented[22]);
                Console.WriteLine("24 moves to decoded cursor incl. dispatch/readback: median {0:F1} ms, P95 {1:F1} ms.",
                    (returned[11] + returned[12]) / 2, returned[22]);
            }
            Console.WriteLine("WebView2 decoded the moving Windows cursor and cleared its previous location.");
        }

        [System.Runtime.InteropServices.StructLayout(System.Runtime.InteropServices.LayoutKind.Sequential)]
        private struct NativePoint { public int X, Y; }
        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool GetPhysicalCursorPos(out NativePoint point);
        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern IntPtr WindowFromPhysicalPoint(NativePoint point);
        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern IntPtr GetAncestor(IntPtr window, uint flags);
        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern IntPtr GetForegroundWindow();

        private static void CheckEditor(IntPtr editor, int x, int y, bool typing)
        {
            var target = WindowFromPhysicalPoint(new NativePoint { X = x, Y = y });
            if (editor == IntPtr.Zero || GetAncestor(target, 2) != editor || (typing && GetForegroundWindow() != editor))
                throw new InvalidOperationException("Test editor is no longer the input target. Stopping before input.");
        }

        // The editor and the encoder fixture append while the viewer polls.
        // An ordinary ReadAllLines handle denies the writer access on Windows.
        private static async Task CheckPrivacy(ControllerWindow controller, Button button, bool enabled)
        {
            string expected = enabled ? "on" : "off";
            for (int i = 0; i < 50; i++) {
                if (button.IsVisible && button.IsEnabled && Field<string>(controller, "privacyState") == expected &&
                    (string)button.Content == (enabled ? "关闭隐私屏" : "开启隐私屏")) return;
                await Task.Delay(100);
            }
            throw new InvalidOperationException("Privacy confirmation missing: " + expected + ", got " + button.Content);
        }

        private static string ReadLiveLog(string path)
        {
            using (var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite))
            using (var reader = new StreamReader(stream))
                return reader.ReadToEnd();
        }

        private static async Task AwaitEvent(string file, string wanted)
        {
            var until = DateTime.UtcNow.AddSeconds(6);
            while (DateTime.UtcNow < until) {
                if (Array.IndexOf(ReadLiveLog(file).Split('\r', '\n'), wanted) >= 0) return;
                await Task.Delay(50);
            }
            throw new InvalidOperationException("Missing event in the dedicated editor: " + wanted);
        }
    }
}
