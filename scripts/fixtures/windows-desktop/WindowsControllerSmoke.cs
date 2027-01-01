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

namespace Remote.Desktop
{
    internal static class WindowsControllerSmoke
    {
        private static readonly JavaScriptSerializer Json = new JavaScriptSerializer();

        internal static int Run(string program)
        {
            var values = Json.Deserialize<Dictionary<string, object>>(Console.ReadLine());
            bool phone = values.ContainsKey("phone");
            bool compared = false;
            string turn = values.ContainsKey("turn") ? (string)values["turn"] : "";
            var app = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
            var owner = new Window { Width = 100, Height = 100, ShowInTaskbar = false };
            owner.Show();
            owner.Hide();
            var controller = new ControllerWindow(owner, program, (string)values["signal"], (string)values["certificate"],
                (string)values["profile"], null, "", () => !values.ContainsKey("mute"));
            bool synthetic = values.ContainsKey("synthetic") && (bool)values["synthetic"];
            bool timingRoute = synthetic && values.ContainsKey("timingRoute") && (bool)values["timingRoute"];
            long[] initialTraffic = null;
            if (synthetic) {
                controller.ShowActivated = false;
                controller.ShowInTaskbar = false;
            }
            controller.WindowStartupLocation = WindowStartupLocation.Manual;
            controller.Left = 16; controller.Top = 16; controller.Width = 800; controller.Height = 540;
            var code = Field<TextBox>(controller, "codeInput");
            var password = Field<PasswordBox>(controller, "password");
            var status = Field<TextBlock>(controller, "status");
            var traffic = Field<TextBlock>(controller, "trafficStatus");
            string profile = (string)values["profile"];
            if (synthetic) VerifyDiagnosticHistory(profile);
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
            var deadline = DateTime.UtcNow.AddSeconds(phone ? 100 : 45);
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(200) };
            controller.Closed += delegate {
                if (failure == null) {
                    try {
                        var history = Json.Deserialize<List<TrafficHistory.Record>>(File.ReadAllText(Path.Combine(profile, "traffic-history.json")));
                        if (history.Count == 0 || history[0].Bytes <= 0 || history[0].Sharing ||
                            (!timingRoute && (history[0].RelayBytes > 0) != (turn != "")))
                            throw new InvalidOperationException("Windows saved inconsistent direct or TURN controller traffic.");
                        if (timingRoute && (initialTraffic == null || history[0].Bytes < initialTraffic[0] ||
                            history[0].RelayBytes < initialTraffic[1] || history[0].RelayBytes > history[0].Bytes * 4 ||
                            (turn != "" && history[0].RelayBytes == initialTraffic[1])))
                            throw new InvalidOperationException("Saved traffic counters reset or missed the manual relay.");
                        if (!timingRoute && synthetic && values.ContainsKey("manualRoute") && (bool)values["manualRoute"] &&
                            (history[0].LastRoute != 1 || history[0].Probe != "restored" || history[0].Tries != 1))
                            throw new InvalidOperationException("The restored direct route did not reach the local traffic record.");
                    } catch (Exception error) { failure = error; }
                }
                app.Shutdown(failure == null ? 0 : 1);
            };
            timer.Tick += async delegate {
                if (DateTime.UtcNow > deadline) {
                    failure = new InvalidOperationException("Windows receiver timed out" + (phone ? "." : ": " + status.Text));
                    timer.Stop(); controller.Close(); return;
                }
                if (phone) {
                    if (!compared && status.Text.StartsWith("等待手机确认 · 仅观看 · 核对码 ")) {
                        compared = true;
                        Console.WriteLine("CHECK " + status.Text.Substring(status.Text.Length - 8));
                        // Keep IPs, credentials and the SDP in the isolated browser.
                        try {
                            string counts = await browser.ExecuteScriptAsync(
                                "(() => {const s = session.peer.localDescription.sdp; " +
                                "return [' typ host','.local ',' typ srflx',' typ relay'].map(t => s.split(t).length - 1);})()");
                            Console.WriteLine("ICE " + counts);
                        } catch (Exception error) { failure = error; timer.Stop(); controller.Close(); }
                        return;
                    }
                    if (compared && Field<StackPanel>(controller, "form").Visibility == Visibility.Visible) {
                        failure = new InvalidOperationException("Phone connection ended before first frame.");
                        timer.Stop(); controller.Close(); return;
                    }
                    if (!status.Text.StartsWith("手机共享 · 仅观看") || !status.Text.Contains(" FPS")) return;
                    timer.Stop();
                    try {
                        bool playback = values.ContainsKey("playback") && (bool)values["playback"];
                        var audio = Field<CheckBox>(controller, "sound");
                        settings.IsChecked = true;
                        controller.UpdateLayout();
                        for (int n = 0; playback && !audio.IsEnabled && n < 40; ++n) await Task.Delay(100);
                        if (!compared || !Field<bool>(controller, "watchingPhone") || Field<bool>(controller, "hostControl") ||
                            Field<StackPanel>(controller, "desktopOptions").Visibility != Visibility.Collapsed ||
                            audio.IsChecked == true || audio.IsEnabled != playback || audio.IsVisible != playback ||
                            Field<CheckBox>(controller, "sync").IsEnabled ||
                            Field<DispatcherTimer>(controller, "clipboard").IsEnabled)
                            throw new InvalidOperationException("Unexpected Windows viewer permissions.");
                        string check = await browser.ExecuteScriptAsync(
                            "session.phone && !session.pointer && document.getElementById('phone-pointer').hidden && " +
                            "session.reportedFrames > 0 && !session.input.active && " +
                            "session.peer.getTransceivers().filter(t => t.currentDirection === 'recvonly').length === " + (playback ? "2" : "1") +
                            " && session.peer.getTransceivers().every(t => !t.currentDirection || ['inactive','stopped','recvonly'].includes(t.currentDirection)) && " +
                            "document.querySelector('video').muted && !session.playAudio && " +
                            "session.control.readyState === 'open' && !session.files.epoch && document.querySelector('video').videoWidth > 0");
                        if (check != "true") throw new InvalidOperationException("Invalid Windows viewer media.");
                        turn = status.Text.Contains("中继") ? "relay" : "";
                        Console.WriteLine("VIDEO " + (turn == "" ? "direct" : "relay"));
                        if (playback) {
                            // Keep only this test WebView silent on the development machine.
                            browser.CoreWebView2.IsMuted = true;
                            audio.IsChecked = true;
                            string probe = "window.testAudioSamples = 0; window.readSamples = () => session.peer.getStats().then(s => " +
                                "s.forEach(a => { if (a.type === 'inbound-rtp' && a.kind === 'audio') " +
                                "window.testAudioSamples = a.totalSamplesReceived || 0; }));";
                            await browser.ExecuteScriptAsync(probe);
                            for (int n = 0; n < 80; ++n) {
                                string state = await browser.ExecuteScriptAsync(
                                    "window.readSamples(); session.playAudio && !document.querySelector('video').muted && window.testAudioSamples >= 4800");
                                if (state == "true") break;
                                await Task.Delay(125);
                            }
                            if (await browser.ExecuteScriptAsync("session.playAudio && window.testAudioSamples >= 4800") != "true")
                                throw new InvalidOperationException("No received phone audio samples after opting in.");
                            Console.WriteLine("AUDIO");
                            for (int n = 0; audio.IsEnabled && n < 160; ++n) await Task.Delay(125);
                            if (audio.IsChecked == true || audio.IsEnabled || audio.IsVisible ||
                                await browser.ExecuteScriptAsync("document.querySelector('video').muted && !session.playAudio && !session.audioReady && session.control.readyState === 'open'") != "true")
                                throw new InvalidOperationException("Local phone mute did not withdraw audio independently.");
                            Console.WriteLine("REVOKED");
                        }
                        settings.IsChecked = false;
                        if (values.ContainsKey("pointer") && (bool)values["pointer"]) {
                            const string ready = "session.pointer && !document.getElementById('phone-pointer').hidden && " +
                                "!session.input.active && !session.control.bufferedAmount && performance.now()-session.lastProbe < 700";
                            for (int n = 0; n < 200 && await browser.ExecuteScriptAsync(ready) != "true"; ++n) await Task.Delay(120);
                            string sent = await browser.ExecuteScriptAsync(
                                "(() => { const b=document.getElementById('phone-pointer'); if(b.hidden)return false; " +
                                "const v=document.querySelector('video'),r=v.getBoundingClientRect(); b.click(); " +
                                "v.dispatchEvent(new MouseEvent('click',{clientX:r.x+r.width/2,clientY:r.y+r.height/2})); " +
                                "return b.getAttribute('aria-pressed')==='false' && !session.input.active; })()");
                            if (sent != "true") throw new InvalidOperationException("Visual marker not available.");
                            Console.WriteLine("POINT");
                            const string ended = "session.pointerRevoked && !session.pointer && document.getElementById('phone-pointer').hidden && " +
                                "!session.input.active && session.reportedFrames > 0 && session.control.readyState === 'open'";
                            for (int n = 0; n < 200 && await browser.ExecuteScriptAsync(ended) != "true"; ++n) await Task.Delay(120);
                            if (await browser.ExecuteScriptAsync(ended) != "true")
                                throw new InvalidOperationException("Local phone marker revocation failed.");
                            Console.WriteLine("POINT_OFF");
                        }
                        if (values.ContainsKey("rotate") && (bool)values["rotate"]) {
                            for (int n = 0; n < 100 && !status.Text.Contains("1280×720"); ++n) await Task.Delay(150);
                            if (!status.Text.Contains("1280×720") || !status.Text.StartsWith("手机共享 · 仅观看"))
                                throw new InvalidOperationException("No landscape video after rotation.");
                            Console.WriteLine("ROTATED");
                        }
                        Field<Button>(controller, "disconnect").RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        await Task.Delay(500);
                        if (Field<bool>(controller, "watchingPhone") || Field<bool>(controller, "sharing") ||
                            Field<StackPanel>(controller, "desktopOptions").Visibility != Visibility.Visible)
                            throw new InvalidOperationException("Windows viewer failed to leave watch-only mode.");
                    } catch (Exception error) { failure = error; }
                    controller.Close();
                    return;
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
                    if (traffic.Visibility != Visibility.Visible || traffic.Text.Contains("—") ||
                        (!timingRoute && !traffic.Text.EndsWith("服务器≈0 B")))
                        throw new InvalidOperationException("Unreported Windows direct traffic: " + traffic.Text);
                    // A delayed direct path may have competed with an early
                    // relay. Report cumulative bytes separately from the
                    // selected pair. Ordinary direct-only runs still require 0.
                    if (timingRoute) {
                        if (await browser.ExecuteScriptAsync(@"session.playoutSample?.path === 'direct' &&
                            session.traffic.total > 0 && session.traffic.relay >= 0 &&
                            session.traffic.relay <= session.traffic.total * 4") != "true")
                            throw new InvalidOperationException("Invalid direct path or cumulative totals in shaped session.");
                        initialTraffic = Json.Deserialize<long[]>(await browser.ExecuteScriptAsync(
                            "[session.traffic.total, session.traffic.relay]"));
                        Console.WriteLine("Shaped start on direct pair, cumulative traffic: " + traffic.Text);
                    }
                    Console.WriteLine("Windows decoded video and showed the authorized scope and ICE route.");
                    if (synthetic && inputExpected && values.ContainsKey("playout")) {
                        await VerifyPlayout(controller, browser, (string)values["playout"], profile,
                            values.ContainsKey("frameTrace") && (bool)values["frameTrace"]);
                        controller.Close();
                        return;
                    }
                    if (synthetic) Console.WriteLine("Real WebView2 video capabilities: " + await browser.ExecuteScriptAsync(
                        "RTCRtpReceiver.getCapabilities('video').codecs.map(c => c.mimeType + ' ' + (c.sdpFmtpLine || ''))"));
                    var privacy = Field<Button>(controller, "privacy");
                    if (viewing && privacy.Visibility != Visibility.Collapsed)
                        throw new InvalidOperationException("A view-only controller offered a privacy request.");
                    if (synthetic && viewing && Field<StackPanel>(controller, "filePanel").Visibility != Visibility.Collapsed)
                        throw new InvalidOperationException("Viewing exposed unapproved file operations.");
                    if (synthetic && values.ContainsKey("fileFolder") && (string)values["fileFolder"] != "")
                        await VerifyFiles(controller, browser, (string)values["fileFolder"], (bool)values["largeFile"]);
                    if (synthetic && values.ContainsKey("wallPeer"))
                        await VerifyWall(owner, controller, program, values);
                    else if (synthetic) await VerifyControlCenter(controller, browser, viewing);
                    if (synthetic && values.ContainsKey("preview") && (bool)values["preview"])
                        await VerifyPreview(controller, browser);
                    bool color = synthetic && values.ContainsKey("color") && (bool)values["color"];
                    bool av1 = synthetic && values.ContainsKey("av1") && (bool)values["av1"];
                    if (color || av1) await VerifyColor(controller, browser, true, av1);
                    if (synthetic && values.ContainsKey("manualRoute") && (bool)values["manualRoute"]) {
                        await VerifyManualRoute(controller, browser, turn, status, timingRoute,
                            values.ContainsKey("sequentialSync") && (bool)values["sequentialSync"]);
                    }
                    if (synthetic && values.ContainsKey("incumbent") && (bool)values["incumbent"]) {
                        await VerifyIncumbent(browser, true);
                        await VerifyIncumbent(browser, false);
                        await VerifyPictureFeedback(controller, browser);
                    }
                    if (color || av1) {
                        await VerifyColor(controller, browser, false, av1);
                        if (turn == "") await VerifyColorFallback(controller, browser, av1);
                        Console.WriteLine((av1 ? "AV1" : "True color") + ", SDR baseline and permission restoration verified.");
                    }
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
                    if (uhd120 || (inputExpected && (synthetic || values.ContainsKey("x")))) {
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
                if (phone) {
                    typeof(ControllerWindow).GetMethod("StartConnection", BindingFlags.NonPublic | BindingFlags.Instance)
                        .Invoke(controller, new object[] { false, false, (string)values["phone"] });
                    values["phone"] = "";
                    timer.Start();
                    return;
                }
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

        private static async Task VerifyWall(Window owner, ControllerWindow first, string program, Dictionary<string, object> values)
        {
            var second = new ControllerWindow(owner, program, (string)values["signal"], (string)values["certificate"],
                (string)values["profile"], null, "", () => false) {
                ShowActivated = false, ShowInTaskbar = false, Width = 685, Height = 478
            };
            var wall = new ViewingWall(owner, () => new[] { first, second }, menu => { }) {
                ShowActivated = false, ShowInTaskbar = false
            };
            try {
                first.SetCompanions(2, null);
                second.SetCompanions(2, null);
                second.AlreadyConnecting = code => first.Connecting((string)values["signal"], code);
                second.Show();
                var start = typeof(ControllerWindow).GetMethod("Start", BindingFlags.NonPublic | BindingFlags.Instance);
                Field<TextBox>(second, "codeInput").Text = (string)values["code"];
                start.Invoke(second, new object[] { false, true });
                var status = Field<TextBlock>(second, "status");
                if (!status.Text.Contains("另一扇窗口")) throw new InvalidOperationException("Duplicate peer was not rejected.");
                Field<TextBox>(second, "codeInput").Text = (string)values["wallPeer"];
                start.Invoke(second, new object[] { false, true });
                for (int i = 0; i < 160 && !status.Text.Contains(" FPS"); ++i) await Task.Delay(100);
                if (!status.Text.StartsWith("仅观看")) throw new InvalidOperationException("Second peer did not decode: " + status.Text);
                var primary = Field<WebView2>(first, "browser");
                var secondary = Field<WebView2>(second, "browser");
                if (await primary.ExecuteScriptAsync("session.input.active") != "true" ||
                    await secondary.ExecuteScriptAsync("session.input.active") != "false")
                    throw new InvalidOperationException("Independent approvals were mixed.");
                wall.Show();
                wall.IncludeAll();
                wall.IncludeAll();
                await Task.Delay(450);
                if (wall.Count != 2 || first.IsVisible || second.IsVisible) throw new InvalidOperationException("Incorrect wall membership.");
                foreach (var peer in new[] { first, second }) {
                    var view = Field<WebView2>(peer, "browser");
                    if (!view.IsVisible || view.ActualWidth < 100 || view.IsHitTestVisible || view.Focusable ||
                        Field<DispatcherTimer>(peer, "clipboard").IsEnabled ||
                        await view.ExecuteScriptAsync("session.input.active") != "false")
                        throw new InvalidOperationException("A wall tile leaked input or hid a decoder.");
                    await view.ExecuteScriptAsync("window.wallPeer = session.peer; window.wallBefore = document.querySelector('video').currentTime");
                }
                var patrol = (ComboBox)typeof(ViewingWall).GetField("patrol", BindingFlags.Instance | BindingFlags.NonPublic).GetValue(wall);
                patrol.SelectedIndex = 1;
                await Task.Delay(350);
                if (primary.ActualWidth <= secondary.ActualWidth) throw new InvalidOperationException("Patrol did not pick the first tile.");
                await Task.Delay(5400);
                if (primary.ActualWidth >= secondary.ActualWidth) throw new InvalidOperationException("Patrol did not advance.");
                foreach (var view in new[] { primary, secondary }) {
                    if (await view.ExecuteScriptAsync("window.wallPeer === session.peer && !session.recovering && " +
                        "document.querySelector('video').currentTime > window.wallBefore + 1") != "true")
                        throw new InvalidOperationException("A wall session stopped advancing.");
                }
                wall.Restore(first);
                await Task.Delay(500);
                if (wall.Count != 1 || !first.IsVisible || !primary.IsHitTestVisible ||
                    await primary.ExecuteScriptAsync("session.input.active && session.peer === window.wallPeer") != "true" ||
                    await secondary.ExecuteScriptAsync("session.input.active") != "false")
                    throw new InvalidOperationException("Restoring one tile changed the wrong authorization.");
                wall.Include(first);
                wall.Close();
                await Task.Delay(500);
                if (!first.IsVisible || !second.IsVisible || wall.Count != 0 ||
                    await primary.ExecuteScriptAsync("session.input.active") != "false" ||
                    await secondary.ExecuteScriptAsync("session.input.active") != "false")
                    throw new InvalidOperationException("Closing wall resumed input without a selection.");
                Field<CheckBox>(first, "viewOnly").IsChecked = false;
                var closed = new TaskCompletionSource<bool>();
                second.Closed += delegate { closed.TrySetResult(true); };
                second.Close();
                if (await Task.WhenAny(closed.Task, Task.Delay(3000)) != closed.Task)
                    throw new InvalidOperationException("Second window did not close.");
                first.SetCompanions(1, null);
                await Task.Delay(350);
                if (await primary.ExecuteScriptAsync("session.input.active && session.peer === window.wallPeer") != "true")
                    throw new InvalidOperationException("Closing the viewing peer interrupted the controlling peer.");
                Console.WriteLine("Both decoders remained live. Patrol, isolation, duplicate prevention and selective resume passed.");
            } finally {
                if (wall.IsVisible) wall.Close();
                if (second.IsVisible) second.Close();
            }
        }

        private static async Task VerifyColor(ControllerWindow window, WebView2 browser, bool desired, bool av1)
        {
            var color = Field<CheckBox>(window, av1 ? "av1" : "color");
            var settings = Field<System.Windows.Controls.Primitives.ToggleButton>(window, "settings");
            settings.IsChecked = true;
            await Task.Delay(250);
            if (!color.IsVisible || !color.IsEnabled || (color.IsChecked == true) == desired)
                throw new InvalidOperationException("No color switch: " + color.Content + " " +
                    await browser.ExecuteScriptAsync("[session.colorOffered,session.color,session.displayActive,session.av1Level,session.av1]"));
            await browser.ExecuteScriptAsync("window.colorStart = session; window.colorTime = screenVideo.currentTime");
            color.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            for (int i = 0; i < 115; ++i) {
                if (color.IsEnabled && color.IsChecked == desired && await browser.ExecuteScriptAsync(
                    "session === window.colorStart && !session.displayWaiting && session.input.active && screenVideo.currentTime > window.colorTime") == "true")
                    break;
                await Task.Delay(75);
            }
            await browser.ExecuteScriptAsync(@"window.colorCodec=null; (async()=>{
                const stats=await session.peer.getStats();
                const r=[...stats.values()].find(x => x.kind==='video' && x.type==='inbound-rtp' && x.framesDecoded);
                if (r) window.colorCodec=[stats.get(r.codecId)?.mimeType, stats.get(r.codecId)?.sdpFmtpLine, r.framesDecoded, screenVideo.videoWidth, session.input.active];
            })()");
            await Task.Delay(280);
            var result = await browser.ExecuteScriptAsync("window.colorCodec");
            if (!result.Contains(desired ? (av1 ? "video/AV1" : "profile-level-id=f4001f") : "profile-level-id=42e01f") ||
                !result.EndsWith("true]") || !color.IsEnabled || color.IsChecked != desired ||
                await browser.ExecuteScriptAsync("session === window.colorStart && !session.displayWaiting && session.input.active") != "true")
                throw new InvalidOperationException("Wrong color or failed recovery: " + result + " " + color.Content +
                    await browser.ExecuteScriptAsync("[session?.color,session?.displayWaiting,session?.peer?.connectionState,session?.recovering,session?.av1]"));
            Console.WriteLine("Format switch confirmed by receiver stats: " + result);
            if (desired && !av1) {
                int maximum = Int32.Parse(await browser.ExecuteScriptAsync("session.maximumKbps"));
                if (maximum > 80000) {
                    var cap = Field<TextBox>(window, "limitInput");
                    foreach (int value in new[] { maximum, 0 }) {
                        cap.Text = value.ToString();
                        Field<Button>(window, "applyLimit").RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        string accepted = "session.limitKbps===" + value + " && !session.pendingLimit && session.input.active";
                        for (int i = 0; i < 50 && await browser.ExecuteScriptAsync(accepted) != "true"; i++) await Task.Delay(100);
                        if (await browser.ExecuteScriptAsync(accepted) != "true")
                            throw new InvalidOperationException("Unable to set or clear the negotiated high bitrate.");
                    }
                }
                Console.WriteLine("True color negotiated user bitrate ceiling in kbps: " + maximum);
            }
            settings.IsChecked = false;
            if (desired) await Task.Delay(2000);
        }

        private static async Task VerifyColorFallback(ControllerWindow window, WebView2 browser, bool av1)
        {
            // Withhold only the presentation marker for the High 4:4:4
            // trial. Continue to echo health checks and decode both modes.
            await Task.Delay(2050);
            await browser.ExecuteScriptAsync(@"window.missingColor = 0; window.savedBoundary = retryDisplaySeen;
                window.colorHoldUntil = performance.now() + 3150;
                retryDisplaySeen = r => {
                    if (r.presentedBoundary && r.displayWaiting && performance.now() < colorHoldUntil) {
                        missingColor++;
                        r.presentedBoundary = null;
                    } else savedBoundary(r);
                }");
            var color = Field<CheckBox>(window, av1 ? "av1" : "color");
            color.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            string recovered = "window.missingColor && window.colorStart === session && session." +
                (av1 ? "av1" : "color") + " === 'fallback' && " +
                "!session.displayWaiting && session.input.active && session.peer.connectionState === 'connected'";
            for (int i = 0; i < 100 && await browser.ExecuteScriptAsync(recovered) != "true"; ++i) await Task.Delay(100);
            await browser.ExecuteScriptAsync("retryDisplaySeen = savedBoundary;");
            if (color.IsChecked == true || color.IsEnabled || await browser.ExecuteScriptAsync(recovered) != "true")
                throw new InvalidOperationException("Unconfirmed color switch did not return to compatible picture: " +
                    await browser.ExecuteScriptAsync("[window.missingColor,session?.color,session?.displayWaiting,session?.input?.active]"));
            Console.WriteLine("Lost presentation confirmation rolled back to baseline in the original session.");
        }

        private static async Task VerifyFiles(ControllerWindow window, WebView2 browser, string folder, bool large)
        {
            var settings = Field<System.Windows.Controls.Primitives.ToggleButton>(window, "settings");
            settings.IsChecked = true;
            var choose = typeof(ControllerWindow).GetMethod("ChooseControllerFile", BindingFlags.NonPublic | BindingFlags.Instance);
            var panel = Field<StackPanel>(window, "filePanel");
            var label = Field<TextBlock>(window, "fileLabel");
            for (int i = 0; i < 60 && !panel.IsVisible; i++) await Task.Delay(100);
            if (!panel.IsVisible) throw new InvalidOperationException("Missing file approval.");
            var begin = typeof(ControllerWindow).GetMethod("BeginControllerBatch", BindingFlags.NonPublic | BindingFlags.Instance);
            if (Field<int>(window, "fileLimit") != Int32.MaxValue || !panel.AllowDrop)
                throw new InvalidOperationException("Missing large file support or drop target.");
            var operationTimes = new List<string>();
            if (large) await browser.ExecuteScriptAsync("window.filePeer = session.peer; window.fileFrames = session.reportedFrames");
            Func<int, Task> check = async i => {
                await Task.Delay(100);
                if (!large || i % 50 != 49) return;
                operationTimes.Add(((DateTime.UtcNow.Ticks - 621355968000000000L) / 10000).ToString(CultureInfo.InvariantCulture));
                if (await browser.ExecuteScriptAsync(@"(() => {
                    if (!session || session.peer !== filePeer || session.recovering || !session.input.active ||
                        performance.now() - session.lastProbe > heartbeatDeadline || !(session.reportedFrames > fileFrames)) return false;
                    window.fileFrames = session.reportedFrames;
                    return session.input.setMappedKeys([65]) && session.input.setMappedKeys([]);
                })()") != "true") throw new InvalidOperationException("Input, heartbeat or decoded frames stalled during transfer.");
            };
            if (!large) {
                begin.Invoke(window, new object[] { new[] { Path.Combine(folder, "文件夹") } });
                Button approve = null;
                for (int i = 0; i < 80 && approve == null; i++) {
                    await Task.Delay(100);
                    foreach (Window dialog in window.OwnedWindows) {
                        if (dialog.Title != "发送文件夹") continue;
                        foreach (var content in ((DockPanel)dialog.Content).Children) {
                            var commands = content as StackPanel;
                            if (commands == null) continue;
                            foreach (Button b in commands.Children)
                                if (b.IsEnabled && b.Content.ToString() == "打包并发送 ZIP") approve = b;
                        }
                    }
                }
                if (approve == null || Field<FileBatch>(window, "controllerBatch") != null)
                    throw new InvalidOperationException("A folder must have a preview and an explicit send action.");
                approve.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                for (int i = 0; i < 120 && !label.Text.StartsWith("对方已接收"); i++) await check(i);
                if (!label.Text.Contains("文件夹.zip") || !label.Text.StartsWith("对方已接收"))
                    throw new InvalidOperationException("Folder approval did not finish. " + label.Text);
                var image = System.Windows.Media.Imaging.BitmapSource.Create(2, 1, 96, 96,
                    System.Windows.Media.PixelFormats.Bgra32, null, new byte[] { 0, 0, 255, 255, 255, 0, 0, 255 }, 8);
                var generated = PackageSource.Picture(image).Prepare(ControllerFile.Limit, System.Threading.CancellationToken.None);
                typeof(ControllerWindow).GetMethod("BeginPreparedBatch", BindingFlags.NonPublic | BindingFlags.Instance)
                    .Invoke(window, new object[] { FileBatch.Snapshot(generated) });
                for (int i = 0; i < 120 && Field<FileBatch>(window, "controllerBatch") != null; i++) await check(i);
                if (!label.Text.StartsWith("对方已接收") || !label.Text.Contains(".png") || File.Exists(generated.PathName))
                    throw new InvalidOperationException("Generated PNG was not sent and removed. " + label.Text);
            }
            begin.Invoke(window, new object[] { new string[] { Path.Combine(folder, "upload.bin"),
                Path.Combine(folder, "second.bin"), Path.Combine(folder, "decline.bin"), Path.Combine(folder, "discarded.bin") } });
            for (int i = 0; i < (large ? 12100 : 220) && Field<FileBatch>(window, "controllerBatch") != null; i++) await check(i);
            if (Field<FileBatch>(window, "controllerBatch") != null || !label.Text.Contains("已取消"))
                throw new InvalidOperationException("A declined file failed to stop the entire batch. " + label.Text);
            string[] targets = large ? new[] { "received.bin", "existing.bin" } : new[] { "received.png", "received.bin", "existing.bin" };
            foreach (string name in targets) {
                var accept = Field<Button>(window, "acceptFile");
                for (int i = 0; i < 120 && !accept.IsVisible; i++) await Task.Delay(100);
                if (!accept.IsVisible) throw new InvalidOperationException("Missing incoming request. " + label.Text);
                await (Task)choose.Invoke(window, new object[] { Path.Combine(folder, name), true });
                for (int i = 0; i < (large ? 12100 : 120) && Field<ControllerFile>(window, "transfer") != null; i++) await check(i);
                if (large && name == "received.bin") File.WriteAllLines(Path.Combine(folder, "key-times"), operationTimes);
                if (!label.Text.StartsWith(name == "existing.bin" ? "无法新建文件" : "已保存"))
                    throw new InvalidOperationException("Unexpected controller save status. " + label.Text);
            }
            Console.WriteLine("Verified batch send, decline, receive and conflict in the Windows control center.");
        }

        private static async Task VerifyPreview(ControllerWindow window, WebView2 browser)
        {
            string profile = Field<string>(window, "profile");
            var keys = ControllerKeys.Read(profile);
            var panel = Field<System.Windows.Controls.Primitives.ToggleButton>(window, "settings");
            panel.IsChecked = false;
            if (!keys.Assign("panel", "F7")) throw new InvalidOperationException("Cannot set a local panel shortcut.");
            window.UpdateControllerKeys(profile, keys);
            const string command = "document.dispatchEvent(new KeyboardEvent('keydown',{code:'F7',bubbles:true,cancelable:true}))";
            if (await browser.ExecuteScriptAsync(command) != "false") throw new InvalidOperationException("F7 escaped into remote input.");
            for (int i=0; i<20 && panel.IsChecked != true; ++i) await Task.Delay(50);
            if (panel.IsChecked != true) throw new InvalidOperationException("A remapped key did not open the control center.");
            await browser.ExecuteScriptAsync("document.dispatchEvent(new KeyboardEvent('keydown',{code:'F7',repeat:true,bubbles:true}))");
            await Task.Delay(150);
            if (panel.IsChecked != true) throw new InvalidOperationException("Key repeat toggled the panel.");
            window.UpdateControllerKeys(profile, new ControllerKeys());
            if (await browser.ExecuteScriptAsync(command) != "true") throw new InvalidOperationException("Removed shortcut still intercepted.");
            panel.IsChecked = false;
            Console.WriteLine("WebView2 applied custom function keys, suppressed repeats and restored defaults.");
            var detach = Field<Button>(window, "separateScreen");
            var preview = Field<Image>(window, "secondaryImage");
            var displays = Field<ComboBox>(window, "displayChoice");
            if (!detach.IsVisible || !detach.IsEnabled) throw new InvalidOperationException("Missing preview button.");
            detach.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            for (int i = 0; i < 120 && preview.Source == null; ++i) await Task.Delay(100);
            if (preview.Source == null || preview.Source.Width > 896 || Field<string>(window, "secondaryName") != "DISPLAY1")
                throw new InvalidOperationException("No secondary preview. " + await browser.ExecuteScriptAsync(
                    "[session?.secondView?.available,session?.secondView?.channel.readyState, session?.secondView?.pending?.index,session?.displayActive,session?.recovering]"));
            var first = preview.Source;
            await browser.ExecuteScriptAsync("document.dispatchEvent(new KeyboardEvent('keydown',{code:'ArrowLeft',ctrlKey:true,altKey:true,bubbles:true}))");
            for (int i=0; i<140; ++i) {
                if ((string)displays.SelectedValue == "DISPLAY1" && displays.IsEnabled && preview.Source!=null &&
                    preview.Source!=first && Field<string>(window, "secondaryName")=="DISPLAY2") break;
                await Task.Delay(100);
            }
            if ((string)displays.SelectedValue != "DISPLAY1" || !displays.IsEnabled || preview.Source==null ||
                preview.Source==first || Field<string>(window,"secondaryName")!="DISPLAY2")
                throw new InvalidOperationException("Switching screens did not move the old screen to the detached view.");
            Field<Window>(window,"secondary").Close();
            if (preview.Source!=null || Field<DispatcherTimer>(window,"previewTimer").IsEnabled)
                throw new InvalidOperationException("A closed preview retained a remote image or timer.");
            var tabs = Field<StackPanel>(window, "screenTabs");
            ((Button)tabs.Children[1]).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            for (int i=0; i<120 && ((string)displays.SelectedValue != "DISPLAY2" || !displays.IsEnabled); ++i)
                await Task.Delay(100);
            if ((string)displays.SelectedValue != "DISPLAY2" || !displays.IsEnabled ||
                await browser.ExecuteScriptAsync("session.input.active && !session.displayWaiting") != "true")
                throw new InvalidOperationException("Tab selection failed to restore the approved desktop.");
            Console.WriteLine("Windows detached display, switched by shortcut and tab, and released the preview.");
        }

        private static async Task VerifyControlCenter(ControllerWindow window, WebView2 browser, bool viewing)
        {
            var settings = Field<System.Windows.Controls.Primitives.ToggleButton>(window, "settings");
            settings.IsChecked = true;
            window.UpdateLayout();
            var display = Field<ComboBox>(window, "displayChoice");
            var mode = Field<CheckBox>(window, "viewOnly");
            var shortcut = Field<Button>(window, "desktopAction");
            var full = Field<Button>(window, "fullScreen");
            if (Field<TextBlock>(window, "details").Text.IndexOf("解码", StringComparison.Ordinal) < 0 ||
                !full.IsEnabled || (shortcut.IsVisible == viewing) || (mode.IsVisible == viewing))
                throw new InvalidOperationException("The control center did not reflect the current authorization or stats.");
            if (Field<StackPanel>(window,"screenTabs").Children.Count != 2 || !Field<DockPanel>(window,"screenBar").IsVisible ||
                display.Items.Count != 2 || !display.IsEnabled || (string)display.SelectedValue != "DISPLAY1")
                throw new InvalidOperationException("The synthetic Windows displays were not advertised.");
            var limit = Field<TextBox>(window, "limitInput");
            var applyLimit = Field<Button>(window, "applyLimit");
            if (!limit.IsVisible || !applyLimit.IsVisible) throw new InvalidOperationException("No bitrate limit.");
            foreach (var cap in new[] { 1750, 0 }) {
                limit.Text = cap == 0 ? "" : cap.ToString();
                applyLimit.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                var applied = "session.limitKbps === " + cap + " && !session.pendingLimit";
                for (int i = 0; i < 50 && await browser.ExecuteScriptAsync(applied) != "true"; i++) await Task.Delay(100);
                if (await browser.ExecuteScriptAsync(applied) != "true")
                    throw new InvalidOperationException("Missing host bitrate limit acknowledgement.");
            }
            Console.WriteLine("Set and cleared the bitrate limit over the live control channel.");
            if (!viewing) {
                mode.IsChecked = true;
                await Task.Delay(250);
                if (shortcut.IsVisible || await browser.ExecuteScriptAsync("session.input.active") != "false")
                    throw new InvalidOperationException("Viewing did not release control.");
                mode.IsChecked = false;
                await Task.Delay(250);
                if (!shortcut.IsVisible || await browser.ExecuteScriptAsync("session.input.active") != "true")
                    throw new InvalidOperationException("The approved control mode did not resume.");
            }
            display.SelectedValue = "DISPLAY2";
            for (int i = 0; i < 140; i++) {
                if ((string)display.SelectedValue == "DISPLAY2" && display.IsEnabled &&
                    await browser.ExecuteScriptAsync("!session.displayWaiting && session.displayActive === 'DISPLAY2'") == "true")
                    break;
                await Task.Delay(100);
            }
            if (await browser.ExecuteScriptAsync("!session.displayWaiting && session.displayActive === 'DISPLAY2'") != "true" ||
                (string)display.SelectedValue != "DISPLAY2" || !display.IsEnabled)
                throw new InvalidOperationException("The display selection did not reach a decoded frame boundary: " +
                    display.SelectedValue + "/" + display.IsEnabled + " " +
                    await browser.ExecuteScriptAsync("[session?.displayActive,session?.displayWaiting, session?.displayBoundary,session?.recovering,session?.peer?.connectionState]"));
            var initialState = window.WindowState;
            full.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            if (window.WindowStyle != WindowStyle.None || window.WindowState != WindowState.Maximized)
                throw new InvalidOperationException("Full screen failed.");
            full.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            if (window.WindowStyle == WindowStyle.None || window.WindowState != initialState)
                throw new InvalidOperationException("Leaving full screen did not restore the window.");
            var mini = Field<Button>(window, "mini");
            var restore = Field<Button>(window, "restore");
            var pin = Field<CheckBox>(window, "pin");
            var opacity = Field<Slider>(window, "opacity");
            var normalWidth = window.Width;
            var normalHeight = window.Height;
            pin.IsChecked = false;
            mini.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            await Task.Delay(250);
            if (!restore.IsVisible || window.Width >= normalWidth || window.Topmost || browser.IsHitTestVisible ||
                Field<System.Windows.Threading.DispatcherTimer>(window, "clipboard").IsEnabled ||
                await browser.ExecuteScriptAsync("session.input.active") != "false")
                throw new InvalidOperationException("The small window must only display the remote desktop.");
            opacity.Value = 75;
            if (!Field<bool>(window, "ownedLayer")) throw new InvalidOperationException("Small window opacity not applied.");
            restore.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            await Task.Delay(250);
            if (restore.IsVisible || window.Width != normalWidth || window.Height != normalHeight || window.Topmost ||
                Field<bool>(window, "ownedLayer") || !browser.IsHitTestVisible ||
                await browser.ExecuteScriptAsync("session.input.active") != (viewing ? "false" : "true"))
                throw new InvalidOperationException("Restoring a small window changed its bounds or permissions.");
            Console.WriteLine("Windows mini mode isolated input, stopped clipboard polling and restored bounds and permissions.");
            settings.IsChecked = false;
            Console.WriteLine("Windows changed synthetic displays, checked control permissions and toggled full screen.");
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
            await browser.ExecuteScriptAsync(@"for (const character of 'remote-smoke') {
                const video = document.querySelector('video');
                const code = character === '-' ? 'Minus' : 'Key' + character.toUpperCase();
                for (const type of ['keydown','keyup']) video.dispatchEvent(new KeyboardEvent(type, { code, key: character, bubbles: true }));
            } ");
            await AwaitEvent(events, "expected-text");
        }

        private static async Task VerifyManualRoute(ControllerWindow window, WebView2 browser, string turn, TextBlock status,
            bool timingRoute, bool sequentialSync)
        {
            if (sequentialSync) await browser.ExecuteScriptAsync("session.input.handoffSync = undefined");
            var settings = Field<System.Windows.Controls.Primitives.ToggleButton>(window, "settings");
            var route = Field<Button>(window, "routeButton");
            await browser.ExecuteScriptAsync(@"(() => {
                window.approvedSession = session;
                window.routeTrace = [];
                const note = event => routeTrace.push([event, Math.round(performance.now() - window.routeStart)]);
                const peer = session.peer;
                peer.addEventListener('iceconnectionstatechange', () => note('ice-' + peer.iceConnectionState));
                peer.addEventListener('icegatheringstatechange', () => note('gather-' + peer.iceGatheringState));
                window.samplePairs = async () => {
                    const stats = await session.peer.getStats();
                    const summary = [];
                    for (const [,pair] of stats) {
                        if (pair.type !== 'candidate-pair' || pair.state !== 'succeeded') continue;
                        const local = stats.get(pair.localCandidateId), remote = stats.get(pair.remoteCandidateId);
                        if (!local || !remote) continue;
                        const transport = stats.get(pair.transportId);
                        summary.push([transport?.selectedCandidatePairId === pair.id ? '*' : '-',
                            local.candidateType, remote.candidateType, pair.nominated,
                            pair.bytesSent > 0, pair.bytesReceived > 0].join('/'));
                    }
                    const value = summary.sort().join(',');
                    if (window.lastRoute !== value) note('pairs:' + value);
                    window.lastRoute = value;
                };
                const send = RTCDataChannel.prototype.send;
                RTCDataChannel.prototype.send = function(value) {
                    if (typeof value === 'string') {
                        if (value.startsWith('sync/')) {
                            note('input-sync');
                            if (!this.tracing) {
                                this.tracing = true;
                                this.addEventListener('message', event => {
                                    if (event.data === 'enabled' || event.data === 'paused') note('input-' + event.data);
                                });
                            }
                        }
                        if (value.startsWith('pause/')) note('pause');
                        if (value.startsWith('display/seen/')) note('display-seen');
                        if (value.startsWith('path/')) note(value.split('/').slice(0,2).join('/'));
                        if (value.startsWith('probe/') && session.recovering) note('heartbeat');
                    }
                    return send.call(this, value);
                };
                session.control.addEventListener('message', ({data}) => {
                    if (typeof data === 'string' && data.startsWith('display/')) note(data.split('/').slice(0,2).join('/'));
                });
                for (const name of ['sendRestart', 'restartCandidates', 'report']) {
                    const original = RemoteLink[name];
                    RemoteLink[name] = (...args) => {
                        if (name !== 'report' || ['control', 'connected', 'restart-pending', 'restart-accepted',
                            'recovering', 'route-changing', 'control-paused'].includes(args[1])) note(name === 'report' ? args[1] : name);
                        return original(...args);
                    };
                }
            })()");
            await VerifyInputCongestion(browser);
            foreach (var relay in new[] { true, false }) {
                settings.IsChecked = true;
                for (int i = 0; i < 80 && !route.IsVisible; i++) await Task.Delay(100);
                if (!route.IsVisible || route.ContextMenu == null || route.ContextMenu.Items.Count != 2)
                    throw new InvalidOperationException("The route menu did not match the test TURN transports.");
                var choice = (MenuItem)route.ContextMenu.Items[relay ? 1 : 0];
                if ((string)choice.Header != (relay ? "中继 " + turn.ToUpperInvariant() : "自动（直连优先）"))
                    throw new InvalidOperationException("Wrong relay menu item");
                var expected = relay ? "中继 " + turn.ToUpperInvariant() : "直连 UDP";
                await browser.ExecuteScriptAsync("routeTrace = []; window.routeStart = performance.now(); window.originalPeer = session.peer; window.lastRoute = ''; samplePairs(); window.routeTimer = setInterval(samplePairs, 120);");
                var timer = System.Diagnostics.Stopwatch.StartNew();
                choice.RaiseEvent(new RoutedEventArgs(MenuItem.ClickEvent));
                settings.IsChecked = false;
                var ready = false;
                while (timer.ElapsedMilliseconds < 18500) {
                    if (await browser.ExecuteScriptAsync("session === approvedSession && (!session.recovering || !session.input.active)") != "true")
                        throw new InvalidOperationException("Route change lost the session or left input active during recovery.");
                    if (status.Text.Contains(expected) && status.Text.StartsWith("键鼠控制") &&
                        await browser.ExecuteScriptAsync("!session.recovering && session.input.active && session.nextRound === " + (relay ? "2" : "3")) == "true") {
                        ready = true;
                        break;
                    }
                    await Task.Delay(100);
                }
                Console.WriteLine("Route milestones in ms: " + await browser.ExecuteScriptAsync("clearInterval(routeTimer); routeTrace"));
                if (!ready) throw new InvalidOperationException("Route change did not recover " + expected + ", status=" + status.Text);
                if (timingRoute) await ReportRouteTiming(browser, sequentialSync);
                timer.Stop();
                for (int i = 0; i < 26 && await browser.ExecuteScriptAsync("!!session.retiring") == "true"; ++i)
                    await Task.Delay(80);
                if (await browser.ExecuteScriptAsync("session.handoff && !session.standby && session.peer !== originalPeer && originalPeer.connectionState === 'closed' && document.querySelectorAll('video').length === 1") != "true")
                    throw new InvalidOperationException("The standby did not replace just the network path.");
                Console.WriteLine("Manual switch to {0}, same authorized session, observed active at {1} ms.", expected,timer.ElapsedMilliseconds);
            }
            await VerifyNetworkChanges(browser, true);
            await VerifyNetworkChanges(browser, false);
            if (timingRoute) {
                await ReportRouteTiming(browser, sequentialSync);
                return;
            }
            await VerifyReturnToDirect(browser, turn);
            await VerifySlowDirect(browser, turn);
        }

        private static async Task ReportRouteTiming(WebView2 browser, bool sequential)
        {
            var result = await browser.ExecuteScriptAsync(@"(() => {
                const first = name => routeTrace.findIndex(e => e[0] === name);
                const commit = first('path/commit'), sync = first('input-sync'), ack = first('path/ack');
                const granted = first('input-enabled'), active = first('control'), shown = first('connected');
                if (commit < 0 || sync <= commit || ack <= commit || granted <= sync || active < 0 || shown < 0 ||
                    (sync > ack) !== " + (sequential ? "true" : "false") + @") return null;
                const sinceCommit = i => routeTrace[i][1] - routeTrace[commit][1];
                return [sinceCommit(sync), sinceCommit(granted), Math.max(sinceCommit(active), sinceCommit(shown)),
                    routeTrace.filter(e => e[0] === 'input-sync').length];
            })()");
            if (result == "null") throw new InvalidOperationException("Expected ordered synchronization events. " +
                await browser.ExecuteScriptAsync("routeTrace"));
            Console.WriteLine("Route synchronization {0} (echo, grant, usable ms, echoes): {1}",
                sequential ? "sequential" : "parallel", result);
        }

        // Only used against the synthetic host and its inert input device.
        private static async Task VerifyInputCongestion(WebView2 browser)
        {
            if (await browser.ExecuteScriptAsync(@"(() => {
                if (!session.inputRecovery || !session.input.active) return false;
                window.routeStart = performance.now();
                window.originalPeer = session.peer;
                window.routeTrace = [];
                window.pressureCount = 0;
                const send = RTCDataChannel.prototype.send;
                RTCDataChannel.prototype.send = function(value) {
                    if (this.label === 'romate-input/1' && pressureCount < 2) {
                        pressureCount++;
                        if (pressureCount === 2) RTCDataChannel.prototype.send = send;
                        throw new DOMException('Synthetic queue pressure', 'OperationError');
                    }
                    return send.call(this, value);
                };
                session.input.release();
                return !session.input.active && !session.recovering;
            })()") != "true") throw new InvalidOperationException("Blocked input did not request an input-only recovery.");
            const string recovered = "session === approvedSession && session.peer === originalPeer && !session.recovering && " +
                "session.input.active && pressureCount === 2 && routeTrace.some(e => e[0] === 'input-sync') && " +
                "!routeTrace.some(e => e[0] === 'recovering' || e[0] === 'pause')";
            for (int i = 0; i < 50 && await browser.ExecuteScriptAsync(recovered) != "true"; i++) await Task.Delay(100);
            if (await browser.ExecuteScriptAsync(recovered) != "true")
                throw new InvalidOperationException("Browser pressure ended the session or replayed actions.");
            Console.WriteLine("Input-only recovery in an active WebView2 session, blocked release and first echo: " +
                await browser.ExecuteScriptAsync("routeTrace"));
        }

        private static async Task VerifySlowDirect(WebView2 browser, string relay)
        {
            // A high-rate 4K stream intentionally cannot start this trial.
            // Ask the encoder for the ordinary 4 Mbps desktop ceiling.
            await browser.ExecuteScriptAsync("window.setReceiverLimit(session.id, 4000)");
            const string bounded = "session.limitKbps === 4000 && !session.pendingLimit && " +
                "session.playoutSample?.videoKbps > 0 && session.playoutSample.videoKbps <= 10000";
            for (int i = 0; i < 85 && await browser.ExecuteScriptAsync(bounded) != "true"; ++i) await Task.Delay(100);
            if (await browser.ExecuteScriptAsync(bounded) != "true") throw new InvalidOperationException("Missing 4 Mbps test ceiling.");
            // Supply only the incumbent delay and interaction history. The
            // alternate path, frame check, SCTP echo and ICE RTT are real.
            await browser.ExecuteScriptAsync(@"(() => {
                window.directPeer = session.peer;
                window.directRound = session.nextRound;
                window.routeStart = performance.now();
                window.routeTrace = [];
                const sample = session.stats.sample;
                session.stats.sample = function(...args) {
                    const data = sample.apply(this, args);
                    if (session.peer === directPeer && data.path === 'direct') {
                        data.rttMs = 290;
                        data.recentMinRttMs = 270;
                    }
                    return data;
                };
                window.action = Object.getOwnPropertyDescriptor(session.input, 'recentOperation');
                Object.defineProperty(session.input, 'recentOperation', { configurable: true, value: true });
            })()");
            const string selected = "session === approvedSession && session.nextRound === directRound + 1 && " +
                "session.peer !== directPeer && directPeer.connectionState === 'closed' && !session.standby && " +
                "session.input.active && !session.recovering && session.preferredRoute === 'auto' && " +
                "session.playoutSample?.path === 'relay' && session.playoutSample.decodedFps > 0";
            for (int i = 0; i < 180 && await browser.ExecuteScriptAsync(selected) != "true"; ++i) await Task.Delay(100);
            if (await browser.ExecuteScriptAsync(selected) != "true")
                throw new InvalidOperationException("Timed comparison did not select verified TURN. " +
                    await browser.ExecuteScriptAsync("[session?.slowRoute,session?.relayTries,session?.playoutSample,routeTrace]"));
            await browser.ExecuteScriptAsync(@"Object.defineProperty(session.input, 'recentOperation', action);
                delete session.stats.sample; session.nextDirectCheck = performance.now() - 1;");
            Console.WriteLine("Synthetic high direct delay selected live TURN {0} without pinning: {1}", relay,
                await browser.ExecuteScriptAsync("routeTrace"));
            const string back = "session === approvedSession && session.nextRound === directRound + 2 && " +
                "!session.recovering && session.input.active && session.playoutSample?.path === 'direct' && !session.standby";
            for (int i = 0; i < 140 && await browser.ExecuteScriptAsync(back) != "true"; ++i) await Task.Delay(100);
            if (await browser.ExecuteScriptAsync(back) != "true")
                throw new InvalidOperationException("Did not return to direct after a relay comparison.");
            await browser.ExecuteScriptAsync("window.setReceiverLimit(session.id, 0)");
        }

        private static void VerifyDiagnosticHistory(string profile)
        {
            var sample = TrafficHistory.Start(false);
            sample.Sample(new Dictionary<string, object> {
                { "path", "relay" }, { "protocol", "udp" }, { "probe", "private-text" },
                { "mapped", 99 }, { "checks", -1 }, { "rtt", 600001 }, { "buffer", 500 }, { "loss", 45 },
                { "rescue", 1 }, { "budget", 750 }, { "requested", 3 }, { "applied", 0 }
            });
            if (sample.LastRoute != 3 || sample.Probe != null || sample.RttMs != 0 || sample.ProbeSummary() != "")
                throw new InvalidOperationException("Untrusted diagnostic fields reached the saved record.");
            sample.Sample(new Dictionary<string, object> {
                { "path", "direct" }, { "protocol", "udp" }, { "probe", "restored" },
                { "mapped", 3 }, { "checks", 1 }, { "rtt", 93 }, { "buffer", 15 }, { "loss", 0 },
                { "constrained", true }, { "budget", 1500 }, { "requested", null }, { "applied", 2 }
            });
            if (sample.LastRoute != 1 || sample.RttMs != 93 || sample.MaxBufferMs != 500 || sample.MaxLossTenths != 45 ||
                sample.Guards != 5 || sample.MinBudgetKbps != 750 || !sample.RouteSummary().Contains("曾选用超清，实际为流畅") ||
                !sample.RouteSummary().Contains("已从中继转为直连"))
                throw new InvalidOperationException("Peak counters or last sampled route were lost.");
            var folder = Path.Combine(profile, "traffic-test");
            Directory.CreateDirectory(folder);
            string file = Path.Combine(folder, "traffic-history.json");
            var history = new List<TrafficHistory.Record>();
            var largest = new TrafficHistory.Record { Started = DateTime.MaxValue.Ticks, Bytes = 9007199254740991L,
                RelayBytes = 9007199254740991L, LastRoute = 3, Probe = "unavailable", RttMs = 600000,
                MaxBufferMs = 600000, MaxLossTenths = 1000, Tries = 4, Mapped = 3,
                Guards = 7, MinBudgetKbps = 79000, Requested = 3, Applied = 4 };
            for (int i = 0; i < 100; ++i) history.Add(largest);
            File.WriteAllText(file, Json.Serialize(history));
            TrafficHistory.Save(folder, largest);
            sample.Bytes = 1;
            TrafficHistory.Save(folder, sample);
            var text = File.ReadAllText(file);
            var stored = Json.Deserialize<List<TrafficHistory.Record>>(text);
            if (text.Contains("private-text") || stored.Count != 100 || stored[0].Probe != "restored" ||
                stored[99].MaxBufferMs != 600000 || new FileInfo(file).Length > 32 * 1024)
                throw new InvalidOperationException("Maximum-sized diagnostics exceeded the bounded history.");
        }

        private static async Task VerifyReturnToDirect(WebView2 browser, string relay)
        {
            // Keep the real observation timer and TURN transport. Only
            // unpin the incumbent after verifying the explicit choice.
            if (await browser.ExecuteScriptAsync("window.requestReceiverRoute(session.id, '" + relay + "')") != "true")
                throw new InvalidOperationException("Could not prepare an active relay test path.");
            const string onRelay = "session === approvedSession && !session.restartRound && !session.recovering && " +
                "session.input.active && session.playoutSample?.path === 'relay' && session.playoutSample.decodedFps > 0";
            for (int i = 0; i < 130 && await browser.ExecuteScriptAsync(onRelay) != "true"; ++i) await Task.Delay(100);
            if (await browser.ExecuteScriptAsync(onRelay + " && session.preferredRoute === '" + relay + "' && !session.nextDirectCheck") != "true")
                throw new InvalidOperationException("A manual relay selection must stay pinned until automatic mode.");
            await browser.ExecuteScriptAsync(@"window.relayPeer = session.peer; window.returnRound = session.nextRound;
                session.preferredRoute = 'auto';");
            var elapsed = System.Diagnostics.Stopwatch.StartNew();
            const string returned = "session === approvedSession && session.nextRound === returnRound + 1 && session.peer !== relayPeer && " +
                "relayPeer.connectionState === 'closed' && session.playoutSample?.path === 'direct' && !session.recovering && " +
                "session.input.active && !session.standby && session.directTries === 0";
            for (int i = 0; i < 140 && await browser.ExecuteScriptAsync(returned) != "true"; ++i) await Task.Delay(100);
            if (await browser.ExecuteScriptAsync(returned) != "true" || elapsed.ElapsedMilliseconds < 3900)
                throw new InvalidOperationException("Direct path return did not finish. " +
                    await browser.ExecuteScriptAsync("[session?.nextRound,returnRound,session?.directTries,session?.playoutSample?.path,session?.playoutSample?.rttMs]"));
            Console.WriteLine("Automatically returned from TURN {0} to a verified direct path after unpinning in {1} ms.",
                relay, elapsed.ElapsedMilliseconds);
        }

        private static async Task VerifyNetworkChanges(WebView2 browser, bool reject)
        {
            // Inject address notifications into this WebView only. Stop one
            // real, decoded standby before commit, then exercise cutover.
            for (int i = 0; i < 70; i++) {
                if (await browser.ExecuteScriptAsync("performance.now() >= session.tryRestartAfter && !session.displayWaiting") == "true") break;
                await Task.Delay(100);
            }
            var result = await browser.ExecuteScriptAsync(@"(() => {
                if (session !== approvedSession || !session.input.active || session.restartRound) return false;
                window.originalPeer = session.peer;
                window.originalRound = session.nextRound;
                window.routeStart = performance.now();
                window.routeTrace = [];
                window.declinedOnce = false;
                window.heldOnOriginal = false;
                window.heldSince = null;
                window.testKey = type => desktop.dispatchEvent(new KeyboardEvent(type, {
                    code: 'KeyB', key: 'b', bubbles: true, cancelable: true
                }));
                if (" + (reject ? "true" : "false") + @") {
                    // An address notification can land just after a previous
                    // negotiation. Hold a real monitor tick behind its cooldown.
                    session.tryRestartAfter = performance.now() + 700;
                    const commit = tryStandbyCommit;
                    tryStandbyCommit = (receiver, path) => {
                        if (receiver === session && receiver.standby === path && path.ready && path.decoded) {
                            tryStandbyCommit = commit;
                            declinedOnce = true;
                            rejectStandby(receiver, path);
                            return;
                        }
                        commit(receiver, path);
                    };
                } else {
                    testKey('keydown');
                    if (!session.input.holding) return false;
                }
                window.receiverPathChanged(session.id);
                window.receiverPathChanged(session.id);
                return true;
            })()");
            if (result != "true") throw new InvalidOperationException("Address change preconditions missing.");
            var timer = System.Diagnostics.Stopwatch.StartNew();
            if (reject) {
                await Task.Delay(310);
                if (await browser.ExecuteScriptAsync("session.networkDue > 0 && !session.restartRound && session.peer === originalPeer && session.input.active") != "true")
                    throw new InvalidOperationException("An address update was lost or interrupted the working route during cooldown.");
                Console.WriteLine("Deferred the network update during cooldown without pausing input.");
            }
            while (timer.ElapsedMilliseconds < 14500) {
                var state = await browser.ExecuteScriptAsync(@"(() => {
                    if (session !== approvedSession || (session.recovering && session.input.active)) return 'unsafe';
                    if (!" + (reject ? "true" : "false") + @" && !heldOnOriginal) {
                        if (!session.input.active || !session.input.holding || session.peer !== originalPeer ||
                            session.standby?.committing) return 'premature-release';
                        if (session.standby?.decoded && session.standby.ready) {
                            heldSince ??= performance.now();
                            if (performance.now() - heldSince >= 240) {
                                testKey('keyup');
                                if (session.input.holding) return 'key-up-lost';
                                heldOnOriginal = true;
                            }
                        }
                        return 'waiting';
                    }
                    if (session.standby || session.restartRound || session.recovering ||
                        session.nextRound === originalRound || !session.input.active) return 'waiting';
                    if (session.nextRound !== originalRound + 1 || document.querySelectorAll('video').length !== 1 ||
                        routeTrace.filter(e => e[0] === 'restartCandidates').length !== 1) return 'duplicate';
                    if (declinedOnce && session.peer === originalPeer && originalPeer.connectionState === 'connected' &&
                        !routeTrace.some(e => e[0] === 'recovering' || e[0] === 'route-changing')) return 'preserved';
                    if (!declinedOnce && session.peer !== originalPeer && session.retiring) return 'waiting';
                    if (!declinedOnce && session.peer !== originalPeer && originalPeer.connectionState === 'closed' &&
                        routeTrace.some(e => e[0] === 'route-changing') && !routeTrace.some(e => e[0] === 'recovering'))
                        return 'migrated';
                    return 'unexpected';
                })()");
                if (state == (reject ? "\"preserved\"" : "\"migrated\"")) {
                    Console.WriteLine("Duplicate address updates, connection {0} after {1} ms.", state, timer.ElapsedMilliseconds);
                    return;
                }
                if (state != "\"waiting\"") throw new InvalidOperationException("Address change failed " + state);
                await Task.Delay(80);
            }
            throw new TimeoutException("Address change timed out. " + await browser.ExecuteScriptAsync("routeTrace"));
        }

        // Only the isolated synthetic host, with no OS input device.
        // Synthetic DOM events have no OS pointer to capture.
        private const string SyntheticClick = @"() => {
            if (!session?.input.active || session.recovering) return false;
            const rect = desktop.getBoundingClientRect();
            desktop.setPointerCapture = () => {};
            try {
                for (const type of ['pointerdown','pointerup']) {
                    desktop.dispatchEvent(new PointerEvent(type, {
                        pointerType: 'mouse', pointerId: 1, button: 0, buttons: type === 'pointerdown' ? 1 : 0,
                        clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2, cancelable: true
                    }));
                }
            } finally { delete desktop.setPointerCapture; }
            return true;
        }";

        private static string FrameTrace(bool enabled)
        {
            return enabled ? @"window.trialFrames = { start: performance.timeOrigin + start, frames: [], clicks: [],
                add(frame) {
                    if (this.frames.length >= 15000) return;
                    const s = session?.playoutSample;
                    this.frames.push([frame.rtpTimestamp, Math.round(performance.now() - start), frame.width,
                        Number.isFinite(frame.receiveTime) ? Math.round(frame.receiveTime - start) : null,
                        Math.round(frame.processingDuration * 1000), s?.bufferMs, s?.rttMs, s?.videoKbps,
                        session?.playoutMode, s?.nacksPerSecond, s?.decodedFps, s?.lossPercent, s?.jitterMs,
                        s?.videoPacketsPerSecond]);
                }
            }" : "null";
        }

