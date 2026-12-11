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
                        var settings = Field<System.Windows.Controls.Primitives.ToggleButton>(controller, "settings");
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
