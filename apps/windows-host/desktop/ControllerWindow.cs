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

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private readonly List<ControllerWindow> controllerWindows = new List<ControllerWindow>();

        private void RefreshControllers()
        {
            foreach (var view in controllerWindows)
                view.SetCompanions(controllerWindows.Count, ArrangeControllers);
            NotifyUpdateState();
        }

        private void ArrangeControllers(ControllerWindow anchor)
        {
            var source = PresentationSource.FromVisual(anchor);
            if (source == null || source.CompositionTarget == null) return;
            var screen = System.Windows.Forms.Screen.FromHandle(new System.Windows.Interop.WindowInteropHelper(anchor).Handle);
            var work = screen.WorkingArea;
            var scale = source.CompositionTarget.TransformFromDevice;
            var area = new Rect(scale.Transform(new Point(work.Left, work.Top)), scale.Transform(new Point(work.Right, work.Bottom)));
            int count = controllerWindows.Count;
            if (count < 2) return;
            int columns = Math.Max(1, Math.Min(count, (int)Math.Round(Math.Sqrt(count * area.Width / (area.Height * 1.5)))));
            if (count == 2 && area.Width > area.Height) columns = 2;
            int rows = (count + columns - 1) / columns;
            double width = area.Width / columns, height = area.Height / rows;
            for (int i = 0; i < count; ++i) {
                controllerWindows[i].Place(new Rect(area.X + (i % columns) * width, area.Y + (i / columns) * height, width, height));
            }
        }

        private void OpenController(string code, ViewingWall join = null, bool phone = false)
        {
            if (exitRequested || pendingInstall != null) return;
            string origin = Ui<TextBox>("SignalAddress").Text.Trim();
            if (origin.Length == 0) { Detail("信令服务尚未配置。"); return; }
            var target = PartnerCode(code ?? "");
            foreach (var active in controllerWindows) {
                if (!active.Matches(origin, target)) continue;
                if (join == null || !join.Include(active)) active.ShowController();
                if (phone) active.PromptPhone();
                return;
            }
            var controllerWindow = new ControllerWindow(window, ProgramPath("remote-lan-host.exe"), origin,
                Ui<TextBox>("CertificatePath").Text.Trim(), ProfileDirectory, code, deviceCode,
                () => Ui<CheckBox>("AutoPlayRemoteAudio").IsChecked == true);
            // Each controller is independent of the main window's tray state.
            controllerWindow.Owner = null;
            controllerWindow.WindowStartupLocation = WindowStartupLocation.CenterScreen;
            controllerWindow.AlreadyConnecting = device => controllerWindows.Exists(
                other => other != controllerWindow && other.Connecting(origin, device));
            controllerWindow.ConnectedDevice += delegate(string connected) {
                RememberControllerDevice(origin, connected);
                if (join != null && join == viewingWall) join.Include(controllerWindow);
                join = null;
            };
            controllerWindow.Closed += delegate {
                controllerWindows.Remove(controllerWindow);
                RefreshControllers();
                TryAutomaticUpdate();
            };
            controllerWindows.Add(controllerWindow);
            RefreshControllers();
            controllerWindow.Show();
            if (phone) controllerWindow.PromptPhone();
        }
    }

    internal sealed partial class ControllerWindow : Window
    {
        private const string PageOrigin = "https://receiver.remote.invalid";
        private const string Page = PageOrigin + "/receiver.html";
        private static readonly Regex ClipboardEpoch = new Regex(@"\A[0-9a-f]{16}\z");
        private static readonly Dictionary<string, string> Assets = new Dictionary<string, string> {
            { "/receiver.html", "text/html" }, { "/receiver.css", "text/css" },
            { "/receiver.js", "text/javascript" }, { "/receiver-stats.js", "text/javascript" },
            { "/handoff.js", "text/javascript" },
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
            Content = "控制中心", IsEnabled = false, Padding = new Thickness(14, 6, 14, 6) };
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
        private bool watchingPhone;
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
            Title = "Remote · 远程控制";
            Width = 1000; Height = 660; MinWidth = 510; MinHeight = 405;
            WindowStartupLocation = WindowStartupLocation.CenterOwner;
            FontFamily = owner.FontFamily; FontSize = 14;
            Background = new SolidColorBrush(Color.FromRgb(243, 246, 249));
            codeInput.Text = code ?? "";
            System.Windows.Automation.AutomationProperties.SetName(codeInput, "设备 ID 或邀请链接");
            System.Windows.Automation.AutomationProperties.SetName(password, "设备连接密码");
            var root = new DockPanel();
            var sidebar = BuildControlCenter(root, owner);
            privacy.Click += delegate {
                if (!sharing || !privacy.IsEnabled) return;
                privacy.IsEnabled = false;
                Post("privacy", privacyState == "off");
            };
            AddVideoChoice(desktopOptions, rateChoice, "画质", "rate", "a01243", new[] { "自动", "流畅", "均衡", "清晰", "高清", "超清" });
            AddVideoChoice(desktopOptions, fpsChoice, "帧率", "fps", "a012435", new[] { "自动", "15 FPS", "24 FPS", "30 FPS", "60 FPS", "120 FPS", "144 FPS" });
            AddVideoChoice(desktopOptions, resolutionChoice, "分辨率", "resolution", "a012", new[] { "自动", "50%（省流）", "67%（均衡）", "最高" });
            AddSessionTools(sidebar);
            UpdateControllerKeys(profile, ControllerKeys.Read(profile));
            var content = new Grid();
            content.Children.Add(browser);
            form.Children.Add(new TextBlock { Text = "远控伙伴设备", FontSize = 22,
                FontWeight = FontWeights.SemiBold, Margin = new Thickness(0, 0, 0, 18) });
            form.Children.Add(new TextBlock { Text = "设备 ID 或邀请链接" });
            form.Children.Add(codeInput);
            form.Children.Add(new TextBlock { Text = "设备连接密码" });
            form.Children.Add(password);
            var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            var request = new Button { Content = "申请连接", Padding = new Thickness(13, 6, 13, 6) };
            var connect = new Button { Content = "连接", IsDefault = true, Padding = request.Padding, Margin = new Thickness(8, 0, 0, 0) };
            var phone = new Button { Content = "观看手机共享", Padding = request.Padding, Margin = new Thickness(0, 0, 8, 0) };
            phone.Click += delegate { PromptPhone(); };
            buttons.Children.Add(phone); buttons.Children.Add(request); buttons.Children.Add(connect); form.Children.Add(buttons);
            connect.Style = owner.TryFindResource("Primary") as Style;
            var card = new Border { Child = form, Padding = new Thickness(28, 22, 28, 22), Background = Brushes.White,
                CornerRadius = new CornerRadius(9), HorizontalAlignment = HorizontalAlignment.Center,
                VerticalAlignment = VerticalAlignment.Center };
            card.SetBinding(VisibilityProperty, new System.Windows.Data.Binding("Visibility") { Source = form });
            content.Children.Add(card); root.Children.Add(content); Content = root;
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

        internal void PromptPhone()
        {
            if (worker != null || starting || ended || !IsEnabled) return;
            var input = new PasswordBox { MaxLength = 512, MinHeight = 34, Margin = new Thickness(0, 14, 0, 16) };
            System.Windows.Automation.AutomationProperties.SetName(input, "手机一次性观看邀请");
            var panel = new StackPanel { Margin = new Thickness(22), Width = 354 };
            panel.Children.Add(new TextBlock { Text = "请在 Android 的「共享本机屏幕」中生成邀请，粘贴到下方。双方核对相同的 8 位码后，由手机确认共享范围。本次只能观看，不会保存邀请。",
                TextWrapping = TextWrapping.Wrap, LineHeight = 22 });
            panel.Children.Add(input);
            var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            var cancel = new Button { IsCancel = true, Content = "取消", Padding = new Thickness(14, 6, 14, 6) };
            var accept = new Button { IsDefault = true, Content = "申请观看", Padding = cancel.Padding,
                Margin = new Thickness(10, 0, 0, 0), IsEnabled = false };
            buttons.Children.Add(cancel);
            buttons.Children.Add(accept);
            panel.Children.Add(buttons);
            var dialog = new Window { Title = "观看手机共享", Owner = this, Content = panel,
                WindowStartupLocation = WindowStartupLocation.CenterOwner, ShowInTaskbar = false, FontSize = FontSize,
                ResizeMode = ResizeMode.NoResize, SizeToContent = SizeToContent.WidthAndHeight };
            input.PasswordChanged += delegate {
                string value = input.Password.TrimStart();
                accept.IsEnabled = value.StartsWith("remote-view ", StringComparison.Ordinal) ||
                    value.StartsWith("romate-view ", StringComparison.Ordinal);
            };
            accept.Click += delegate { dialog.DialogResult = true; };
            dialog.Loaded += delegate { input.Focus(); };
            try {
                if (dialog.ShowDialog() == true) StartConnection(false, false, input.Password.Trim());
            } finally { input.Clear(); }
        }

        private void Start(bool automatic, bool approval)
        {
            StartConnection(automatic, approval, "");
        }

        private async void StartConnection(bool automatic, bool approval, string phoneInvitation)
        {
            if (worker != null || starting || ended) return;
            bool phone = phoneInvitation.Length > 0;
            string code = phone ? "" : DesktopHost.PartnerCode(codeInput.Text);
            if (!phone && (code == null || code == localCode)) {
                status.Text = code != null && code == localCode ? "请选择另一台 Windows 设备。" : "请输入九位设备 ID。";
                return;
            }
            if (!phone && AlreadyConnecting != null && AlreadyConnecting(code)) {
                status.Text = "这个设备已在另一扇窗口连接。";
                return;
            }
            if (!phone && !automatic && !approval && password.Password.Length == 0) automatic = true;
            string secret = phone || approval || automatic ? "" : password.Password;
            watchingPhone = phone;
            desktopOptions.Visibility = phone ? Visibility.Collapsed : Visibility.Visible;
            sound.Content = phone ? "播放手机应用声音" : "播放远端声音";
            sound.Visibility = phone ? Visibility.Collapsed : Visibility.Visible;
            int attempt = ++generation;
            traffic = TrafficHistory.Start(false);
            targetCode = phone ? "手机共享" : code;
            Title = "Remote · " + targetCode;
            starting = true;
            form.Visibility = Visibility.Collapsed;
            disconnect.IsEnabled = true;
            status.Text = "正在连接…";
            try {
                string proxy;
                try { proxy = NetworkPreferences.Load(profile,signal); }
                catch (InvalidOperationException e) { Finish(e.Message,false); return; }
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
                Write(new { Signal = signal, Certificate = certificate, Profile = profile, Code = code, Proxy = proxy,
                    Password = secret, Automatic = automatic, PhoneInvitation = phoneInvitation });
                phoneInvitation = "";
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
                var stream = typeof(ControllerWindow).Assembly.GetManifestResourceStream("Remote.Receiver." + uri.AbsolutePath.Substring(1));
                args.Response = environment.CreateWebResourceResponse(stream, 200, "OK", "Content-Type: " + mime + "; charset=utf-8\r\n" +
                    "Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; media-src blob:; base-uri 'none'\r\n" +
                    "X-Content-Type-Options: nosniff\r\nCache-Control: no-store");
            };
            core.WebMessageReceived += ReceiveBrowser;
            core.NavigationCompleted += delegate(object sender, CoreWebView2NavigationCompletedEventArgs args) {
                if (args.IsSuccess) pageReady.TrySetResult(true);
                else pageReady.TrySetException(new InvalidOperationException("receiver navigation failed"));
            };
            using (var script = new StreamReader(typeof(ControllerWindow).Assembly.GetManifestResourceStream("Remote.WindowsReceiver")))
                await core.AddScriptToExecuteOnDocumentCreatedAsync(script.ReadToEnd());
            core.Navigate(Page);
            await pageReady.Task;
        }

        private void StartReceiverIfReady()
        {
            if (pendingCandidates == null || pageReady.Task.Status != TaskStatus.RanToCompletion) return;
            browser.Visibility = Visibility.Visible;
            Post("candidates", pendingCandidates);
            Post("controller-keys", keyBindings);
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
                    pendingCandidates = new { servers = value, phone = watchingPhone, playAudio = !watchingPhone && autoPlayAudio(), attempt = generation,
                        refresh144 = Supports144Hz() };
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
            choice.MinHeight = 32;
            choice.VerticalContentAlignment = VerticalAlignment.Center;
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
            if (watchingPhone && kind != "offer" && kind != "video" && kind != "traffic" &&
                kind != "audio-ready" && kind != "audio-failed" && kind != "audio-revoked" &&
                kind != "status" && kind != "recovering" && kind != "ended" && kind != "controller-key") return;
            switch (kind) {
                case "file-state":
                    object fileMaximum;
                    ChangeFileEpoch(value, message.TryGetValue("limit", out fileMaximum) && fileMaximum is int ?
                        (int)fileMaximum : ControllerFile.Limit);
                    break;
                case "file-event": HandleTransferEvent(value, message); break;
                case "file-block": HandleFileBlock(value, message); break;
                case "control":
                    hostControl = value == "1";
                    UpdateControlTools();
                    break;
                case "shortcuts":
                    shortcutsSupported = true;
                    UpdateControlTools();
                    break;
                case "controller-key": RunLocalKey(value); break;
                case "display-unavailable": CancelScreenRequest(); break;
                case "preview-ready":
                    canPreview = value == "1";
                    if (!canPreview) CloseSecondary();
                    UpdateScreens();
                    break;
                case "preview-image": AcceptSecondary(value, message); break;
                case "displays":
                    SyncDisplays(value, Text(message, "rows"));
                    break;
                case "display-pending":
                    ScreenPending();
                    status.Text = "正在切换显示器…";
                    break;
                case "video-settings":
                    var tiers = Text(message, "tiers");
                    if (!Regex.IsMatch(tiers, @"\A(?:3?4?|345)\z")) break;
                    SyncVideoChoice(rateChoice, value, "a012" + tiers.Replace("5", ""));
                    SyncVideoChoice(fpsChoice, Text(message, "fps"), "a012" + tiers);
                    break;
                case "resolution": SyncVideoChoice(resolutionChoice, value, "a012"); break;
                case "av1":
                case "hevc":
                    if (value != "ready" && value != "active" && value != "fallback" && value != "off") break;
                    var option = kind == "av1" ? av1 : hevc;
                    var format = kind == "av1" ? "AV1" : "H.265";
                    if (kind == "av1") usingAV1 = value == "active";
                    else usingHEVC = value == "active";
                    option.IsChecked = value == "active";
                    option.Visibility = value == "off" ? Visibility.Collapsed : Visibility.Visible;
                    option.IsEnabled = value == "ready" || value == "active";
                    option.Content = format + (value == "fallback" ? " 不可用，已恢复 H.264" : " 高效编码");
                    break;
                case "av1-unavailable":
                case "hevc-unavailable":
                    (kind == "av1-unavailable" ? av1 : hevc).IsEnabled = true;
                    status.Text = "会话暂时无法切换编码，请稍后重试。";
                    break;
                case "color":
                    if (value != "444" && value != "420" && value != "fallback" && value != "off") break;
                    usingColor = value == "444";
                    color.IsChecked = usingColor;
                    color.Visibility = value == "off" ? Visibility.Collapsed : Visibility.Visible;
                    color.IsEnabled = value == "420" || value == "444";
                    color.Content = value == "fallback" ? "已回退到兼容色彩" : "真彩 4:4:4";
                    break;
                case "color-unavailable":
                    color.IsEnabled = true;
                    status.Text = "会话暂时无法切换色彩，请稍后重试。";
                    break;
                case "video-limit":
                    int limit;
                    object maximum;
                    if (Int32.TryParse(value, out limit) && message.TryGetValue("maximum", out maximum) && maximum is int)
                        SyncVideoLimit(limit, (int)maximum);
                    break;
                case "limit-error": limitHint.Text = "画面切换中，请稍后重试。"; break;
                case "routes": SyncRoutes(value); break;
                case "route-unavailable":
                    status.Text = "该线路暂不可用，请稍后重试。";
                    break;
                case "offer": case "restart-key": case "restart-candidates": case "restart":
                    object round;
                    message.TryGetValue("round", out round);
                    Write(new { Type = kind, Value = value, Round = round is int ? (int)round : 0 });
                    break;
                case "video":
                    if (!sharing) {
                        sharing = true; browser.Visibility = Visibility.Visible; browser.Focus();
                        settings.IsEnabled = true;
                        fullScreen.IsEnabled = true;
                        mini.IsEnabled = true;
                        UpdateScreens();
                        elapsed.Restart();
                        UpdateControlTools();
                        trafficStatus.Text = traffic.Summary();
                        trafficStatus.Visibility = Visibility.Visible;
                        if (!watchingPhone && ConnectedDevice != null) ConnectedDevice(targetCode);
                    }
                    status.Text = watchingPhone ? "手机共享 · " + value : value;
                    sessionTime.Text = elapsed.Elapsed.ToString(@"hh\:mm\:ss");
                    traffic.Sample(message);
                    details.Text = Text(message, "details") + traffic.ProbeSummary();
                    break;
                case "traffic":
                    if (traffic != null && traffic.Update(message)) trafficStatus.Text = traffic.Summary();
                    break;
                case "status": status.Text = value; break;
                case "privacy": SetPrivacyState(value); break;
                case "recovering":
                    ClearSecondary();
                    ChangeFileEpoch("");
                    hostControl = false;
                    UpdateControlTools();
                    SetPrivacyState("");
                    status.Text = value == "handoff" ? "正在切换线路，键鼠暂时停用…" : "网络暂时中断，正在恢复…";
                    SetClipboardEpoch("");
                    break;
                case "ended": Finish(value.Length == 0 ? "连接已结束。" : value, true); break;
                case "audio-ready":
                    sound.Visibility = Visibility.Visible;
                    sound.IsEnabled = true;
                    break;
                case "audio-revoked":
                    if (!watchingPhone) break;
                    sound.IsChecked = false;
                    sound.IsEnabled = false;
                    sound.Visibility = Visibility.Collapsed;
                    status.Text = "对方已停止共享应用声音。";
                    break;
                case "audio-enabled":
                    if (wall != null) Post("audio", false);
                    else sound.IsChecked = true;
                    break;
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
            privacy.Visibility = state.Length == 0 || viewOnly.IsChecked == true ? Visibility.Collapsed : Visibility.Visible;
            privacy.IsEnabled = state == "on" || state == "off" || state == "unknown";
        }

        private void ClipboardPreference()
        {
            if (epoch.Length != 0) Post("clipboard-preference", CanSyncClipboard);
            UpdateClipboard();
        }

        private void UpdateClipboard()
        {
            bool enabled = epoch.Length != 0 && peerSync && CanSyncClipboard;
            if (enabled && !clipboard.IsEnabled) { clipboardSequence = GetClipboardSequenceNumber(); clipboard.Start(); }
            else if (!enabled) { clipboard.Stop(); receivedText = null; }
        }

        private void PollClipboard()
        {
            if (!CanSyncClipboard || !clipboard.IsEnabled) return;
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

        [DllImport("gdi32.dll", CharSet = CharSet.Unicode)]
        private static extern IntPtr CreateDC(string driver, string device, string output, IntPtr mode);
        [DllImport("gdi32.dll")] private static extern int GetDeviceCaps(IntPtr dc, int index);
        [DllImport("gdi32.dll")] private static extern bool DeleteDC(IntPtr dc);

        private bool Supports144Hz()
        {
            var window = new System.Windows.Interop.WindowInteropHelper(this).Handle;
            if (window == IntPtr.Zero) return false;
            var screen = System.Windows.Forms.Screen.FromHandle(window);
            var dc = CreateDC("DISPLAY", screen.DeviceName, null, IntPtr.Zero);
            if (dc == IntPtr.Zero) return false;
            try { return GetDeviceCaps(dc, 116 /* VREFRESH */) >= 143; }
            finally { DeleteDC(dc); }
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
            if (wall != null) { sharing = false; wall.Ended(this); }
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
            watchingPhone = false;
            desktopOptions.Visibility = Visibility.Visible;
            if (!ended) Title = "Remote · 远程控制";
            ResetControlCenter();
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