        private static async Task VerifyVideoSwitches(WebView2 browser, string folder, ComboBox rate, ComboBox fps,
                                                       ComboBox size, bool trace)
        {
            rate.SelectedValue = fps.SelectedValue = size.SelectedValue = "2";
            await Task.Delay(2800);
            if (await browser.ExecuteScriptAsync(@"(() => {
                if (!screenVideo.requestVideoFrameCallback || screenVideo.videoWidth !== 1920 ||
                    !session?.input.active || !session.input.setMappedKeys([65])) return false;
                const click = " + SyntheticClick + @";
                const start = performance.now();
                const trace = " + FrameTrace(trace) + @";
                const row = window.switchTrial = { start, switches: [], last: 0, gap: 0, frames: 0, missing: 0,
                    released: false, skipped: 0, taps: 0, releases: [] };
                const record = type => row.releases.push([type, Math.round(performance.now() - start)]);
                window.addEventListener('blur', () => record('blur'));
                window.chrome.webview.addEventListener('message', event => {
                    if (event.data?.type === 'release') record('release');
                });
                const frame = (_, f) => {
                    const elapsed = Math.round(performance.now() - start);
                    trace?.add(f);
                    row.gap = Math.max(row.gap, elapsed - row.last);
                    row.last = elapsed;
                    row.frames++;
                    const target = row.switches.at(-1);
                    if (target) {
                        if (target.delay == null && f.width === target.width)
                            target.delay = elapsed - target.at;
                        const v = session?.appliedVideo;
                        if (f.width === target.width && v?.fpsApplied === target.fps && v.rateApplied === target.rate &&
                            !session.pendingQuality && !session.pendingResolution && target.edit != null && !target.applied) {
                            target.applied = true;
                            target.appliedDelay = elapsed - target.edit;
                        }
                    }
                    row.callback = screenVideo.requestVideoFrameCallback(frame);
                };
                row.callback = screenVideo.requestVideoFrameCallback(frame);
                row.timer = setInterval(() => {
                    if (!session?.input.active) row.missing++;
                    if (!session?.input.holding) row.released = true;
                    const at = performance.now() - start;
                    if (click()) {
                        row.taps++;
                        trace?.clicks.push(at);
                    } else row.skipped++;
                }, 120);
                window.expectVideo = (rate, fps, width, scrolling = false) => {
                    const at = Math.round(performance.now() - start);
                    row.switches.push({ rate, fps, width, at, edit: scrolling ? null : at,
                        delay: null, applied: false, appliedDelay: null });
                };
                window.lastVideoEdit = () => row.switches.at(-1).edit = Math.round(performance.now() - start);
                return true;
            })()") != "true") throw new InvalidOperationException("Missing initial Full HD video, callback or controls.");
            // Exercise the actual WPF selectors. Change all three together
            // while one key stays down on the inert host.
            foreach (var plan in new[] { "111", "442", "220", "342", "141", "220", "442", "111", "240", "322" }) {
                int width = new[] { 960, 1280, 1920 }[plan[2] - '0'];
                int cadence = new[] { 15, 24, 30, 120, 60 }[plan[1] - '0'];
                await browser.ExecuteScriptAsync(String.Format(CultureInfo.InvariantCulture,
                    "expectVideo({0},{1},{2})", plan[0], cadence, width));
                rate.SelectedValue = plan[0].ToString();
                fps.SelectedValue = plan[1].ToString();
                size.SelectedValue = plan[2].ToString();
                await Task.Delay(1700);
            }
            // A quick scroll through the choices can outpace the path RTT.
            // Only the final choice needs to settle, input must stay live.
            await browser.ExecuteScriptAsync("expectVideo(4, 60, 1280, true)");
            foreach (var plan in new[] { "110", "341", "222", "440", "112", "441" }) {
                if (plan == "441") await browser.ExecuteScriptAsync("lastVideoEdit()");
                rate.SelectedValue = plan[0].ToString();
                fps.SelectedValue = plan[1].ToString();
                size.SelectedValue = plan[2].ToString();
                await Task.Delay(35);
            }
            await Task.Delay(2000);
            string result = await browser.ExecuteScriptAsync(@"(() => {
                const row = switchTrial;
                clearInterval(row.timer);
                screenVideo.cancelVideoFrameCallback(row.callback);
                row.gap = Math.max(row.gap, Math.round(performance.now() - row.start) - row.last);
                row.settled = session?.videoSettings?.rate === '4' && session.videoSettings.fps === '4' &&
                    session.resolutionMode === '1' && screenVideo.videoWidth === 1280 && !session.pendingQuality &&
                    !session.pendingResolution;
                row.ready = !!session?.input.active && session.input.holding && session.input.setMappedKeys([]);
                return row;
            })()");
            Console.WriteLine("WebView2 switches " + result);
            File.WriteAllText(Path.Combine(folder, "switches.json"), result);
            if (trace) File.WriteAllText(Path.Combine(folder, "frames.json"),
                await browser.ExecuteScriptAsync("({...trialFrames, switches:switchTrial.switches})"));
            await Task.Delay(450);
        }

