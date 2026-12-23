using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Media;
using System.Windows.Threading;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.Wpf;

namespace Romate.Desktop
{
    internal sealed partial class DesktopHost
    {
        private ControllerWindow controllerWindow;

        private void OpenController(string code)
        {
            if (controllerWindow != null) { controllerWindow.Activate(); return; }
            string origin = Ui<TextBox>("SignalAddress").Text.Trim();
            if (origin.Length == 0) { Detail("信令服务尚未配置。"); return; }
            controllerWindow = new ControllerWindow(window, ProgramPath("romate-lan-host.exe"), origin,
                Ui<TextBox>("CertificatePath").Text.Trim(), ProfileDirectory, code, deviceCode,
                () => Ui<CheckBox>("AutoPlayRemoteAudio").IsChecked == true);
            controllerWindow.ConnectedDevice += delegate(string connected) { RememberControllerDevice(origin, connected); };
            controllerWindow.Closed += delegate { controllerWindow = null; TryAutomaticUpdate(); };
            controllerWindow.Show();
        }
    }

    internal sealed class ControllerWindow : Window
    {
        private const string PageOrigin = "https://receiver.romate.invalid";
        private const string Page = PageOrigin + "/receiver.html";
        private static readonly Regex DeviceCode = new Regex(@"\A[1-9][0-9]{8}\z");
        private static readonly Regex ClipboardEpoch = new Regex(@"\A[0-9a-f]{16}\z");
        private static readonly Dictionary<string, string> Assets = new Dictionary<string, string> {
            { "/receiver.html", "text/html" }, { "/receiver.css", "text/css" },
            { "/receiver.js", "text/javascript" }, { "/receiver-stats.js", "text/javascript" },
            { "/desktop-input.js", "text/javascript" }, { "/file-transfer.js", "text/javascript" }
        };
        private readonly string program, signal, certificate, profile, localCode;
        private readonly Func<bool> autoPlayAudio;
        private readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength = 128 * 1024 };
        private readonly WebView2 browser = new WebView2 { Visibility = Visibility.Hidden };
        private readonly TextBox codeInput = new TextBox { MaxLength = 63, MinHeight = 34, Margin = new Thickness(0, 6, 0, 13) };
        private readonly PasswordBox password = new PasswordBox { MaxLength = 128, MinHeight = 34, Margin = new Thickness(0, 6, 0, 13) };
        private readonly TextBlock status = new TextBlock { TextWrapping = TextWrapping.Wrap, VerticalAlignment = VerticalAlignment.Center };
        private readonly TextBlock trafficStatus = new TextBlock { TextWrapping = TextWrapping.Wrap, Visibility = Visibility.Collapsed };
        private readonly StackPanel form = new StackPanel { MaxWidth = 376, Width = 340,
            HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center };
        private readonly Button disconnect = new Button { Content = "断开", IsEnabled = false, Padding = new Thickness(12, 5, 12, 5) };
        private readonly CheckBox sync = new CheckBox { Content = "剪贴板同步", IsChecked = true, IsEnabled = false, VerticalAlignment = VerticalAlignment.Center };
        private readonly CheckBox sound = new CheckBox { Content = "播放远端声音", IsEnabled = false, VerticalAlignment = VerticalAlignment.Center };
        private readonly Button privacy = new Button { Content = "开启隐私屏", Visibility = Visibility.Collapsed,
            Margin = new Thickness(0, 16, 0, 0), Padding = new Thickness(8, 6, 8, 6),
            ToolTip = "遮挡被控电脑的显示器，保留本机共享提示、退出和断开按钮。" };
        private string privacyState = "";
        private readonly ToggleButton settings = new ToggleButton {
            Content = "会话设置", IsEnabled = false, Padding = new Thickness(12, 5, 12, 5) };
        private readonly ComboBox rateChoice = new ComboBox(), fpsChoice = new ComboBox(), resolutionChoice = new ComboBox();
        private bool syncingVideoSettings;
        private readonly TaskCompletionSource<bool> pageReady = new TaskCompletionSource<bool>();
        private readonly DispatcherTimer clipboard = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(400) };
        private Process worker;
        private StreamWriter commands;
        private Task browserSetup;
        private string browserFolder;
        private object pendingCandidates;
        private int generation;
        private TrafficHistory.Record traffic;
        private bool ended, starting, sharing, peerSync, closingBrowser, closeReady;
        private string epoch = "", receivedText;
        private string targetCode;
        private uint clipboardSequence;
        internal event Action<string> ConnectedDevice;

        internal ControllerWindow(Window owner, string program, string signal, string certificate, string profile,
                                  string code, string localCode, Func<bool> autoPlayAudio)
        {
            this.program = program; this.signal = signal; this.certificate = certificate;
            this.profile = profile; this.localCode = localCode;
            this.autoPlayAudio = autoPlayAudio;
            Owner = owner;
            Title = "Romate · 远程控制";
            Width = 1000; Height = 660; MinWidth = 510; MinHeight = 405;
            WindowStartupLocation = WindowStartupLocation.CenterOwner;
            FontFamily = owner.FontFamily; FontSize = 14;
            Background = new SolidColorBrush(Color.FromRgb(243, 246, 249));
            codeInput.Text = code ?? "";
            System.Windows.Automation.AutomationProperties.SetName(codeInput, "设备 ID 或邀请链接");
            System.Windows.Automation.AutomationProperties.SetName(password, "设备连接密码");
            var root = new DockPanel();
            var bar = new DockPanel { Margin = new Thickness(14, 8, 14, 8), LastChildFill = true };
            DockPanel.SetDock(bar, Dock.Top);
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            DockPanel.SetDock(actions, Dock.Right);
            var history = new Button { Content = "流量记录", Padding = disconnect.Padding };
            history.Click += delegate { TrafficHistory.Show(this, profile); };
            foreach (var item in new FrameworkElement[] { history, settings, disconnect }) {
                item.Margin = new Thickness(12, 0, 0, 0); actions.Children.Add(item);
            }
            var indicators = new StackPanel { VerticalAlignment = VerticalAlignment.Center };
            indicators.Children.Add(status); indicators.Children.Add(trafficStatus);
            bar.Children.Add(actions); bar.Children.Add(indicators); root.Children.Add(bar);
            var sidebar = new StackPanel { Width = 164, Margin = new Thickness(16, 12, 12, 12) };
            var scroller = new ScrollViewer { Content = sidebar, Visibility = Visibility.Collapsed,
                VerticalScrollBarVisibility = ScrollBarVisibility.Auto, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
            DockPanel.SetDock(scroller, Dock.Right);
            root.Children.Add(scroller);
            sidebar.Children.Add(new TextBlock { Text = "会话设置", FontSize = 18, FontWeight = FontWeights.SemiBold });
            sound.Margin = sync.Margin = new Thickness(0, 16, 0, 0);
            sidebar.Children.Add(sound);
            sidebar.Children.Add(sync);
            sidebar.Children.Add(privacy);
            privacy.Click += delegate {
                if (!sharing || !privacy.IsEnabled) return;
                privacy.IsEnabled = false;
                Post("privacy", privacyState == "off");
            };
            AddVideoChoice(sidebar, rateChoice, "画质", "rate", "a01243", new[] { "自动", "流畅", "均衡", "清晰", "高清", "超清" });
            AddVideoChoice(sidebar, fpsChoice, "帧率", "fps", "a01243", new[] { "自动", "15 FPS", "24 FPS", "30 FPS", "60 FPS", "120 FPS" });
            AddVideoChoice(sidebar, resolutionChoice, "分辨率", "resolution", "a012", new[] { "自动", "50%（省流）", "67%（均衡）", "最高" });
            settings.Checked += delegate { scroller.Visibility = Visibility.Visible; };
            settings.Unchecked += delegate { scroller.Visibility = Visibility.Collapsed; };
            var content = new Grid();
            content.Children.Add(browser);
            form.Children.Add(new TextBlock { Text = "设备 ID 或邀请链接" });
            form.Children.Add(codeInput);
            form.Children.Add(new TextBlock { Text = "设备连接密码" });
            form.Children.Add(password);
            var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            var request = new Button { Content = "申请连接", Padding = new Thickness(13, 6, 13, 6) };
            var connect = new Button { Content = "连接", IsDefault = true, Padding = request.Padding, Margin = new Thickness(8, 0, 0, 0) };
            buttons.Children.Add(request); buttons.Children.Add(connect); form.Children.Add(buttons);
            content.Children.Add(form); root.Children.Add(content); Content = root;
            connect.Click += delegate { Start(false, false); };
            request.Click += delegate { Start(false, true); };
            disconnect.Click += delegate { Finish("已断开。", true); };
            sync.Checked += delegate { ClipboardPreference(); };
            sync.Unchecked += delegate { ClipboardPreference(); };
            sound.Checked += delegate { Post("audio", true); };
            sound.Unchecked += delegate { Post("audio", false); };
            clipboard.Tick += delegate { PollClipboard(); };
            System.Net.NetworkInformation.NetworkChange.NetworkAddressChanged += NetworkAddressChanged;
            Loaded += delegate {
                // Prepare only the embedded local page. No peer, credentials or
                // directory lookup until the user initiates a connection.
                if (browserSetup == null) browserSetup = SetupBrowser();
                if (codeInput.Text.Length != 0) Start(true, false);
                else codeInput.Focus();
            };
            Closing += async delegate(object sender, System.ComponentModel.CancelEventArgs args) {
                if (closeReady || browser.CoreWebView2 == null || !sharing) return;
                args.Cancel = true;
                if (closingBrowser) return;
                closingBrowser = true;
                try {
                    await Task.WhenAny(browser.ExecuteScriptAsync("window.stopReceiver()"), Task.Delay(800));
                    await Task.Delay(160);
                } catch (InvalidOperationException) { }
                closeReady = true;
                Close();
            };
            Closed += delegate {
                System.Net.NetworkInformation.NetworkChange.NetworkAddressChanged -= NetworkAddressChanged;
                ended = true; pageReady.TrySetCanceled(); Finish("", true); browser.Dispose();
                // The WebView2 browser process can still be flushing this profile.
                if (browserFolder != null) {
                    try { Directory.SetLastWriteTimeUtc(browserFolder, DateTime.UtcNow); }
                    catch (IOException) { }
                    catch (UnauthorizedAccessException) { }
                }
            };
        }

        private void NetworkAddressChanged(object sender, EventArgs args)
        {
            Dispatcher.BeginInvoke(new Action(() => { if (sharing && !ended) Post("network-change", null); }));
        }

        private async void Start(bool automatic, bool approval)
        {
            if (worker != null || starting || ended) return;
            string code = codeInput.Text.Trim();
            const string invite = "romate://connect/";
            if (code.StartsWith(invite, StringComparison.OrdinalIgnoreCase)) code = code.Substring(invite.Length);
            if (!DeviceCode.IsMatch(code) || code == localCode) {
                status.Text = code == localCode ? "请选择另一台 Windows 设备。" : "请输入九位设备 ID。";
                return;
            }
            if (!automatic && !approval && password.Password.Length == 0) automatic = true;
            string secret = approval || automatic ? "" : password.Password;
            int attempt = ++generation;
            traffic = TrafficHistory.Start(false);
            targetCode = code;
            starting = true;
            form.Visibility = Visibility.Collapsed;
            disconnect.IsEnabled = true;
            status.Text = "正在连接…";
            try {
                var loading = browserSetup ?? (browserSetup = SetupBrowser());
                if (loading.IsCompleted) await loading;
                // After explicit connection, overlap the directory round trips
                // with WebView2 startup. No SDP can leave until the page is ready.
                var process = new Process { StartInfo = new ProcessStartInfo(program, "-controller-ui") {
                    UseShellExecute = false, CreateNoWindow = true, RedirectStandardInput = true, RedirectStandardOutput = true,
                    StandardOutputEncoding = Encoding.UTF8, WorkingDirectory = Path.GetDirectoryName(program)
                }, EnableRaisingEvents = true };
                process.OutputDataReceived += delegate(object sender, DataReceivedEventArgs args) {
                    if (args.Data != null) Dispatcher.BeginInvoke(new Action(() => Receive(process, args.Data)));
                };
                process.Exited += delegate { Dispatcher.BeginInvoke(new Action(() => {
                    if (worker == process) Finish("连接已结束。", false);
                }), DispatcherPriority.Background); };
                worker = process;
                if (!process.Start()) throw new InvalidOperationException();
                commands = new StreamWriter(process.StandardInput.BaseStream, new UTF8Encoding(false)) { AutoFlush = true };
                process.BeginOutputReadLine();
                Write(new { Signal = signal, Certificate = certificate, Profile = profile, Code = code,
                    Password = secret, Automatic = automatic });
                password.Clear();
                secret = "";
                if (await Task.WhenAny(loading, Task.Delay(20000)) != loading) {
                    if (!ended && generation == attempt) Finish("接收页面启动超时，请重试。", false);
                    return;
                }
                await loading;
                if (!ended && worker == process && generation == attempt) StartReceiverIfReady();
            } catch (Exception error) {
                if (!ended && generation == attempt) Finish(error is WebView2RuntimeNotFoundException ?
                    "此电脑需要安装 Microsoft Edge WebView2 运行时。" : "无法启动远程控制窗口。", false);
            } finally { if (generation == attempt) starting = false; }
        }

        // A quick reopen while the last runtime is shutting down can block
        // EnsureCoreWebView2Async for five seconds. Bound the cache to two
        // folders. Neither contains the device identity or saved credentials.
        internal static string BrowserDirectory(string profile)
        {
            var primary = Path.Combine(profile, "controller-web");
            var alternate = primary + "-2";
            var last = Directory.GetLastWriteTimeUtc(primary);
            return last > DateTime.UtcNow.AddSeconds(-10) && last > Directory.GetLastWriteTimeUtc(alternate)
                ? alternate : primary;
        }

        private async Task SetupBrowser()
        {
            if (browser.CoreWebView2 != null) { await pageReady.Task; return; }
            var options = new CoreWebView2EnvironmentOptions("--autoplay-policy=no-user-gesture-required");
            browserFolder = BrowserDirectory(profile);
            var environment = await CoreWebView2Environment.CreateAsync(null, browserFolder, options);
            if (ended) return;
            await browser.EnsureCoreWebView2Async(environment);
            if (ended) return;
            var core = browser.CoreWebView2;
            core.Settings.AreDevToolsEnabled = false;
            core.Settings.AreDefaultContextMenusEnabled = false;
            core.Settings.AreDefaultScriptDialogsEnabled = false;
            core.Settings.AreBrowserAcceleratorKeysEnabled = false;
            core.NavigationStarting += delegate(object sender, CoreWebView2NavigationStartingEventArgs args) { args.Cancel = args.Uri != Page; };
            core.NewWindowRequested += delegate(object sender, CoreWebView2NewWindowRequestedEventArgs args) { args.Handled = true; };
            core.PermissionRequested += delegate(object sender, CoreWebView2PermissionRequestedEventArgs args) { args.State = CoreWebView2PermissionState.Deny; };
            core.DownloadStarting += delegate(object sender, CoreWebView2DownloadStartingEventArgs args) { args.Cancel = true; };
            core.AddWebResourceRequestedFilter("*", CoreWebView2WebResourceContext.All);
            core.WebResourceRequested += delegate(object sender, CoreWebView2WebResourceRequestedEventArgs args) {
                Uri uri;
                string mime;
                if (!Uri.TryCreate(args.Request.Uri, UriKind.Absolute, out uri) || uri.GetLeftPart(UriPartial.Authority) != PageOrigin ||
                    uri.Query.Length != 0 || args.Request.Method != "GET" || !Assets.TryGetValue(uri.AbsolutePath, out mime)) {
                    args.Response = environment.CreateWebResourceResponse(Stream.Null, 403, "Forbidden", "");
                    return;
                }
                var stream = typeof(ControllerWindow).Assembly.GetManifestResourceStream("Romate.Receiver." + uri.AbsolutePath.Substring(1));
                args.Response = environment.CreateWebResourceResponse(stream, 200, "OK", "Content-Type: " + mime + "; charset=utf-8\r\n" +
                    "Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; media-src blob:; base-uri 'none'\r\n" +
                    "X-Content-Type-Options: nosniff\r\nCache-Control: no-store");
            };
            core.WebMessageReceived += ReceiveBrowser;
            core.NavigationCompleted += delegate(object sender, CoreWebView2NavigationCompletedEventArgs args) {
                if (args.IsSuccess) pageReady.TrySetResult(true);
                else pageReady.TrySetException(new InvalidOperationException("receiver navigation failed"));
            };
            using (var script = new StreamReader(typeof(ControllerWindow).Assembly.GetManifestResourceStream("Romate.WindowsReceiver")))
                await core.AddScriptToExecuteOnDocumentCreatedAsync(script.ReadToEnd());
            core.Navigate(Page);
            await pageReady.Task;
        }

        private void StartReceiverIfReady()
        {
            if (pendingCandidates == null || pageReady.Task.Status != TaskStatus.RanToCompletion) return;
            browser.Visibility = Visibility.Visible;
            Post("candidates", pendingCandidates);
            pendingCandidates = null;
        }

        private void Receive(Process source, string data)
        {
            if (source != worker || ended) return;
            var message = Parse(data);
            if (message == null) return;
            object value;
            if (!message.TryGetValue("data", out value)) return;
            switch (Text(message, "type")) {
                case "error":
                    string error = value as string;
                    Finish(error == "password-required" ? "请输入设备密码，或申请被控端确认。" : error, false);
                    break;
                case "status": status.Text = value as string; break;
                case "candidates":
                    pendingCandidates = new { servers = value, playAudio = autoPlayAudio(), attempt = generation };
                    StartReceiverIfReady();
                    break;
                case "answer":
                case "restart-ready":
                case "restart-candidates":
                case "restart-defer":
                case "restart-disabled":
                case "restart-answer": Post(Text(message, "type"), value); break;
            }
        }

        private void AddVideoChoice(Panel panel, ComboBox choice, string label, string command, string keys, string[] names)
        {
            panel.Children.Add(new TextBlock { Text = label, Margin = new Thickness(0, 8, 0, 2) });
            System.Windows.Automation.AutomationProperties.SetName(choice, label);
            choice.SelectedValuePath = "Tag";
            for (int i = 0; i < keys.Length; i++)
                choice.Items.Add(new ComboBoxItem { Content = names[i], Tag = keys[i].ToString() });
            choice.IsEnabled = false;
            choice.SelectionChanged += delegate(object sender, SelectionChangedEventArgs args) {
                if (!syncingVideoSettings && choice.IsEnabled && args.AddedItems.Count == 1)
                    Post(command, (string)((ComboBoxItem)args.AddedItems[0]).Tag);
            };
            panel.Children.Add(choice);
        }

        private void SyncVideoChoice(ComboBox choice, string value, string allowed)
        {
            syncingVideoSettings = true;
            try {
                foreach (ComboBoxItem item in choice.Items) {
                    item.IsEnabled = allowed.Contains((string)item.Tag);
                    item.Visibility = item.IsEnabled ? Visibility.Visible : Visibility.Collapsed;
                }
                choice.IsEnabled = value.Length == 1 && allowed.Contains(value);
                choice.SelectedValue = choice.IsEnabled ? value : null;
            } finally { syncingVideoSettings = false; }
        }

        private void ReceiveBrowser(object sender, CoreWebView2WebMessageReceivedEventArgs args)
        {
            if (args.Source != Page || worker == null || ended) return;
            var message = Parse(args.WebMessageAsJson);
            if (message == null) return;
            object attempt;
            if (!message.TryGetValue("attempt", out attempt) || !(attempt is int) || (int)attempt != generation) return;
            string kind = Text(message, "type");
            string value = Text(message, "value");
            switch (kind) {
                case "video-settings":
                    var tiers = Text(message, "tiers");
                    if (!Regex.IsMatch(tiers, @"\A3?4?\z")) break;
                    SyncVideoChoice(rateChoice, value, "a012" + tiers);
                    SyncVideoChoice(fpsChoice, Text(message, "fps"), "a012" + tiers);
                    break;
                case "resolution": SyncVideoChoice(resolutionChoice, value, "a012"); break;
                case "offer": case "restart-key": case "restart-candidates": case "restart":
                    object round;
                    message.TryGetValue("round", out round);
                    Write(new { Type = kind, Value = value, Round = round is int ? (int)round : 0 });
                    break;
                case "video":
                    if (!sharing) {
                        sharing = true; browser.Visibility = Visibility.Visible; browser.Focus();
                        settings.IsEnabled = true;
                        trafficStatus.Text = traffic.Summary();
                        trafficStatus.Visibility = Visibility.Visible;
                        if (ConnectedDevice != null) ConnectedDevice(targetCode);
                    }
                    status.Text = value;
                    break;
                case "traffic":
                    if (traffic != null && traffic.Update(message)) trafficStatus.Text = traffic.Summary();
                    break;
                case "status": status.Text = value; break;
                case "privacy": SetPrivacyState(value); break;
                case "recovering":
                    SetPrivacyState("");
                    status.Text = "网络暂时中断，正在恢复…";
                    SetClipboardEpoch("");
                    break;
                case "ended": Finish(value.Length == 0 ? "连接已结束。" : value, true); break;
                case "audio-ready": sound.IsEnabled = true; break;
                case "audio-enabled": sound.IsChecked = true; break;
                case "audio-failed": sound.IsChecked = false; status.Text = "系统声音中断，可重新勾选声音。"; break;
                case "clipboard": SetClipboardEpoch(ClipboardEpoch.IsMatch(value) ? value : ""); break;
                case "clipboard-peer":
                    if (Text(message, "epoch") == epoch) { peerSync = value == "1"; UpdateClipboard(); }
                    break;
                case "clipboard-text":
                    if (clipboard.IsEnabled && Text(message, "epoch") == epoch && ValidClipboard(value)) {
                        receivedText = value; PollClipboard();
                    }
                    break;
            }
        }

        private void SetClipboardEpoch(string value)
        {
            if (value == epoch) return;
            epoch = value; peerSync = false; receivedText = null;
            sync.IsEnabled = value.Length != 0;
            ClipboardPreference();
        }

        private void SetPrivacyState(string state)
        {
            switch (state)
            {
                case "on": privacy.Content = "关闭隐私屏"; break;
                case "off": privacy.Content = "开启隐私屏"; break;
                case "pending": privacy.Content = "等待隐私屏确认…"; break;
                case "local": privacy.Content = "本机已退出隐私屏"; break;
                case "unavailable": privacy.Content = "隐私屏不可用"; break;
                case "unknown": privacy.Content = "状态未知 · 关闭隐私屏"; break;
                case "": break;
                default: return;
            }
            privacyState = state;
            privacy.Visibility = state.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
            privacy.IsEnabled = state == "on" || state == "off" || state == "unknown";
        }

        private void ClipboardPreference()
        {
            if (epoch.Length != 0) Post("clipboard-preference", sync.IsChecked == true);
            UpdateClipboard();
        }

        private void UpdateClipboard()
        {
            bool enabled = epoch.Length != 0 && peerSync && sync.IsChecked == true;
            if (enabled && !clipboard.IsEnabled) { clipboardSequence = GetClipboardSequenceNumber(); clipboard.Start(); }
            else if (!enabled) { clipboard.Stop(); receivedText = null; }
        }

        private void PollClipboard()
        {
            try {
                if (receivedText != null) {
                    var data = new DataObject(DataFormats.UnicodeText, receivedText);
                    data.SetData("ExcludeClipboardContentFromMonitorProcessing", new MemoryStream(new byte[4]), false);
                    Clipboard.SetDataObject(data, true);
                    receivedText = null;
                    clipboardSequence = GetClipboardSequenceNumber();
                    return;
                }
                uint sequence = GetClipboardSequenceNumber();
                if (sequence == 0 || sequence == clipboardSequence) return;
                var current = Clipboard.GetDataObject();
                if (GetClipboardSequenceNumber() != sequence) return;
                clipboardSequence = sequence;
                if (current == null || current.GetDataPresent("ExcludeClipboardContentFromMonitorProcessing", false)) return;
                var text = current.GetData(DataFormats.UnicodeText, false) as string;
                if (ValidClipboard(text)) Post("clipboard-send", new { epoch, text });
            } catch (ExternalException) { }
        }

        private static bool ValidClipboard(string text)
        {
            return !String.IsNullOrEmpty(text) && text.Length <= 1000 && text.IndexOf('\0') < 0 && Encoding.UTF8.GetByteCount(text) <= 1000;
        }

        [DllImport("user32.dll")] private static extern uint GetClipboardSequenceNumber();

        private void Write(object value)
        {
            try { if (commands != null) commands.WriteLine(json.Serialize(value)); }
            catch (InvalidOperationException) { }
            catch (IOException) { }
        }

        private void Post(string type, object data)
        {
            if (!ended && browser.CoreWebView2 != null && pageReady.Task.Status == TaskStatus.RanToCompletion)
                browser.CoreWebView2.PostWebMessageAsJson(json.Serialize(new { type, data }));
        }

        private void Finish(string reason, bool release)
        {
            TrafficHistory.Save(profile, traffic);
            traffic = null;
            trafficStatus.Visibility = Visibility.Collapsed;
            starting = false;
            pendingCandidates = null;
            generation++;
            if (release || worker != null) Post("stop", null);
            var current = worker;
            if (current != null) {
                Write(new { Type = "stop" });
                worker = null;
                var pipe = commands;
                commands = null;
                try { if (pipe != null) pipe.Dispose(); } catch (IOException) { }
                Task.Run(() => { try { if (!current.WaitForExit(3500)) current.Kill(); }
                    catch (SystemException) { } finally { current.Dispose(); } });
            }
            sharing = false;
            SetPrivacyState("");
            settings.IsChecked = false; settings.IsEnabled = false;
            foreach (var choice in new[] { rateChoice, fpsChoice, resolutionChoice })
                SyncVideoChoice(choice, "", "");
            SetClipboardEpoch("");
            sound.IsChecked = false; sound.IsEnabled = false;
            browser.Visibility = Visibility.Hidden;
            form.Visibility = Visibility.Visible;
            disconnect.IsEnabled = false;
            status.Text = reason ?? "无法连接。";
            if (!ended) password.Focus();
        }

        private Dictionary<string, object> Parse(string value)
        {
            if (value.Length > json.MaxJsonLength) return null;
            try { return json.Deserialize<Dictionary<string, object>>(value); }
            catch (ArgumentException) { return null; }
            catch (InvalidOperationException) { return null; }
        }

        private static string Text(Dictionary<string, object> values, string key)
        {
            object result;
            return values.TryGetValue(key, out result) ? result as string ?? "" : "";
        }
    }
}
