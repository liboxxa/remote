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
            Exception failure = null;
            var deadline = DateTime.UtcNow.AddSeconds(45);
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(200) };
            controller.Closed += delegate {
                if (failure == null) {
                    try {
                        var history = Json.Deserialize<List<TrafficHistory.Record>>(File.ReadAllText(Path.Combine(profile, "traffic-history.json")));
                        if (history.Count == 0 || history[0].Bytes <= 0 || history[0].RelayBytes != 0 || history[0].Sharing)
                            throw new InvalidOperationException("Windows did not save direct controller traffic with zero TURN bytes.");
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
                timer.Stop();
                bool viewing = values.ContainsKey("viewOnly") && (bool)values["viewOnly"];
                bool inputExpected = !viewing;
                try {
                    if (status.Text.StartsWith("键鼠控制") != inputExpected || !status.Text.Contains((string)values["route"]))
                        throw new InvalidOperationException("Unexpected Windows session authorization or path: " + status.Text);
                    if (traffic.Visibility != Visibility.Visible || traffic.Text.Contains("—") || !traffic.Text.EndsWith("服务器≈0 B"))
                        throw new InvalidOperationException("Unreported Windows direct traffic: " + traffic.Text);
                    Console.WriteLine("Windows decoded video and showed the authorized scope and ICE route.");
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
                        string selected = "session.videoSettings?.fps === '" + fpsMode +
                            "' && session.videoSettings?.rate === '2' && session.resolutionMode === '2'";
                        for (int i = 0; i < 60 && await browser.ExecuteScriptAsync(selected) != "true"; i++)
                            await Task.Delay(100);
                        if (await browser.ExecuteScriptAsync(selected) != "true")
                            throw new InvalidOperationException("Windows sidebar choices were not acknowledged: " +
                                await browser.ExecuteScriptAsync("[session.qualityTiers,session.videoSettings,session.resolutionMode,session.pendingQuality,session.pendingResolution]"));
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
                    if (inputExpected && values.ContainsKey("x")) {
                        int x = Convert.ToInt32(values["x"], CultureInfo.InvariantCulture);
                        int y = Convert.ToInt32(values["y"], CultureInfo.InvariantCulture);
                        int width = Convert.ToInt32(values["width"], CultureInfo.InvariantCulture);
                        int height = Convert.ToInt32(values["height"], CultureInfo.InvariantCulture);
                        await VerifyInput(browser, x, y, width, height, (string)values["events"]);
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

        private static async Task VerifyInput(WebView2 browser, int x, int y, int width, int height, string events)
        {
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
            await VerifyVideoCursor(browser, local, x, y, width, height);
            foreach (string type in new[] { "mouseMoved", "mousePressed", "mouseReleased" }) {
                await browser.CoreWebView2.CallDevToolsProtocolMethodAsync("Input.dispatchMouseEvent",
                    Json.Serialize(new { type, x = local[0], y = local[1], button = type == "mouseMoved" ? "none" : "left", clickCount = 1 }));
            }
            await AwaitEvent(events, "left-up");
            await browser.ExecuteScriptAsync(@"for (const character of 'romate-smoke') {
                const video = document.querySelector('video');
                const code = character === '-' ? 'Minus' : 'Key' + character.toUpperCase();
                for (const type of ['keydown','keyup']) video.dispatchEvent(new KeyboardEvent(type, { code, key: character, bubbles: true }));
            } ");
            await AwaitEvent(events, "expected-text");
        }

        private static async Task VerifyVideoCursor(WebView2 browser, double[] local, int x, int y, int width, int height)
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
            for (int point = 0; point < 2; point++) {
                await browser.CoreWebView2.CallDevToolsProtocolMethodAsync("Input.dispatchMouseEvent",
                    Json.Serialize(new { type = "mouseMoved", x = local[0] + point * 96 * scale, y = local[1] }));
                var until = DateTime.UtcNow.AddSeconds(5);
                while (true) {
                    var contrast = Json.Deserialize<int[]>(await browser.ExecuteScriptAsync(sample));
                    if (contrast[point] >= 80 && contrast[1-point] <= 40) break;
                    if (DateTime.UtcNow >= until) {
                        NativePoint pos;
                        GetPhysicalCursorPos(out pos);
                        throw new InvalidOperationException("Missing or stale remote Windows cursor in WebView2: " +
                            String.Join(",", contrast) + "; native=" + pos.X + "," + pos.Y + "; expected=" + (x+point*96) + "," + y +
                            "; extra layer hidden=" + await browser.ExecuteScriptAsync("document.querySelector('#remote-cursor').hidden"));
                    }
                    await Task.Delay(100);
                }
            }
            Console.WriteLine("WebView2 decoded the moving Windows cursor and cleared its previous location.");
        }

        [System.Runtime.InteropServices.StructLayout(System.Runtime.InteropServices.LayoutKind.Sequential)]
        private struct NativePoint { public int X, Y; }
        [System.Runtime.InteropServices.DllImport("user32.dll")]
        private static extern bool GetPhysicalCursorPos(out NativePoint point);

        private static async Task AwaitEvent(string file, string wanted)
        {
            var until = DateTime.UtcNow.AddSeconds(6);
            while (DateTime.UtcNow < until) {
                if (Array.IndexOf(File.ReadAllLines(file), wanted) >= 0) return;
                await Task.Delay(50);
            }
            throw new InvalidOperationException("Missing event in the dedicated editor: " + wanted);
        }
    }
}