        // Generate input only in the approved synthetic page. Stamp each
        // sample, its actual data channel write and the returned sequence.
        private static async Task VerifyMotion(WebView2 browser, string folder)
        {
            await Task.Delay(2100);
            if (await browser.ExecuteScriptAsync(@"(() => {
                const stream = label => session?.channels.bindings?.find(b => b.label === label)?.stream;
                const moves = stream('romate-motion/1'), replies = stream('romate-cursor/1');
                if (!moves || !replies || !session.input.active) return false;
                if (!screenVideo.requestVideoFrameCallback) return false;
                const row = window.pacedMouse = { origin: performance.timeOrigin, runs: [], frames: [], done: false };
                const videoFrame = (now, meta) => {
                    row.frames.push([now, meta.width]);
                    if (!row.done) screenVideo.requestVideoFrameCallback(videoFrame);
                };
                screenVideo.requestVideoFrameCallback(videoFrame);
                const send = moves.send;
                const rates = [60, 120, 144, 240];
                let run;
                moves.send = data => {
                    const at = performance.now();
                    send(data);
                    if (run && data.byteLength === 12) {
                        const n = new DataView(data).getUint32(4, true);
                        run.writes.push([n, at, run.events.length - 1]);
                    }
                };
                const reply = e => {
                    if (!run || e.data?.byteLength !== 15) return;
                    const n = new DataView(e.data).getUint32(11, true);
                    if (n) run.acks.push([n, performance.now()]);
                };
                replies.addEventListener('message', reply);
                const begin = () => {
                    if (!rates.length) {
                        moves.send = send;
                        replies.removeEventListener('message', reply);
                        row.done = session?.input.active && !session.input.holding;
                        return;
                    }
                    const hz = rates.shift(), rect = desktop.getBoundingClientRect();
                    run = { hz, events: [], writes: [], acks: [] };
                    row.runs.push(run);
                    const start = performance.now();
                    let deadline = start;
                    const next = () => {
                        const now = performance.now();
                        if (!session?.input.active || session.input.holding) return;
                        if (now - start >= 4000) { setTimeout(begin, 400); return; }
                        run.events.push(now);
                        desktop.dispatchEvent(new PointerEvent('pointermove', {
                            pointerType: 'mouse', pointerId: 1, buttons: 0,
                            clientX: rect.left + (.5 + .15 * Math.sin((now - start) / 300)) * rect.width,
                            clientY: rect.top + rect.height / 2
                        }));
                        deadline += 1000 / hz;
                        if (deadline < now) deadline = now + 1000 / hz;
                        setTimeout(next, Math.max(0, Math.round(deadline - performance.now())));
                    };
                    next();
                };
                begin();
                return true;
            })()") != "true") throw new InvalidOperationException("No synthetic motion session.");
            await Task.Delay(20500);
            File.WriteAllText(Path.Combine(folder, "motion.json"), await browser.ExecuteScriptAsync("pacedMouse"));
        }

