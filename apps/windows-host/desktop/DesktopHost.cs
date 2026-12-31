using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;
using System.Windows.Markup;
using System.Windows.Media;
using System.Windows.Threading;
using Automation = System.Windows.Automation;
using Dialogs = System.Windows.Forms;

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private const int ClipboardLimit = 1000;
        private static readonly UTF8Encoding ClipboardUtf8 = new UTF8Encoding(false, true);
        private readonly Window window;
        private readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength = 8192 };
        private readonly Dialogs.NotifyIcon tray;
        private readonly Dialogs.ToolStripMenuItem trayStop;
        private StreamWriter commands;
        private bool running;
        private bool stopping;
        private bool closeAfterStop;
        private bool resumeAfterStop;
        private bool directoryMode;
        private bool fixedPassword;
        private bool exitRequested;
        private bool notifiedAboutTray;
        private string deviceCode;
        private System.Collections.IEnumerable dashboardDevices;
        private string invitation;
        private string approvalCode;
        private string sharingScope;
        private bool routeChanging;
        private string clipboardEpoch;
        private string remoteText;
        private readonly DispatcherTimer clipboardTimer;
        private uint clipboardSequence;
        private bool peerClipboardSync;
        private bool clipboardSyncPreferred = true;

        [DllImport("user32.dll")]
        private static extern uint GetClipboardSequenceNumber();

        private static string DeviceTokenFromEnvironment()
        {
            return Environment.GetEnvironmentVariable("REMOTE_DEVICE_TOKEN") ??
                Environment.GetEnvironmentVariable("ROMATE_DEVICE_TOKEN");
        }

        [STAThread]
        private static void Main(string[] arguments)
        {
            if (arguments.Length == 1 && arguments[0] == "--probe-editable-focus")
            {
                Environment.ExitCode = HasEditableFocus() ? 0 : 1;
                return;
            }
            try
            {
                if (arguments.Length != 0 && arguments[0] == "--apply-ready-update")
                {
                    Environment.ExitCode = WindowsUpdateInstall.ApplyReadyUpdate(arguments, typeof(DesktopHost).Assembly.Location);
                    return;
                }
                if (arguments.Length != 0 && arguments[0] == "--migrate-install")
                {
                    try { WindowsUpdateInstall.MigrateInstallation(arguments, typeof(DesktopHost).Assembly.Location); }
                    catch (SystemException) { Environment.ExitCode = 1; }
                    return;
                }
                if (!InstallChoices.Run(arguments, ProgramPath("Remote.exe"))) return;
                bool resumed = arguments.Length != 0 && arguments[0] == "--after-auto-update";
                if (resumed && ((arguments.Length != 3 && arguments.Length != 4) ||
                    (arguments[1] != "resume" && arguments[1] != "pause") ||
                    (arguments[2] != "show" && arguments[2] != "hide") ||
                    (arguments.Length == 4 && !WindowsUpdateInstall.WaitForPreviousUpdate(arguments[3])))) return;
                using (var activate = new EventWaitHandle(false, EventResetMode.AutoReset, WindowsUpdateInstall.ActivateName))
                using (var instance = new Mutex(false, WindowsUpdateInstall.InstanceName))
                {
                    bool owns;
                    try { owns = instance.WaitOne(0); }
                    catch (AbandonedMutexException) { owns = true; }
                    if (!owns)
                    {
                        activate.Set();
                        return;
                    }
                    try
                    {
                        WindowsUpdateInstall.MigrateProfile(WindowsUpdateInstall.PreviousProfile, DefaultProfileDirectory);
                        var app = new Application();
                        var view = LoadWindow();
                        var host = new DesktopHost(view, launchOnline: !resumed || arguments[1] == "resume");
                        if (resumed && arguments[2] == "hide")
                        {
                            view.ShowActivated = false;
                            // Let Application.Run finish the initial Show before returning to the tray.
                            view.Loaded += delegate {
                                view.Dispatcher.BeginInvoke(DispatcherPriority.Loaded, new Action(delegate {
                                    view.Hide();
                                    view.ShowActivated = true;
                                }));
                            };
                        }
                        app.SessionEnding += delegate { host.exitRequested = true; host.StopShare(); };
                        var waiter = ThreadPool.RegisterWaitForSingleObject(activate, delegate {
                            if (!view.Dispatcher.HasShutdownStarted)
                                view.Dispatcher.BeginInvoke(new Action(host.Activate));
                        }, null, Timeout.Infinite, false);
                        try { app.Run(view); }
                        finally { waiter.Unregister(null); }
                    }
                    finally { instance.ReleaseMutex(); }
                }
            }
            catch (Exception error)
            {
                MessageBox.Show("无法打开 Remote。\n" + error.Message, "Remote", MessageBoxButton.OK, MessageBoxImage.Error);
            }
        }

        private static bool HasEditableFocus()
        {
            try
            {
                var focused = Automation.AutomationElement.FocusedElement;
                return focused != null && focused.Current.HasKeyboardFocus && IsEditableControl(focused);
            }
            catch (Automation.ElementNotAvailableException) { return false; }
            catch (COMException) { return false; }
            catch (InvalidOperationException) { return false; }
        }

        internal static bool IsEditableControl(Automation.AutomationElement element)
        {
            if (!element.Current.IsEnabled) return false;
            var type = element.Current.ControlType;
            if (type != Automation.ControlType.Edit && type != Automation.ControlType.Document) return false;
            object pattern;
            if (element.TryGetCurrentPattern(Automation.ValuePattern.Pattern, out pattern))
                return !((Automation.ValuePattern)pattern).Current.IsReadOnly;
            return element.TryGetCurrentPattern(Automation.TextPattern.Pattern, out pattern) &&
                object.Equals(((Automation.TextPattern)pattern).DocumentRange.GetAttributeValue(
                    Automation.TextPattern.IsReadOnlyAttribute), false);
        }

        internal static Window LoadWindow()
        {
            using (var stream = typeof(DesktopHost).Assembly.GetManifestResourceStream("Remote.MainWindow.xaml"))
                return (Window)XamlReader.Load(stream);
        }

        internal DesktopHost(Window view, bool remember = true, string profileDirectory = null, bool launchOnline = true)
        {
            window = view;
            rememberSettings = remember;
            ProfileDirectory = profileDirectory ?? DefaultProfileDirectory;
            Ui<TextBlock>("HostName").Text = Environment.MachineName;
            Ui<TextBlock>("LocalDeviceName").Text = Environment.MachineName;
            Ui<TextBlock>("HomeVersion").Text = "v" + ReleaseUpdates.CurrentVersion.ToString(3);
            Ui<Button>("ConnectWindows").Click += delegate { OpenController(null); };
            Ui<Button>("ViewPhone").Click += delegate { OpenController(null, null, true); };
            Ui<Button>("OpenWall").Click += delegate { OpenViewingWall(); };
            WireHome();
            var mode = Ui<ComboBox>("ConnectionMode");
            if (rememberSettings)
            {
                mode.SelectedIndex = 2;
                Ui<CheckBox>("EnableControl").IsChecked = true;
                Ui<CheckBox>("EnableClipboard").IsChecked = true;
            }
            mode.SelectionChanged += delegate { SelectMode(); };
            var addresses = Ui<ComboBox>("LanAddress");
            addresses.ItemsSource = LocalAddresses();
            if (addresses.Items.Count != 0) addresses.SelectedIndex = 0;
            Ui<CheckBox>("EnableAudio").IsEnabled = File.Exists(ProgramPath("remote-audio-capture.exe"));
            Ui<CheckBox>("EnableAudio").IsChecked = rememberSettings && Ui<CheckBox>("EnableAudio").IsEnabled;
            Ui<CheckBox>("PasswordAccess").Checked += delegate { SelectMode(); };
            Ui<CheckBox>("PasswordAccess").Unchecked += delegate { SelectMode(); };
            if (rememberSettings)
            {
                ApplyTrialSignal();
                RestoreProfile();
                LoadPrivacyPreferences();
                RestoreDeviceAliases();
                RestoreControllerDevices();
            }
            RenderDeviceRows();
            SelectMode();
            Ui<Button>("OpenSettings").Click += delegate { OpenSettings(); };
            Ui<Button>("TestNetwork").Click += delegate { OpenNetwork(); };
            Ui<Button>("PrivacyOptions").Click += delegate { EditPrivacy(); };
            Ui<Button>("CloseSettings").Click += delegate { SetSetup(false); };
            Ui<Button>("OpenDiagnostic").Click += delegate { OpenDiagnostic(); };
            Ui<Button>("OpenUpdates").Click += delegate { OpenUpdates(); };
            Ui<Button>("StartShare").Click += StartShare;
            Ui<Button>("StopShare").Click += delegate {
                resumeAfterStop = directoryMode && rememberSettings;
                StopShare();
            };
            Ui<Button>("CopyDeviceId").Click += delegate {
                if (deviceCode != null) CopyPrivateText(deviceCode, "已复制设备 ID。");
            };
            Ui<Button>("CopyDeviceLink").Click += delegate {
                if (deviceCode != null) CopyPrivateText("remote://connect/" + deviceCode, "已复制邀请链接。");
            };
            Ui<Button>("CopyTemporaryPassword").Click += delegate {
                if (Ui<Button>("CopyTemporaryPassword").IsEnabled)
                    CopyPrivateText(temporaryCode, "已复制临时密码。");
            };
            Ui<Button>("EditFixedPassword").Click += delegate { EditFixedPassword(); };
            Ui<Button>("EditControlAccess").Click += delegate { EditControlAccess(); };
            Ui<Button>("CopyInvitation").Click += delegate { CopyInvitation(); };
            Ui<Button>("SendClipboard").Click += delegate { SendClipboard(); };
            clipboardTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(400) };
            clipboardTimer.Tick += delegate { SyncLocalClipboard(); };
            var syncClipboard = Ui<CheckBox>("SyncClipboard");
            syncClipboard.Checked += delegate { PublishClipboardSync(); };
            syncClipboard.Unchecked += delegate { PublishClipboardSync(); };
            Ui<Button>("CopyRemoteText").Click += delegate {
                if (clipboardEpoch != null && remoteText != null) CopyPrivateText(remoteText, "已复制收到的文字。");
            };
            WireFilePanel();
            Ui<Button>("Decline").Click += delegate { Respond(false); };
            Ui<Button>("Approve").Click += delegate { Respond(true); };
            Ui<CheckBox>("GrantControl").Unchecked += delegate { Ui<CheckBox>("GrantAdmin").IsChecked = false; };
            Ui<CheckBox>("GrantAdmin").Checked += delegate {
                Ui<CheckBox>("GrantControl").Content = "允许键鼠控制（管理员模式不提供隐私屏）";
            };
            Ui<CheckBox>("GrantAdmin").Unchecked += delegate {
                Ui<CheckBox>("GrantControl").Content = "允许键鼠控制和隐私屏";
            };
            window.SourceInitialized += delegate { ApplyBackdrop(); };
            window.Closing += CloseWindow;

            tray = new Dialogs.NotifyIcon { Icon = System.Drawing.SystemIcons.Application, Text = "Remote · 未共享" };
            var trayMenu = new Dialogs.ContextMenuStrip();
            trayMenu.Items.Add("打开 Remote", null, delegate { window.Dispatcher.BeginInvoke(new Action(Activate)); });
            trayStop = (Dialogs.ToolStripMenuItem)trayMenu.Items.Add("暂停接收连接", null,
                delegate { window.Dispatcher.BeginInvoke(new Action(StopShare)); });
            trayMenu.Items.Add("连接诊断", null, delegate {
                window.Dispatcher.BeginInvoke(new Action(() => { Activate(); OpenDiagnostic(); }));
            });
            trayMenu.Items.Add("版本与更新", null, delegate {
                window.Dispatcher.BeginInvoke(new Action(() => { Activate(); OpenUpdates(); }));
            });
            trayMenu.Items.Add("退出 Remote", null, delegate { window.Dispatcher.BeginInvoke(new Action(Exit)); });
            trayStop.Enabled = false;
            tray.ContextMenuStrip = trayMenu;
            tray.DoubleClick += delegate { window.Dispatcher.BeginInvoke(new Action(Activate)); };
            tray.Visible = true;
            window.Closed += delegate {
                if (viewingWall != null) viewingWall.CloseForExit();
                foreach (var controller in controllerWindows.ToArray()) controller.Close();
                tray.Dispose(); trayMenu.Dispose();
            };
            InitializeUpdates();
            ResetSession();
            if (rememberSettings && launchOnline && ReadyToGoOnline())
                window.Loaded += delegate { StartShare(null, null); };
        }

        private T Ui<T>(string name) where T : FrameworkElement { return (T)window.FindName(name); }

        private static string ProgramPath(string file) { return Path.Combine(AppDomain.CurrentDomain.BaseDirectory, file); }

        private bool ReadyToGoOnline()
        {
            return Ui<ComboBox>("ConnectionMode").SelectedIndex == 2 &&
                Ui<TextBox>("SignalAddress").Text.Trim().Length != 0;
        }

        private void SetSetup(bool open)
        {
            Ui<Border>("SetupPanel").Visibility = open ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("StartShare").Visibility = open && !running ? Visibility.Visible : Visibility.Collapsed;
            Ui<TextBlock>("SetupRequired").Visibility = !open && !ReadyToGoOnline() && !running
                ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("OpenSettings").Content = open ? "返回" : UpdateSettingsLabel;
            UpdatePage();
        }

        private void OpenSettings()
        {
            if (running)
            {
                var button = Ui<Button>("OpenSettings");
                var menu = new ContextMenu { PlacementTarget = button };
                bool idle = !stopping && Ui<TextBlock>("StateLabel").Text == "在线";
                var control = new MenuItem { Header = Ui<CheckBox>("EnableControl").IsChecked == true ?
                    "关闭键鼠控制" : "启用键鼠控制", IsEnabled = idle };
                control.Click += delegate { EditControlAccess(); };
                var clipboard = new MenuItem { Header = Ui<CheckBox>("EnableClipboard").IsChecked == true ?
                    "关闭剪贴板共享" : "启用剪贴板共享", IsEnabled = idle };
                clipboard.Click += delegate { EditSharingOption("EnableClipboard"); };
                var audio = new MenuItem { Header = Ui<CheckBox>("EnableAudio").IsChecked == true ?
                    "关闭系统声音共享" : "启用系统声音共享", IsEnabled = idle && File.Exists(ProgramPath("remote-audio-capture.exe")) };
                audio.Click += delegate { EditSharingOption("EnableAudio"); };
                var autoPlay = Ui<CheckBox>("AutoPlayRemoteAudio");
                var playback = new MenuItem { Header = "控制其他电脑时在本机播放声音", IsCheckable = true,
                    IsChecked = autoPlay.IsChecked == true, IsEnabled = idle };
                playback.Click += delegate {
                    autoPlay.IsChecked = playback.IsChecked;
                    pendingProfile = CurrentProfile();
                    SavePendingProfile();
                };
                menu.Items.Add(control);
                menu.Items.Add(audio);
                menu.Items.Add(playback);
                menu.Items.Add(clipboard);
                menu.Items.Add(LocalWakeMenuItem(idle));
                menu.Items.Add(NetworkMenuItem());
                menu.Items.Add(ControllerKeyMenuItem());
                menu.Items.Add(PrivacyMenuItem());
                menu.Items.Add(DiagnosticMenuItem());
                menu.Items.Add(TrafficMenuItem());
                menu.Items.Add(UpdateMenuItem());
                var pause = new MenuItem { Header = "暂停接收连接" };
                pause.Click += delegate { StopShare(); };
                menu.Items.Add(pause);
                menu.IsOpen = true;
                return;
            }
            if (ReadyToGoOnline() && Ui<Border>("SetupPanel").Visibility != Visibility.Visible)
            {
                var menu = new ContextMenu { PlacementTarget = Ui<Button>("OpenSettings") };
                var resume = new MenuItem { Header = "恢复接收连接" };
                resume.Click += delegate { StartShare(null, null); };
                var setup = new MenuItem { Header = "配置设备" };
                setup.Click += delegate { SetSetup(true); };
                menu.Items.Add(resume);
                menu.Items.Add(setup);
                menu.Items.Add(LocalWakeMenuItem(true));
                menu.Items.Add(NetworkMenuItem());
                menu.Items.Add(ControllerKeyMenuItem());
                menu.Items.Add(PrivacyMenuItem());
                menu.Items.Add(DiagnosticMenuItem());
                menu.Items.Add(TrafficMenuItem());
                menu.Items.Add(UpdateMenuItem());
                menu.IsOpen = true;
                return;
            }
            SetSetup(Ui<Border>("SetupPanel").Visibility != Visibility.Visible);
        }

        private void EditFixedPassword()
        {
            if (!running || stopping || Ui<TextBlock>("StateLabel").Text != "在线") return;
            var prompt = new Window {
                Owner = window, Title = "固定密码", Width = 374, SizeToContent = SizeToContent.Height,
                ResizeMode = ResizeMode.NoResize, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                Background = new SolidColorBrush(Color.FromRgb(248, 250, 252)), FontFamily = window.FontFamily,
                FontSize = 14, ShowInTaskbar = false
            };
            var panel = new StackPanel { Margin = new Thickness(20) };
            var password = new PasswordBox { MaxLength = 128, MinHeight = 34, Margin = new Thickness(0, 10, 0, 0) };
            System.Windows.Automation.AutomationProperties.SetName(password, "新固定密码");
            var hint = new TextBlock { Text = "至少 12 个字符", Foreground = Brushes.DimGray };
            panel.Children.Add(hint);
            panel.Children.Add(password);
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                Margin = new Thickness(0, 16, 0, 0) };
            var save = new Button { Content = "保存", IsDefault = true, MinWidth = 72, Padding = new Thickness(9, 5, 9, 5) };
            var remove = new Button { Content = "关闭固定密码", Margin = new Thickness(0, 0, 8, 0), Padding = save.Padding,
                Visibility = fixedPassword ? Visibility.Visible : Visibility.Collapsed };
            bool disable = false;
            remove.Click += delegate { disable = true; prompt.DialogResult = true; };
            save.Click += delegate {
                if (!ValidFixedPassword(password.Password))
                {
                    hint.Text = "请输入至少 12 个字符、最多 128 个 UTF-8 字节的密码。";
                    return;
                }
                prompt.DialogResult = true;
            };
            actions.Children.Add(remove);
            actions.Children.Add(save);
            panel.Children.Add(actions);
            prompt.Content = panel;
            prompt.Loaded += delegate { password.Focus(); };
            if (prompt.ShowDialog() == true && running && !stopping && Ui<TextBlock>("StateLabel").Text == "在线")
            {
                Ui<CheckBox>("PasswordAccess").IsChecked = !disable;
                Ui<PasswordBox>("NewDevicePassword").Password = disable ? "" : password.Password;
                resumeAfterStop = true;
                StopShare();
            }
            password.Clear();
        }

        private void EditControlAccess()
        {
            if (!running || stopping || Ui<TextBlock>("StateLabel").Text != "在线") return;
            bool allow = Ui<CheckBox>("EnableControl").IsChecked != true;
            if (allow && MessageBox.Show(window,
                "允许通过设备密码验证的设备控制键鼠并开启隐私屏。本机可随时退出隐私屏或断开。通过申请连接的设备仍需你单独批准。",
                "启用键鼠控制", MessageBoxButton.OKCancel, MessageBoxImage.Information) != MessageBoxResult.OK) return;
            if (!running || stopping || Ui<TextBlock>("StateLabel").Text != "在线") return;
            Ui<CheckBox>("EnableControl").IsChecked = allow;
            resumeAfterStop = true;
            StopShare();
        }

        private void EditSharingOption(string name)
        {
            if (!running || stopping || Ui<TextBlock>("StateLabel").Text != "在线") return;
            var option = Ui<CheckBox>(name);
            option.IsChecked = option.IsChecked != true;
            resumeAfterStop = true;
            StopShare();
        }

        private static string[] LocalAddresses()
        {
            var networkInterfaces = NetworkInterface.GetAllNetworkInterfaces().Where(adapter =>
                adapter.OperationalStatus == OperationalStatus.Up && adapter.NetworkInterfaceType != NetworkInterfaceType.Loopback);
            return networkInterfaces.Select(adapter => adapter.GetIPProperties())
                .OrderByDescending(properties => properties.GatewayAddresses.Any(gateway =>
                    gateway.Address.AddressFamily == AddressFamily.InterNetwork && !gateway.Address.Equals(IPAddress.Any)))
                .SelectMany(properties => properties.UnicastAddresses)
                .Select(unicast => unicast.Address)
                .Where(IsPrivateV4)
                .Select(address => address.ToString()).Distinct().ToArray();
        }

        private static bool IsPrivateV4(IPAddress address)
        {
            var bytes = address.GetAddressBytes();
            return bytes.Length == 4 && (bytes[0] == 10 || bytes[0] == 127 ||
                (bytes[0] == 172 && bytes[1] >= 16 && bytes[1] <= 31) || (bytes[0] == 192 && bytes[1] == 168));
        }

        private void SelectMode()
        {
            var mode = Ui<ComboBox>("ConnectionMode").SelectedIndex;
            Ui<TextBlock>("ConnectionSummary").Text = mode == 2 ? "自动连接 · 已绑定设备" : mode == 1 ? "跨网邀请" : "局域网邀请";
            Ui<StackPanel>("LanSettings").Visibility = mode == 0 ? Visibility.Visible : Visibility.Collapsed;
            Ui<StackPanel>("WanSettings").Visibility = mode == 0 ? Visibility.Collapsed : Visibility.Visible;
            Ui<CheckBox>("PairDevice").Visibility = mode == 2 ? Visibility.Collapsed : Visibility.Visible;
            Ui<StackPanel>("DirectorySettings").Visibility = mode == 2 ? Visibility.Visible : Visibility.Collapsed;
            bool passwordAccess = mode == 2 && Ui<CheckBox>("PasswordAccess").IsChecked == true;
            Ui<StackPanel>("NewPasswordSettings").Visibility = passwordAccess ? Visibility.Visible : Visibility.Collapsed;
            Ui<TextBlock>("CapabilitiesLabel").Text = passwordAccess ? "密码会话的权限" : "可在确认时授权";
            if (!passwordAccess) Ui<PasswordBox>("NewDevicePassword").Clear();
            if (!running && tray != null) ResetSession();
        }

        private string Settings()
        {
            var mode = Ui<ComboBox>("ConnectionMode").SelectedIndex;
            var address = "";
            var signal = "";
            var certificate = "";
            var identity = "";
            var pair = false;
            directoryMode = mode == 2;
            if (mode == 0)
            {
                string value = Ui<ComboBox>("LanAddress").Text.Trim();
                IPAddress parsed;
                ushort port;
                if (!IPAddress.TryParse(value, out parsed) || !IsPrivateV4(parsed) || parsed.ToString() != value ||
                    !ushort.TryParse(Ui<TextBox>("LanPort").Text, NumberStyles.None, CultureInfo.InvariantCulture, out port) || port == 0)
                    throw new InvalidOperationException("请填写本机的私有 IPv4 地址及 1–65535 的监听端口。");
                address = value + ":" + port.ToString(CultureInfo.InvariantCulture);
            }
            else
            {
                signal = Ui<TextBox>("SignalAddress").Text.Trim();
                Uri endpoint;
                if (!Uri.TryCreate(signal, UriKind.Absolute, out endpoint) || endpoint.Scheme != Uri.UriSchemeHttps)
                    throw new InvalidOperationException("请输入 HTTPS 信令地址。");
                certificate = Ui<TextBox>("CertificatePath").Text.Trim();
                identity = Ui<TextBox>("DeviceDirectory").Text.Trim();
                pair = !directoryMode && Ui<CheckBox>("PairDevice").IsChecked == true;
                if (identity.Length == 0 && (directoryMode || pair || Ui<PasswordBox>("DeviceToken").Password.Length != 0 ||
                                             !String.IsNullOrEmpty(DeviceTokenFromEnvironment())))
                    identity = Path.Combine(ProfileDirectory, "identity");
            }
            bool passwordAccess = directoryMode && Ui<CheckBox>("PasswordAccess").IsChecked == true;
            string newPassword = passwordAccess ? Ui<PasswordBox>("NewDevicePassword").Password : "";
            if (newPassword.Length != 0 && !ValidFixedPassword(newPassword))
                throw new InvalidOperationException("设备密码至少需要 12 个字符，最多 128 个 UTF-8 字节。");
            return json.Serialize(new {
                address = address, signal = signal, certificate = certificate, deviceDir = identity,
                proxy = signal.Length == 0 ? "" : NetworkPreferences.Load(ProfileDirectory,signal),
                directory = directoryMode, pairDevice = pair, control = Ui<CheckBox>("EnableControl").IsChecked == true,
                audio = Ui<CheckBox>("EnableAudio").IsChecked == true,
                clipboard = Ui<CheckBox>("EnableClipboard").IsChecked == true,
                files = Ui<CheckBox>("EnableFiles").IsChecked == true,
                passwordAccess = passwordAccess,
                temporaryAccess = directoryMode && rememberSettings,
                automatic = directoryMode && rememberSettings,
                newDevicePassword = newPassword,
            });
        }

        private static bool ValidFixedPassword(string password)
        {
            return Regex.Matches(password, @"[\uD800-\uDBFF][\uDC00-\uDFFF]|[^\uD800-\uDFFF]").Count >= 12 &&
                Encoding.UTF8.GetByteCount(password) <= 128 && !Regex.IsMatch(password, @"\p{Cc}");
        }

        private async void StartShare(object sender, RoutedEventArgs args)
        {
            if (running) return;
            string settings;
            try { settings = Settings(); }
            catch (InvalidOperationException error) { Detail(error.Message); return; }
            pendingProfile = rememberSettings ? CurrentProfile() : null;

            running = true;
            stopping = false;
            SetSetup(false);
            Detail("");
            Status("启动中", "正在启动共享", "请稍候，正在准备连接。");
            ShowRunning(true);
            using (var host = new Process())
            {
                var started = false;
                try
                {
                    host.StartInfo = new ProcessStartInfo {
                        FileName = ProgramPath("remote-lan-host.exe"), Arguments = "-desktop-ui",
                        WorkingDirectory = AppDomain.CurrentDomain.BaseDirectory, UseShellExecute = false, CreateNoWindow = true,
                        RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true,
                        StandardOutputEncoding = Encoding.UTF8
                    };
                    string registration = Ui<ComboBox>("ConnectionMode").SelectedIndex == 0
                        ? "" : Ui<PasswordBox>("DeviceToken").Password.Trim();
                    host.StartInfo.EnvironmentVariables["REMOTE_PRIVACY_PROFILE"] = rememberSettings ? ProfileDirectory : "";
                    if (registration.Length != 0)
                        host.StartInfo.EnvironmentVariables["REMOTE_DEVICE_TOKEN"] = registration;
                    started = host.Start();
                    if (!started) throw new InvalidOperationException("未能启动共享程序。");
                    host.BeginErrorReadLine();
                    commands = new StreamWriter(host.StandardInput.BaseStream, new UTF8Encoding(false)) { AutoFlush = true };
                    commands.WriteLine(settings);
                    settings = null;
                    Ui<PasswordBox>("NewDevicePassword").Clear();
                    string line;
                    while ((line = await host.StandardOutput.ReadLineAsync()) != null)
                    {
                        if (line.Length > 8192) throw new InvalidDataException("共享程序发回了无效的状态消息。");
                        Receive(json.Deserialize<Dictionary<string, object>>(line));
                    }
                }
                catch (Exception error) { Detail("共享程序出错 · " + error.Message); }
                CloseCommands();
                if (started)
                {
                    await Task.Run(() => host.WaitForExit());
                    if (!stopping && host.ExitCode != 0 && Ui<TextBlock>("Detail").Text.Length == 0)
                        Detail("共享程序意外退出。请检查网络配置和程序文件。");
                }
                FinishControl();
                FinishDiagnostic(stopping ? "本机停止共享" : started && host.ExitCode == 0 ? "会话结束" : "共享程序异常退出");
                running = false;
                pendingProfile = null;
                ResetSession();
                ShowRunning(false);
                if (closeAfterStop) window.Close();
                else if (resumeAfterStop)
                {
                    resumeAfterStop = false;
                    StartShare(null, null);
                }
                else FinishUpdateDrain();
            }
        }

        private static string Text(Dictionary<string, object> data, string key)
        {
            object value;
            return data.TryGetValue(key, out value) ? value as string ?? "" : "";
        }

        private static bool Flag(Dictionary<string, object> data, string key)
        {
            object value;
            return data.TryGetValue(key, out value) && value is bool && (bool)value;
        }

        internal void Receive(Dictionary<string, object> data)
        {
            if (data == null || stopping) return;
            var type = Text(data, "type");
            if (type.StartsWith("file-", StringComparison.Ordinal))
            {
                ReceiveFileEvent(type, data);
                return;
            }
            switch (type)
            {
                case "invitation":
                    SavePendingProfile();
                    Status("等待连接", "一次性邀请", "复制完整邀请，在 Android 的连接页面粘贴。");
                    invitation = Text(data, "text");
                    Ui<TextBlock>("InviteText").Text = invitation;
                    Ui<Border>("InvitationBox").Visibility = Visibility.Visible;
                    Ui<Button>("CopyInvitation").Visibility = Visibility.Visible;
                    break;
                case "online":
                    Detail("");
                    FinishControl();
                    FinishDiagnostic("会话结束，重新等待连接");
                    UpdateDashboard(data);
                    Ui<TextBlock>("SetupRequired").Visibility = Visibility.Collapsed;
                    Status("在线", "", "");
                    SavePendingProfile();
                    TryAutomaticUpdate();
                    break;
                case "update-idle":
                case "update-busy":
                    ReceiveUpdateDrain(Text(data, "code"), type == "update-idle");
                    break;
                case "temporary-used":
                    ShowTemporaryPassword("");
                    break;
                case "request":
                    var code = Text(data, "code");
                    if (!Regex.IsMatch(code, @"\A[0-9a-f]{8}\z")) return;
                    RecordDiagnostic("收到连接申请");
                    Status("待确认", "", "");
                    approvalCode = code;
                    Ui<TextBlock>("ApprovalCode").Text = approvalCode;
                    Ui<TextBlock>("ApprovalPeer").Text = Text(data, "text");
                    var control = Ui<CheckBox>("GrantControl");
                    var admin = Ui<CheckBox>("GrantAdmin");
                    var audio = Ui<CheckBox>("GrantAudio");
                    var clipboard = Ui<CheckBox>("GrantClipboard");
                    var files = Ui<CheckBox>("GrantFiles");
                    admin.IsChecked = false;
                    control.Content = "允许键鼠控制和隐私屏";
                    control.IsChecked = rememberSettings && Flag(data, "control");
                    audio.IsChecked = control.IsChecked == true && Flag(data, "audio");
                    clipboard.IsChecked = rememberSettings && Flag(data, "clipboard");
                    files.IsChecked = false;
                    control.Visibility = Flag(data, "control") ? Visibility.Visible : Visibility.Collapsed;
                    admin.Visibility = control.Visibility;
                    audio.Visibility = Flag(data, "audio") ? Visibility.Visible : Visibility.Collapsed;
                    clipboard.Visibility = Flag(data, "clipboard") ? Visibility.Visible : Visibility.Collapsed;
                    files.Visibility = Flag(data, "files") ? Visibility.Visible : Visibility.Collapsed;
                    Ui<StackPanel>("SessionOverview").Visibility = Visibility.Collapsed;
                    Ui<Grid>("Approval").Visibility = Visibility.Visible;
                    Ui<ScrollViewer>("ApprovalDetails").ScrollToTop();
                    if (rememberSettings) Activate();
                    break;
                case "connecting":
                    if (Flag(data, "admin"))
                    {
                        RecordDiagnostic("本机申请单次管理员窗口协助");
                        Status("连接中", "等待本机确认管理员窗口权限",
                            "请在本机完成 Windows 权限确认，并核对本次请求。取消将拒绝连接。");
                        break;
                    }
                    RecordDiagnostic(Flag(data, "password") ? "设备密码授权通过" : "本机确认连接");
                    Status("连接中", "正在建立连接", Flag(data, "password") ?
                        "已核验设备签名和连接密码。" : "已在 Windows 确认本次共享。");
                    break;
                case "sharing":
                    sessionGeneration++;
                    lockArmed = rememberSettings && lockAfterControl && Flag(data, "control");
                    sharingTraffic = TrafficHistory.Start(true);
                    clipboardSyncPreferred = true;
                    sharingScope = Flag(data, "control") ? "桌面和键鼠控制" : "桌面观看";
                    if (Flag(data, "admin")) sharingScope += " · 本次可操作管理员窗口";
                    if (lockArmed) sharingScope += " · 结束后锁屏";
                    if (Flag(data, "audio")) sharingScope += " · 已授权系统声音";
                    if (Flag(data, "clipboard")) sharingScope += " · 已授权文本剪贴板";
                    if (Flag(data, "files")) sharingScope += " · 已授权文件传输";
                    RecordDiagnostic("会话已连接");
                    diagnosticScope = sharingScope;
                    Status("共享中", "已连接", sharingScope);
                    Ui<TextBlock>("SharingTraffic").Text = sharingTraffic.Summary();
                    Ui<TextBlock>("SharingTraffic").Visibility = Visibility.Visible;
                    break;
                case "traffic":
                    if (sharingTraffic != null && sharingTraffic.Update(data))
                        Ui<TextBlock>("SharingTraffic").Text = sharingTraffic.Summary();
                    break;
                case "clipboard-ready":
                    var epoch = Text(data, "code");
                    if (sharingScope == null || !Regex.IsMatch(epoch, @"\A[0-9a-f]{16}\z")) return;
                    if (clipboardEpoch == epoch) return;
                    ClearClipboard();
                    var sync = Ui<CheckBox>("SyncClipboard");
                    sync.IsChecked = clipboardSyncPreferred;
                    clipboardEpoch = epoch;
                    Ui<StackPanel>("ClipboardPanel").Visibility = Visibility.Visible;
                    PublishClipboardSync();
                    break;
                case "clipboard-sync":
                    if (clipboardEpoch == null || clipboardEpoch != Text(data, "code")) return;
                    peerClipboardSync = Flag(data, "clipboard");
                    RefreshClipboardSync();
                    break;
                case "clipboard-text":
                    var text = Text(data, "text");
                    if (clipboardEpoch == null || text.Length == 0) return;
                    remoteText = text;
                    Ui<TextBlock>("RemoteText").Text = text;
                    Ui<Button>("CopyRemoteText").IsEnabled = true;
                    if (clipboardTimer.IsEnabled)
                        CopySynchronizedText(text, clipboardEpoch);
                    break;
                case "clipboard-unavailable":
                    ClearClipboard();
                    break;
                case "clipboard-sent":
                    if (clipboardEpoch != null) Detail("文字已交给传输通道。");
                    break;
                case "clipboard-busy":
                    if (clipboardEpoch != null)
                    {
                        if (clipboardTimer.IsEnabled) clipboardSequence = 0;
                        Detail("剪贴板通道繁忙，请稍后再试。");
                    }
                    break;
                case "recovering":
                    if (sharingScope != null)
                    {
                        var trigger = Text(data, "text");
                        routeChanging = trigger == "route-handoff";
                        if (routeChanging)
                        {
                            RecordDiagnostic("正在切换线路，暂停输入");
                            Status("恢复中", "正在切换线路", "键鼠暂时停用，仍可随时断开。");
                            break;
                        }
                        RecordDiagnostic(trigger == "heartbeat-timeout" ? "会话心跳超时，开始恢复" :
                            trigger == "ice-disconnected" ? "ICE 路径断开，开始恢复" :
                            trigger == "receiver-paused" ? "控制端暂停，开始恢复" : "网络中断，开始恢复");
                        Status("恢复中", "网络暂时中断", "正在恢复本次连接。");
                    }
                    break;
                case "video-prepared":
                    object duration;
                    if (diagnosticTimer == null || !data.TryGetValue("prepareMs", out duration) ||
                        !(duration is int) || (int)duration < 1 || (int)duration > 60000) break;
                    var result = Text(data, "text");
                    var label = result == "ready" ? "图形设备已就绪" :
                        result == "fallback" ? "图形设备准备超时，改用兼容采集" :
                        result == "deferred" ? "图形设备改为出画时启动" : null;
                    if (label != null) RecordDiagnostic(label + "，准备耗时 " + (int)duration + " 毫秒");
                    break;
                case "video-started":
                    if (sharingScope != null) RecordDiagnostic("主机已输出首帧视频");
                    break;
                case "ice-restart":
                    if (sharingScope != null) RecordDiagnostic("收到 ICE 重新协商请求");
                    break;
                case "ice-restart-answer":
                    if (sharingScope != null) RecordDiagnostic("已发送 ICE 重新协商应答");
                    break;
                case "recovery-expired":
                    if (sharingScope != null) RecordDiagnostic("网络恢复超时");
                    break;
                case "recovered":
                    if (sharingScope != null)
                    {
                        RecordDiagnostic(routeChanging ? "已切换线路" : "网络已恢复");
                        Status("共享中", routeChanging ? "已切换线路" : "已重新连接", sharingScope);
                    }
                    break;
                case "declined":
                    FinishDiagnostic("连接未获批准");
                    Status("无法连接", "连接未获批准", "");
                    Detail("连接被拒绝或确认已超时。");
                    break;
                case "retrying":
                    FinishControl();
                    FinishDiagnostic("本次连接失败，正在重新上线");
                    Status("恢复中", "正在重新上线", "正在连接信令服务。");
                    ShowTemporaryPassword("");
                    Detail(Text(data, "text"));
                    break;
                case "expired":
                    Detail("邀请已过期，请重新开始共享。");
                    break;
                case "error":
                    if (diagnosticTimer != null) RecordDiagnostic("共享程序报告错误");
                    Detail(Text(data, "text"));
                    break;
            }
        }

        private void UpdateDashboard(Dictionary<string, object> data)
        {
            fixedPassword = Flag(data, "fixed");
            Ui<TextBlock>("FixedPasswordState").Text = fixedPassword ? "已设置" : "未设置";
            ShowTemporaryPassword(Text(data, "temporary"));
            object raw;
            if (!data.TryGetValue("dashboard", out raw)) return;
            var dashboard = raw as Dictionary<string, object>;
            if (dashboard == null) return;
            var code = Text(dashboard, "code");
            if (!Regex.IsMatch(code, @"\A[1-9][0-9]{8}\z")) return;
            deviceCode = code;
            Ui<TextBlock>("DeviceId").Text = FormatID(code);
            Ui<Button>("CopyDeviceId").IsEnabled = true;
            Ui<Button>("CopyDeviceLink").IsEnabled = true;
            object entries;
            dashboardDevices = dashboard.TryGetValue("devices", out entries) ? entries as System.Collections.IEnumerable : null;
            MigrateTrialAliases();
            RenderDeviceRows();
        }

        private void Respond(bool approved)
        {
            string command = TakeDecision(approved);
            if (command == null) return;
            Status("处理中", "正在处理请求", "请稍候。");
            SendCommand(command);
        }

        internal string TakeDecision(bool approved)
        {
            if (approvalCode == null || stopping || !Regex.IsMatch(approvalCode, @"\A[0-9a-f]{8}\z")) return null;
            string command = "deny";
            if (approved)
            {
                bool control = Ui<CheckBox>("GrantControl").IsChecked == true;
                command = control ? "control" : "allow";
                if (control && Ui<CheckBox>("GrantAdmin").IsChecked == true) command = "control-admin";
                if (Ui<CheckBox>("GrantAudio").IsChecked == true) command += "-audio";
                if (Ui<CheckBox>("GrantClipboard").IsChecked == true) command += "-clipboard";
                if (Ui<CheckBox>("GrantFiles").IsChecked == true) command += "-files";
                command += " " + approvalCode;
            }
            approvalCode = null;
            return command;
        }

        private void CopyInvitation()
        {
            if (invitation == null) return;
            CopyPrivateText(invitation, "已复制邀请。请只交给本次连接的控制端。");
        }

        private void CopyPrivateText(string text, string message)
        {
            try { WritePrivateClipboard(text); Detail(message); }
            catch (ExternalException) { Detail("剪贴板正被占用，请再试一次。"); }
        }

        private static void WritePrivateClipboard(string text)
        {
            var clip = new DataObject(DataFormats.UnicodeText, text);
            clip.SetData("ExcludeClipboardContentFromMonitorProcessing", new MemoryStream(new byte[4]), false);
            Clipboard.SetDataObject(clip, true);
        }

        private async void CopySynchronizedText(string text, string epoch)
        {
            for (int attempt = 0; attempt < 5; attempt++)
            {
                if (!clipboardTimer.IsEnabled || clipboardEpoch != epoch || remoteText != text) return;
                try
                {
                    WritePrivateClipboard(text);
                    Detail("已同步 Android 剪贴板文字。");
                    return;
                }
                catch (ExternalException) { }
                if (attempt == 4) Detail("剪贴板正被占用，可手动复制收到的文字。");
                else await Task.Delay(140);
            }
        }

        private void SendClipboard()
        {
            if (clipboardEpoch == null) return;
            try
            {
                var text = Clipboard.GetText(TextDataFormat.UnicodeText);
                if (!ValidClipboardText(text))
                {
                    Detail("请使用 1–1000 UTF-8 字节的纯文本。");
                    return;
                }
                SendClipboardText(text);
            }
            catch (EncoderFallbackException) { Detail("剪贴板中的文字格式无效。"); }
            catch (ExternalException) { Detail("剪贴板正被占用，请再试一次。"); }
        }

        private static bool ValidClipboardText(string text)
        {
            return !string.IsNullOrEmpty(text) && text.Length <= ClipboardLimit && text.IndexOf('\0') < 0 &&
                ClipboardUtf8.GetByteCount(text) <= ClipboardLimit;
        }

        private void SendClipboardText(string text)
        {
            SendCommand("clipboard-send " + clipboardEpoch + " " + Convert.ToBase64String(ClipboardUtf8.GetBytes(text)));
        }

        private void SyncLocalClipboard()
        {
            if (clipboardEpoch == null) return;
            uint sequence = GetClipboardSequenceNumber();
            if (sequence == 0 || sequence == clipboardSequence) return;
            try
            {
                var clip = Clipboard.GetDataObject();
                if (GetClipboardSequenceNumber() != sequence) return;
                clipboardSequence = sequence;
                if (clip == null || clip.GetDataPresent("ExcludeClipboardContentFromMonitorProcessing", false)) return;
                var text = clip.GetData(DataFormats.UnicodeText, false) as string;
                if (ValidClipboardText(text) && GetClipboardSequenceNumber() == sequence) SendClipboardText(text);
            }
            catch (EncoderFallbackException) { }
            catch (ExternalException) { clipboardSequence = 0; }
        }

        private void PublishClipboardSync()
        {
            if (clipboardEpoch != null)
            {
                clipboardSyncPreferred = Ui<CheckBox>("SyncClipboard").IsChecked == true;
                SendCommand("clipboard-sync " + clipboardEpoch + (clipboardSyncPreferred ? "/1" : "/0"));
            }
            RefreshClipboardSync();
        }

        private void RefreshClipboardSync()
        {
            bool enabled = clipboardEpoch != null && peerClipboardSync && Ui<CheckBox>("SyncClipboard").IsChecked == true;
            if (enabled == clipboardTimer.IsEnabled) return;
            if (enabled)
            {
                clipboardSequence = GetClipboardSequenceNumber();
                clipboardTimer.Start();
            }
            else clipboardTimer.Stop();
        }

        private void ClearClipboard()
        {
            clipboardTimer.Stop();
            clipboardEpoch = null;
            peerClipboardSync = false;
            Ui<CheckBox>("SyncClipboard").IsChecked = false;
            remoteText = null;
            Ui<TextBlock>("RemoteText").Text = "";
            Ui<Button>("CopyRemoteText").IsEnabled = false;
            Ui<StackPanel>("ClipboardPanel").Visibility = Visibility.Collapsed;
        }

        private void StopShare()
        {
            if (!running || stopping) return;
            stopping = true;
            Ui<Button>("StopShare").IsEnabled = false;
            trayStop.Enabled = false;
            Status("正在停止", "正在结束共享", "正在关闭会话并释放远程输入。");
            ShowTemporaryPassword("");
            Detail("");
            SendCommand("stop");
            CloseCommands();
        }

        private void SendCommand(string command)
        {
            try { if (commands != null) commands.WriteLine(command); }
            catch (IOException) { CloseCommands(); }
        }

        private void CloseCommands()
        {
            if (commands == null) return;
            try { commands.Dispose(); }
            catch (IOException) { }
            commands = null;
        }

        private void CloseWindow(object sender, CancelEventArgs args)
        {
            if (rememberSettings && !exitRequested)
            {
                args.Cancel = true;
                window.Hide();
                if (!notifiedAboutTray)
                {
                    notifiedAboutTray = true;
                    tray.ShowBalloonTip(3500, "Remote 正在后台运行", "可从系统托盘打开或退出 Remote。", Dialogs.ToolTipIcon.Info);
                }
                return;
            }
            if (!running) return;
            args.Cancel = true;
            closeAfterStop = true;
            StopShare();
        }

        internal void Exit()
        {
            exitRequested = true;
            resumeAfterStop = false;
            window.Close();
        }

        internal void Activate()
        {
            if (exitRequested) return;
            window.Show();
            if (window.WindowState == WindowState.Minimized) window.WindowState = WindowState.Normal;
            window.Activate();
        }

        internal void ShowRunning(bool nowRunning)
        {
            Ui<StackPanel>("Settings").IsEnabled = !nowRunning;
            SetSetup(!rememberSettings && !nowRunning);
            trayStop.Enabled = nowRunning;
        }

        private void ResetSession()
        {
            ShowTemporaryPassword("");
            Status(rememberSettings ? "离线" : "未共享", "", "");
            Ui<TextBlock>("SetupRequired").Visibility = rememberSettings && !ReadyToGoOnline()
                ? Visibility.Visible : Visibility.Collapsed;
        }

        private void Status(string state, string title, string description)
        {
            if (state != "恢复中") routeChanging = false;
            ClearClipboard();
            ClearFiles();
            if (state != "共享中" && state != "恢复中") sharingScope = null;
            invitation = null;
            approvalCode = null;
            Ui<TextBlock>("InviteText").Text = "";
            Ui<Border>("InvitationBox").Visibility = Visibility.Collapsed;
            Ui<Button>("CopyInvitation").Visibility = Visibility.Collapsed;
            Ui<Grid>("Approval").Visibility = Visibility.Collapsed;
            bool showSession = title.Length != 0;
            Ui<StackPanel>("SessionOverview").Visibility = showSession ? Visibility.Visible : Visibility.Collapsed;
            Ui<Border>("LivePanel").Visibility = showSession || state == "待确认" ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("EditFixedPassword").IsEnabled = state == "在线";
            bool control = Ui<CheckBox>("EnableControl").IsChecked == true;
            Ui<Button>("EditControlAccess").IsEnabled = state == "在线";
            Ui<Button>("EditControlAccess").Content = control ? "关闭" : "启用";
            Ui<TextBlock>("ControlAccessState").Text = control ? "已开启" : "仅观看";
            bool disconnect = state == "连接中" || state == "共享中" || state == "恢复中" && sharingScope != null ||
                state == "等待连接" || (state == "待确认" && !rememberSettings);
            var stop = Ui<Button>("StopShare");
            stop.Visibility = disconnect ? Visibility.Visible : Visibility.Collapsed;
            stop.IsEnabled = disconnect && !stopping;
            Ui<TextBlock>("StateLabel").Text = state;
            Ui<TextBlock>("PanelTitle").Text = title;
            Ui<TextBlock>("SessionText").Text = description;
            tray.Text = "Remote · " + state;
            UpdateHomeStatus(state);
        }

        private void Detail(string detail)
        {
            Ui<TextBlock>("Detail").Text = detail;
            Ui<TextBlock>("SettingsDetail").Text = detail;
        }

        private void ApplyBackdrop()
        {
            if (SystemParameters.HighContrast) return;
            var hwnd = new WindowInteropHelper(window).Handle;
            var dark = 0;
            DwmSetWindowAttribute(hwnd, 20, ref dark, sizeof(int));
            var acrylic = 3;
            if (DwmSetWindowAttribute(hwnd, 38, ref acrylic, sizeof(int)) < 0) return;
            var margins = new Margins { Left = -1, Right = -1, Top = -1, Bottom = -1 };
            if (DwmExtendFrameIntoClientArea(hwnd, ref margins) < 0) return;
            var source = HwndSource.FromHwnd(hwnd);
            source.CompositionTarget.BackgroundColor = Colors.Transparent;
            window.Background = Brushes.Transparent;
            var canvas = Ui<Grid>("Canvas");
            canvas.Background = new SolidColorBrush(Color.FromArgb(240, 242, 244, 247));
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct Margins { public int Left, Right, Top, Bottom; }
        [DllImport("dwmapi.dll")]
        private static extern int DwmSetWindowAttribute(IntPtr window, int attribute, ref int value, int size);
        [DllImport("dwmapi.dll")]
        private static extern int DwmExtendFrameIntoClientArea(IntPtr window, ref Margins margins);
    }
}