        // Physical mouse hovers have no ordered end-of-gesture event.
        // The host uses only an inert sink. Time from DOM dispatch to the
        // first matching input sequence in a real WebView2 cursor packet.
        private static async Task VerifyHover(WebView2 browser, string folder)
        {
            await Task.Delay(2100);
            if (await browser.ExecuteScriptAsync(@"(() => {
                const c = session?.channels.bindings?.find(b => b.label === 'romate-cursor/1')?.stream;
                if (!session?.input.active || !c) return false;
                const row = window.hovers = { starts: [], replies: [], ready: true };
                c.addEventListener('message', e => {
                    if (e.data?.byteLength !== 15) return;
                    const n = new DataView(e.data).getUint32(11, true);
                    if (n && n === row.starts.length && row.replies[n - 1] == null)
                        row.replies[n - 1] = Math.round(performance.now() - row.starts[n - 1]);
                });
                const next = () => {
                    if (!session?.input.active || session.input.holding) return row.ready = false;
                    const rect = desktop.getBoundingClientRect();
                    const x = row.starts.length % 2 ? .62 : .38;
                    row.starts.push(performance.now());
                    desktop.dispatchEvent(new PointerEvent('pointermove', {
                        pointerType: 'mouse', pointerId: 1, buttons: 0,
                        clientX: rect.left + x * rect.width, clientY: rect.top + rect.height / 2
                    }));
                    if (row.starts.length < 24) setTimeout(next, 410);
                };
                next();
                return true;
            })()") != "true") throw new InvalidOperationException("No synthetic hover session.");
            await Task.Delay(11000);
            string result = await browser.ExecuteScriptAsync("hovers");
            File.WriteAllText(Path.Combine(folder, "hover.json"), result);
        }

        private static async Task VerifyPlayout(ControllerWindow window, WebView2 browser, string profile, string folder, bool trace)
        {
            var rate = Field<ComboBox>(window, "rateChoice");
            var fps = Field<ComboBox>(window, "fpsChoice");
            var size = Field<ComboBox>(window, "resolutionChoice");
            if (!rate.IsEnabled || !size.IsEnabled || !fps.IsEnabled)
                throw new InvalidOperationException("Missing video controls.");
            if (profile == "hover") { await VerifyHover(browser, folder); return; }
            if (profile == "motion") { await VerifyMotion(browser, folder); return; }
            if (profile == "switches") {
                await VerifyVideoSwitches(browser, folder, rate, fps, size, trace);
                return;
            }
            bool rescue = profile == "bucket" || profile == "loss8";
            // Include both ends of the fixed window in the maximum gap.
            // A freeze that never ends must not disappear from the result.
            if (await browser.ExecuteScriptAsync(@"(() => {
                if (!screenVideo.requestVideoFrameCallback) return false;
                const click = " + SyntheticClick + @";
                const start = performance.now();
                const trace = " + FrameTrace(trace) + @";
                const row = window.playoutTrial = {frames:0, gap:0, last:30000, taps:0, skipped:0, full:false,
                    protected:false, low:false, finalFull:false, finalTime:0};
                const next = (at, frame) => {
                    const t = Math.round(at - start);
                    trace?.add(frame);
                    if (t >= 18000 && t < 27000 && frame.width === 1920) row.full = true;
                    if (t >= 30000 && t < 61000) {
                        row.frames++;
                        row.gap = Math.max(row.gap, t - row.last);
                        row.last = t;
                        if (frame.width < 1920) row.low = true;
                        if (session?.guard?.constrained) row.protected = true;
                    }
                    if (t >= 75000) { row.finalFull = frame.width === 1920; row.finalTime = t; }
                    if (t < 85000) row.id = screenVideo.requestVideoFrameCallback(next);
                };
                row.id = screenVideo.requestVideoFrameCallback(next);
                row.timer = setInterval(() => {
                    const t = performance.now() - start;
                    if (t > 60000) {
                        clearInterval(row.timer);
                        row.rolling = session?.input.clickStats();
                    } else if (t >= 30000) {
                        if (click()) {
                            row.taps++;
                            if (trace) trace.clicks.push(t);
                        } else row.skipped++;
                    }
                }, 720);
                return true;
            })()") != "true") throw new InvalidOperationException("Frame timing unavailable");
            await Task.Delay(2000);
            size.SelectedValue = "1";
            await Task.Delay(1000);
            rate.SelectedValue = "3";
            await Task.Delay(1000);
            fps.SelectedValue = "2";
            await Task.Delay(2000);
            if (rescue) await browser.ExecuteScriptAsync("requestStallRescue(session, performance.now())");
            await Task.Delay(10000);
            size.SelectedValue = "2";
            await Task.Delay(31000);
            if (rescue) rate.SelectedValue = "1";
            await Task.Delay(36000);
            string result = await browser.ExecuteScriptAsync(@"(() => {
                const row = playoutTrial;
                clearInterval(row.timer);
                screenVideo.cancelVideoFrameCallback(row.id);
                row.gap = Math.max(row.gap, 61000 - row.last);
                row.ready = !!session?.input.active && !session.recovering;
                row.request = [session?.videoSettings?.rate,session?.videoSettings?.fps,session?.resolutionMode].join('/');
                return row;
            })()");
            Console.WriteLine("WebView2 synthetic playout " + profile + " " + result);
            if (trace) File.WriteAllText(Path.Combine(folder, "frames.json"),
                await browser.ExecuteScriptAsync("window.trialFrames"));
            File.WriteAllText(Path.Combine(folder, "playout.json"), result);
            var row = Json.Deserialize<Dictionary<string, object>>(result);
            if (row == null || !(bool)row["full"] || !(bool)row["finalFull"] || !(bool)row["ready"] ||
                (int)row["finalTime"] < 80500 || (int)row["skipped"] != 0 || (int)row["taps"] < 40 ||
                (int)row["frames"] < 310 || (int)row["gap"] > 4000 ||
                (string)row["request"] != (rescue ? "1/2/2" : "3/2/2") ||
                (profile.EndsWith("bucket") && (!(bool)row["protected"] || !(bool)row["low"])) ||
                (profile == "clear" && ((bool)row["protected"] || (bool)row["low"])))
                throw new InvalidOperationException("Full HD recovery, continuity or selection check failed.");
        }

        private static async Task VerifyPictureFeedback(ControllerWindow window, WebView2 browser)
        {
            for (int i = 0; i < 3; ++i) {
                if (await browser.ExecuteScriptAsync("(" + SyntheticClick + ")()") != "true")
                    throw new InvalidOperationException("Synthetic mouse unavailable");
                await Task.Delay(820);
            }
            for (int i = 0; i < 35; ++i) {
                if (Field<TextBlock>(window, "details").Text.Contains("P50 / P95 / P99") &&
                    await browser.ExecuteScriptAsync("session.input.clickStats()?.pictureAcks >= 2") == "true") {
                    Console.WriteLine("Synthetic click timing measured and visible: " +
                        await browser.ExecuteScriptAsync("session.input.clickStats()"));
                    return;
                }
                await Task.Delay(110);
            }
            throw new InvalidOperationException("Missing post-input frame timing: " +
                await browser.ExecuteScriptAsync("session.input.clickStats()"));
        }

        private static async Task VerifyIncumbent(WebView2 browser, bool delayAnswer)
        {
            // Stop responding to heartbeat challenges only in the test
            // WebView. Let the incumbent recover while signaling is pending,
            // or when a real second peer has a picture and a challenge.
            var started = await browser.ExecuteScriptAsync(@"(() => {
                if (!session?.handoff || !session.canRestart || !session.input.active || session.restartRound) return false;
                const r = session, peer = r.peer, round = r.nextRound;
                const probe = receiveProbe, answer = window.acceptReceiverRestart, commit = tryStandbyCommit;
                const early = " + (delayAnswer ? "true" : "false") + @";
                let pending, blocked, at, resumed, finished;
                receiveProbe = (s, channel, data) => {
                    if (!blocked && s === r && typeof data === 'string' && data.startsWith('probe/')) return true;
                    return probe(s, channel, data);
                };
                window.acceptReceiverRestart = (...args) => {
                    if (!early) return answer(...args);
                    if (args[1] !== round || args[2] === 'handoff-unavailable/1') return;
                    pending = args; blocked = r.standby; at = performance.now();
                };
                tryStandbyCommit = (s, path) => {
                    if (s !== r || early) return commit(s, path);
                    if (!blocked && path.ready && path.decoded) {
                        blocked = path; at = performance.now();
                    }
                };
                window.checkIncumbent = () => {
                    if (r !== session || peer !== r.peer || r.standby?.committing || r.recovering && r.input.active) return -1;
                    if (!blocked || r.recovering || !r.input.active) return 0;
                    if (!resumed) {
                        resumed = Math.max(1, Math.round(performance.now() - at));
                        if (pending) {
                            if (r.nextRound !== round || r.restartRound !== round) return -2;
                            answer(...pending);
                        }
                    }
                    if (r.standby || r.restartRound) return 0;
                    if (blocked.peer.connectionState !== 'closed' || r.nextRound !== round + 1 ||
                        document.querySelectorAll('video').length !== 1) return -3;
                    finished ??= performance.now();
                    if (performance.now() - finished < 200) return 0;
                    receiveProbe = probe; tryStandbyCommit = commit; window.acceptReceiverRestart = answer;
                    delete window.checkIncumbent;
                    return resumed;
                };
                return true;
            })()");
            if (started != "true") throw new InvalidOperationException("Original path preconditions missing");
            for (int i = 0; i < 145; ++i) {
                var result = Int32.Parse(await browser.ExecuteScriptAsync("window.checkIncumbent()"));
                if (result < 0) throw new InvalidOperationException("Unsafe incumbent recovery step " + result);
                if (result > 0) {
                    Console.WriteLine("Original path recovered in {0} ms after allowing fresh probes, {1}.",
                        result, delayAnswer ? "standby answer delayed" : "standby already decoded");
                    return;
                }
                await Task.Delay(100);
            }
            throw new InvalidOperationException("The incumbent waited for a parked standby");
        }

        private static async Task VerifyRestart(WebView2 browser, bool requireRelay)
        {
            for (int i = 0; i < 50 && await browser.ExecuteScriptAsync("session.canRestart && session.input.active") != "true"; i++)
                await Task.Delay(100);
            // A standby consumes the signaling round before it decodes a frame.
            // Keep the old path's probes blocked until the requested round has
            // actually taken over. Early recovery has its own incumbent test.
            // Never override the ICE configuration or route selection.
            string started = await browser.ExecuteScriptAsync(@"(() => {
                if (!session.canRestart || !session.input.active) return false;
                window.originalSession = session;
                window.originalRound = session.nextRound;
                const resumeRound = originalRound + " + (requireRelay ? "2" : "1") + @";
                const handle = receiveProbe;
                window.restartTest = { blocked: 0, late: 0, rounds: 0, relayPolicy: false };
                receiveProbe = (receiver, channel, message) => {
                    if (receiver === originalSession && typeof message === 'string' && message.startsWith('probe/')) {
                        if (receiver.nextRound < resumeRound || receiver.restartRound || receiver.standby) {
                            restartTest.blocked++;
                            if (receiver.nextRound >= resumeRound) restartTest.late++;
                            return true;
                        }
                        restartTest.rounds = receiver.nextRound - originalRound;
                        restartTest.relayPolicy = receiver.peer.getConfiguration().iceTransportPolicy === 'relay';
                        receiveProbe = handle;
                    }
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
                    string proof = await browser.ExecuteScriptAsync("window.restartTest");
                    Console.WriteLine("Heartbeat restored on " + proof);
                    var evidence = Json.Deserialize<Dictionary<string, object>>(proof);
                    if ((int)evidence["blocked"] == 0 || (int)evidence["rounds"] < (requireRelay ? 2 : 1) ||
                        (bool)evidence["relayPolicy"] != requireRelay)
                        throw new InvalidOperationException("Missing evidence of the expected recovery policy.");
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
