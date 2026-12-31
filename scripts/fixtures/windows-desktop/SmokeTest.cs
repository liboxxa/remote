using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Sockets;
using System.Reflection;
using System.Security.Cryptography;
using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Automation = System.Windows.Automation;
using Forms = System.Windows.Forms;

namespace Remote.Desktop
{
    internal static class SmokeTest
    {
        [STAThread]
        private static int Main(string[] arguments)
        {
            if (arguments.Length == 2 && arguments[1] == "--controller-session")
                return WindowsControllerSmoke.Run(arguments[0]);
            if (arguments.Length == 2 && arguments[1] == "--signal-migration")
            {
                var application = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
                try { TestSignalMigration(arguments[0]); }
                finally { application.Shutdown(); }
                return 0;
            }
            if (arguments.Length == 3 && arguments[1] == "--release-feed")
            {
                TestReleaseFeed(arguments[0], arguments[2]);
                return 0;
            }
            if (arguments.Length == 2 && arguments[1] == "--version-appearance")
            {
                TestVersionAppearance(arguments[0]);
                return 0;
            }
            bool liveClipboard = arguments.Length == 2 && arguments[1] == "--clipboard-sync";
            if (arguments.Length != 1 && arguments.Length != 3 && !liveClipboard) return 2;
            var app = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
            if (arguments.Length == 3)
            {
                try { TestAutoOnline(arguments[0], arguments[1], arguments[2]); }
                finally { app.Shutdown(); }
                return 0;
            }
            if (typeof(DesktopHost).Assembly.GetManifestResourceInfo("Remote.SignalOrigin") != null)
                TestTrialSetup(arguments[0]);
            var window = DesktopHost.LoadWindow();
            try
            {
                Directory.CreateDirectory(arguments[0]);
                TestPreviousProfile(arguments[0]);
                TestControllerProfileReuse(arguments[0]);
                var controller = new DesktopHost(window, false);
                TestLocalDeviceCard(arguments[0]);
                TestDeviceAliases(arguments[0]);
                TestPrivacyPreferences(arguments[0]);
                TestWakePacket();
                TestControllerKeys(arguments[0]);
                TestSessionPackage(arguments[0]);
                if (!FileBatch.ValidPaste(new [] { @"C:\folder\文档.txt" }) ||
                    FileBatch.ValidPaste(new [] { @"\\remote\share\a.bin" }) ||
                    FileBatch.ValidPaste(new [] { @"C:\temp\..\other.txt" }) ||
                    FileBatch.ValidPaste(new [] { @"C:\temp\a.bin:hidden" }) ||
                    FileBatch.ValidPaste(new [] { @"C:\a", @"C:\A" }) ||
                    FileBatch.ValidPaste(new [] { @"C:relative.txt" }))
                    throw new InvalidOperationException("The clipboard file list did not stay within the expected local path format.");
                TestDiagnostics(arguments[0]);
                ((TextBlock)window.FindName("HostName")).Text = "测试电脑";
                var address = (ComboBox)window.FindName("LanAddress");
                address.ItemsSource = new[] { "192.168.1.20" };
                address.SelectedIndex = 0;
                ((CheckBox)window.FindName("EnableAudio")).IsEnabled = true;
                var target = (FrameworkElement)window.Content;
                Capture(target, Path.Combine(arguments[0], "ready.png"));
                var connectWindows = (Button)window.FindName("ConnectWindows");
                var saved = (ScrollViewer)window.FindName("SavedDevices");
                if (saved.IsAncestorOf(connectWindows) || connectWindows.ActualWidth == 0 ||
                    connectWindows.Content.ToString() != "控制另一台 Windows")
                    throw new InvalidOperationException("The Windows controller must be reachable from the home header.");

                var request = new Dictionary<string, object> {
                    { "type", "request" }, { "text", "测试控制端" }, { "code", "cafe1234" },
                    { "control", true }, { "audio", true }, { "clipboard", true }, { "files", true }
                };
                controller.ShowRunning(true);
                controller.Receive(request);
                var control = (CheckBox)window.FindName("GrantControl");
                var admin = (CheckBox)window.FindName("GrantAdmin");
                var audio = (CheckBox)window.FindName("GrantAudio");
                var clipboard = (CheckBox)window.FindName("GrantClipboard");
                var files = (CheckBox)window.FindName("GrantFiles");
                var code = (TextBlock)window.FindName("ApprovalCode");
                if (code.Text != "cafe1234" || control.IsChecked != false || admin.IsChecked != false || admin.IsEnabled ||
                    audio.IsChecked != false ||
                    clipboard.IsChecked != false || files.IsChecked != false || control.Visibility != Visibility.Visible ||
                    audio.Visibility != Visibility.Visible || clipboard.Visibility != Visibility.Visible ||
                    files.Visibility != Visibility.Visible)
                    throw new InvalidOperationException("A new request must show its code with unselected permissions.");
                Capture(target, Path.Combine(arguments[0], "approval.png"));
                CheckApprovalButtons(window, target, arguments[0]);
                if (controller.TakeDecision(true) != "allow cafe1234" || controller.TakeDecision(true) != null)
                    throw new InvalidOperationException("An approval reused its code or granted extra permissions.");
                controller.Receive(request);
                target.UpdateLayout();
                if (((ScrollViewer)window.FindName("ApprovalDetails")).VerticalOffset != 0)
                    throw new InvalidOperationException("A new request did not restore the approval code.");
                control.IsChecked = true;
                audio.IsChecked = true;
                clipboard.IsChecked = true;
                files.IsChecked = true;
                if (controller.TakeDecision(true) != "control-audio-clipboard-files cafe1234")
                    throw new InvalidOperationException("Selected permissions were missing from the request.");
                controller.Receive(request);
                control.IsChecked = true;
                admin.IsChecked = true;
                control.IsChecked = false;
                if (admin.IsChecked == true || admin.IsEnabled) throw new InvalidOperationException("Admin must follow control.");
                control.IsChecked = true;
                admin.IsChecked = true;
                if (!admin.IsEnabled || controller.TakeDecision(true) != "control-admin cafe1234")
                    throw new InvalidOperationException("Explicit one-time Windows assistance was dropped.");
                controller.Receive(request);
                control.IsChecked = true;
                if (admin.IsChecked == true || controller.TakeDecision(true) != "control cafe1234")
                    throw new InvalidOperationException("Administrator approval was reused.");
                request["control"] = false;
                controller.Receive(request);
                if (admin.Visibility != Visibility.Collapsed || controller.TakeDecision(true) != "allow cafe1234")
                    throw new InvalidOperationException("Viewing-only request exposed assistance.");
                request["control"] = true;
                controller.Receive(request);
                if (controller.TakeDecision(false) != "deny") throw new InvalidOperationException("Missing deny command.");

                controller.Receive(new Dictionary<string, object> { { "type", "sharing" } });
                controller.Receive(new Dictionary<string, object> { { "type", "recovering" } });
                controller.Receive(new Dictionary<string, object> { { "type", "recovered" } });
                if (((TextBlock)window.FindName("SessionText")).Text != "桌面观看")
                    throw new InvalidOperationException("Recovery lost the approved sharing scope.");

                var clipboardPanel = (StackPanel)window.FindName("ClipboardPanel");
                var remoteText = (TextBlock)window.FindName("RemoteText");
                var copy = (Button)window.FindName("CopyRemoteText");
                controller.Receive(new Dictionary<string, object> { { "type", "sharing" }, { "clipboard", true } });
                controller.Receive(new Dictionary<string, object> { { "type", "clipboard-ready" }, { "code", "0123456789abcdef" } });
                if (clipboardPanel.Visibility != Visibility.Visible || copy.IsEnabled)
                    throw new InvalidOperationException("The clipboard panel must start without any received text.");
                controller.Receive(new Dictionary<string, object> { { "type", "clipboard-text" }, { "text", "收到的测试文字" } });
                if (remoteText.Text != "收到的测试文字" || !copy.IsEnabled)
                    throw new InvalidOperationException("The clipboard panel did not show received text for explicit copying.");
                Capture(target, Path.Combine(arguments[0], "clipboard.png"));
                if (liveClipboard)
                {
                    TestClipboardSync(window, controller);
                    TestEditableControl();
                }
                controller.Receive(new Dictionary<string, object> { { "type", "recovering" } });
                if (clipboardPanel.Visibility != Visibility.Collapsed || remoteText.Text.Length != 0 || copy.IsEnabled)
                    throw new InvalidOperationException("The clipboard panel retained text during network recovery.");

                var filePanel = (StackPanel)window.FindName("FilePanel");
                controller.Receive(new Dictionary<string, object> { { "type", "sharing" }, { "files", true } });
                controller.Receive(new Dictionary<string, object> { { "type", "file-ready" }, { "code", "0123456789abcdef" } });
                controller.Receive(new Dictionary<string, object> {
                    { "type", "file-request" }, { "code", "fedcba9876543210" }, { "text", "测试文件.bin" }, { "size", 18400 }
                });
                if (filePanel.Visibility != Visibility.Visible ||
                    ((Button)window.FindName("AcceptFile")).Visibility != Visibility.Visible)
                    throw new InvalidOperationException("File reception did not require a visible approval.");
                Capture(target, Path.Combine(arguments[0], "files.png"));
                controller.Receive(new Dictionary<string, object> { { "type", "file-unavailable" } });
                if (filePanel.Visibility != Visibility.Collapsed)
                    throw new InvalidOperationException("File reception stayed visible after channel shutdown.");

                controller.ShowRunning(false);
                var mode = (ComboBox)window.FindName("ConnectionMode");
                mode.SelectedIndex = 2;
                var allowPassword = (CheckBox)window.FindName("PasswordAccess");
                var passwordSettings = (StackPanel)window.FindName("NewPasswordSettings");
                if (allowPassword.IsChecked != false || passwordSettings.Visibility != Visibility.Collapsed)
                    throw new InvalidOperationException("Password access must be off at first setup.");
                var copyLink = (Button)window.FindName("CopyDeviceLink");
                var copyTemporary = (Button)window.FindName("CopyTemporaryPassword");
                if (copyLink.IsEnabled || copyTemporary.IsEnabled)
                    throw new InvalidOperationException("Copy buttons should wait for a device ID and a temporary password.");
                allowPassword.IsChecked = true;
                if (passwordSettings.Visibility != Visibility.Visible)
                    throw new InvalidOperationException("Enabling password access did not show its settings.");
                controller.Receive(new Dictionary<string, object> {
                    { "type", "online" }, { "password", true }, { "fixed", true }, { "temporary", "928374650123" },
                    { "dashboard", new Dictionary<string, object> {
                        { "code", "123456789" },
                        { "devices", new[] {
                            new Dictionary<string, object> { { "code", "879123456" }, { "name", "测试设备" }, { "online", true } }
                        } }
                    } }
                });
                if (((TextBlock)window.FindName("DeviceId")).Text != "123 456 789" ||
                    ((TextBlock)window.FindName("TemporaryPassword")).Text != "•••• •••• ••••" ||
                    !copyLink.IsEnabled || !copyTemporary.IsEnabled ||
                    ((TextBlock)window.FindName("FixedPasswordState")).Text != "已设置" ||
                    ((StackPanel)window.FindName("DeviceRows")).Children.Count != 1 ||
                    ((Button)window.FindName("AllDevices")).ActualWidth <= 0)
                    throw new InvalidOperationException("The online home must display the current credentials and device list.");
                var showCode = (Button)window.FindName("ShowCode");
                showCode.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if (((TextBlock)window.FindName("TemporaryPassword")).Text != "9283 7465 0123")
                    throw new InvalidOperationException("The temporary code was not shown in the expected groups.");
                showCode.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if (liveClipboard)
                {
                    CheckPrivateCopy(copyLink, "remote://connect/123456789");
                    CheckPrivateCopy(copyTemporary, "928374650123");
                }
                Capture(target, Path.Combine(arguments[0], "password-setup.png"));
                ((Expander)window.FindName("ConnectionSetup")).IsExpanded = false;
                controller.ShowRunning(true);
                Capture(target, Path.Combine(arguments[0], "password.png"));
                if (((Button)window.FindName("StartShare")).Visibility != Visibility.Collapsed ||
                    ((Border)window.FindName("SetupPanel")).Visibility != Visibility.Collapsed)
                    throw new InvalidOperationException("The online home exposed the initial setup.");
                controller.Receive(new Dictionary<string, object> { { "type", "temporary-used" } });
                if (((TextBlock)window.FindName("TemporaryPassword")).Text != "—" || copyTemporary.IsEnabled)
                    throw new InvalidOperationException("The consumed password is still available.");
                controller.Receive(new Dictionary<string, object> { { "type", "online" }, { "temporary", "321098765432" } });
                if (!copyTemporary.IsEnabled)
                    throw new InvalidOperationException("The copy button did not re-enable for the rotated password.");
                if (liveClipboard) CheckPrivateCopy(copyTemporary, "321098765432");
                controller.Receive(new Dictionary<string, object> { { "type", "connecting" }, { "password", true } });
                if (!((TextBlock)window.FindName("SessionText")).Text.Contains("连接密码"))
                    throw new InvalidOperationException("Password authentication was not indicated at the host.");
                mode.SelectedIndex = 0;
                ((Expander)window.FindName("ConnectionSetup")).IsExpanded = true;

                TestHostProcess(window, controller);
                Console.WriteLine("Windows desktop XAML and approval state verified.");
                return 0;
            }
            finally { window.Close(); app.Shutdown(); }
        }

        private static void TestControllerKeys(string output)
        {
            string directory = Path.Combine(output, "keys-" + Guid.NewGuid().ToString("N"));
            var keys = ControllerKeys.Read(directory);
            var both = ModifierKeys.Control | ModifierKeys.Alt;
            if (keys.Bindings()[ControllerKeys.Chord(Key.Left, both)] != "previous-screen" ||
                keys.Bindings()[ControllerKeys.Chord(Key.F, both)] != "fullscreen" ||
                ControllerKeys.Chord(Key.D4, ModifierKeys.Control) != "Ctrl+Digit4" ||
                ControllerKeys.Chord(Key.A, ModifierKeys.None) != "" || ControllerKeys.Chord(Key.Delete, both) != "" ||
                ControllerKeys.Chord(Key.F4, ModifierKeys.Alt) != "" || ControllerKeys.Chord(Key.Tab, both) != "" ||
                ControllerKeys.Chord(Key.L, ModifierKeys.Windows) != "" || ControllerKeys.Chord(Key.F12, ModifierKeys.None) != "F12")
                throw new InvalidOperationException("Invalid functional key name or a reserved shortcut was accepted.");
            if (keys.Assign("audio", "Ctrl+Alt+KeyU") || keys.Assign("audio", "Alt+F4") || keys.Assign("desktop", "KeyQ") ||
                keys.Assign("unknown", "F1") || !keys.Assign("mini", "") || !keys.Assign("audio", "Ctrl+Alt+KeyU") ||
                !keys.Assign("panel", "F7") || keys.Assign("files", "F7"))
                throw new InvalidOperationException("Shortcut conflict, clear or remap failed.");
            keys.Save(directory);
            keys = ControllerKeys.Read(directory);
            if (keys.Label("panel") != "F7" || keys.Label("mini") != "未设置" || keys.Label("audio") != "Ctrl+Alt+U")
                throw new InvalidOperationException("Shortcut persistence failed.");
            File.AppendAllText(Path.Combine(directory,"controller-keys.txt"), "panel=F3\n");
            if (ControllerKeys.Read(directory).Label("mini") != "Ctrl+Alt+U")
                throw new InvalidOperationException("Malformed shortcut configuration was used.");
            Console.WriteLine("Checked local keyboard commands, conflicts and safe defaults.");
        }

        private static void TestNetwork(Window owner, string profile, string output)
        {
            const string endpoint = "https://127.0.0.1";
            string socks = NetworkPreferences.Address("socks5", "::1", "1080");
            if (socks != "socks5://[::1]:1080" || NetworkPreferences.Checked(socks).Port != 1080 ||
                NetworkPreferences.Checked("http://local.test:80").Host != "local.test")
                throw new InvalidOperationException("Network proxy normalization changed.");
            foreach (string text in new[] { "http://user@localhost:80", "http://localhost:0", "socks5://lan/path",
                "https://localhost:443", "http://localhost:9000#fragment" }) {
                try { NetworkPreferences.Checked(text); }
                catch (FormatException) { continue; }
                throw new InvalidOperationException("Unvalidated network path.");
            }
            NetworkPreferences.Save(profile, endpoint, socks);
            if (NetworkPreferences.Load(profile, endpoint) != socks ||
                NetworkPreferences.Load(profile, "https://localhost") != "")
                throw new InvalidOperationException("Network preference crossed services.");
            var open = (Button)owner.FindName("TestNetwork");
            open.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            open.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            var dialog = Application.Current.Windows.OfType<Window>().Single(w => w.Title == "网络与连接检测");
            if (!owner.IsEnabled || dialog.Owner != owner) throw new InvalidOperationException("Network settings blocked approvals.");
            dialog.UpdateLayout();
            Capture((FrameworkElement)dialog.Content, Path.Combine(output, "network.png"),
                (int)Math.Ceiling(((FrameworkElement)dialog.Content).ActualWidth), (int)Math.Ceiling(((FrameworkElement)dialog.Content).ActualHeight));
            dialog.Close();
            NetworkPreferences.Save(profile, endpoint, "");
            if (NetworkPreferences.Load(profile, endpoint) != "") throw new InvalidOperationException("Cannot restore direct path.");
            Console.WriteLine("Network dialog, service-specific proxy and restore-to-direct verified.");
        }

        private static void TestSessionPackage(string scratch)
        {
            var folder = Path.Combine(Path.GetFullPath(scratch), "测试文件夹-" + Guid.NewGuid().ToString("N"));
            var child = Directory.CreateDirectory(Path.Combine(folder, "子目录")).FullName;
            File.WriteAllText(Path.Combine(child, "正文.txt"), "远程文件测试");
            File.WriteAllText(Path.Combine(child, ".private"), "do not send");
            File.WriteAllText(Path.Combine(folder, "隐藏.txt"), "do not send");
            File.SetAttributes(Path.Combine(folder, "隐藏.txt"), FileAttributes.Hidden);
            var token = System.Threading.CancellationToken.None;
            var source = PackageSource.Folder(folder, ControllerFile.Limit, token);
            if (source.Skipped != 2 || source.Count != 1) throw new InvalidOperationException("Unexpected folder preview.");
            string temporary;
            using (var archive = source.Prepare(ControllerFile.Limit, token))
            {
                temporary = archive.PathName;
                using (var file = new ControllerFile("0011223344556677", Path.GetFileName(temporary), 0, false)) {
                    file.Prepare(temporary, ControllerFile.Limit, true);
                    if (file.Size <= 0 || file.Digest.Length != 64) throw new InvalidOperationException("Archive transfer not ready.");
                }
                using (var input = new FileStream(temporary, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete))
                using (var zip = new System.IO.Compression.ZipArchive(input, System.IO.Compression.ZipArchiveMode.Read)) {
                    if (zip.Entries.Count != 2) throw new InvalidOperationException("Hidden or unexpected ZIP entry.");
                    using (var reader = new StreamReader(zip.GetEntry("子目录/正文.txt").Open())) {
                        if (reader.ReadToEnd() != "远程文件测试") throw new InvalidOperationException("ZIP content changed.");
                    }
                }
            }
            if (File.Exists(temporary)) throw new InvalidOperationException("Temporary ZIP survived disposal.");
            File.AppendAllText(Path.Combine(child, "正文.txt"), "changed after approval");
            try {
                using (source.Prepare(ControllerFile.Limit, token)) throw new InvalidOperationException("Changed folder was packed.");
            } catch (IOException) { }
            try {
                PackageSource.Folder(folder, 2, token);
                throw new InvalidOperationException("Ignored negotiated size limit.");
            } catch (IOException) { }
            try {
                PackageSource.Folder(folder, ControllerFile.Limit, new System.Threading.CancellationToken(true));
                throw new InvalidOperationException("Ignored cancellation.");
            } catch (OperationCanceledException) { }
            var image = BitmapSource.Create(2, 1, 96, 96, PixelFormats.Bgra32, null,
                new byte[] { 0, 0, 255, 255, 255, 0, 0, 255 }, 8);
            using (var png = PackageSource.Picture(image).Prepare(ControllerFile.Limit, token))
            {
                temporary = png.PathName;
                using (var input = new FileStream(temporary, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete))
                {
                    var decoded = new PngBitmapDecoder(input, BitmapCreateOptions.None, BitmapCacheOption.OnLoad);
                    if (decoded.Frames.Count != 1 || decoded.Frames[0].PixelWidth != 2) throw new InvalidOperationException("Bad clipboard image.");
                }
            }
            if (File.Exists(temporary)) throw new InvalidOperationException("Temporary PNG survived disposal.");
            Console.WriteLine("Verified immutable folder and PNG offers, metadata limits, cancellation and scratch cleanup.");
        }

        private static void TestWakePacket()
        {
            const string code = "123456789";
            var mac = new byte[] { 2,18,52,86,120,154 };
            var card = WakeAdapter.Format(code, mac);
            var packet = WakeAdapter.Packet(code, card);
            if (card != "RW1-123456789-02123456789A-1028" || packet == null || packet.Length != 102 ||
                packet.Take(6).Any(b => b != 255) || WakeAdapter.Packet("123456788", card) != null ||
                WakeAdapter.Packet(code, card.Substring(0, 30) + "9") != null ||
                WakeAdapter.Format(code, new byte[6]) != null ||
                WakeAdapter.Format(code, new byte[] { 255,255,255,255,255,255 }) != null)
                throw new InvalidOperationException("Unexpected device wake card or payload.");
            for (int i = 0; i < 16; ++i)
                if (!packet.Skip(6 + 6*i).Take(6).SequenceEqual(mac)) throw new InvalidOperationException("Changed wake address.");
            if (WakeAdapter.LocalBroadcast(IPAddress.Parse("192.168.3.17"), IPAddress.Parse("255.255.254.0")).ToString() != "192.168.3.255" ||
                WakeAdapter.LocalBroadcast(IPAddress.Parse("172.24.3.17"), IPAddress.Parse("255.255.255.240")).ToString() != "172.24.3.31" ||
                WakeAdapter.LocalBroadcast(IPAddress.Parse("198.51.100.10"), IPAddress.Parse("255.255.255.0")) != null ||
                WakeAdapter.LocalBroadcast(IPAddress.Parse("192.168.0.10"), IPAddress.Parse("255.254.0.0")) != null ||
                WakeAdapter.LocalBroadcast(IPAddress.Parse("10.0.0.10"), IPAddress.Parse("255.0.255.0")) != null ||
                WakeAdapter.LocalBroadcast(IPAddress.Parse("10.0.0.10"), IPAddress.Parse("255.255.255.254")) != null)
                throw new InvalidOperationException("Unsafe broadcast destination.");
            Console.WriteLine("Local wake packet and private broadcast checks passed without sending packets.");
        }

        private static void TestReleaseFeed(string output, string expectedVersion)
        {
            var updater = new ReleaseUpdates();
            if (!updater.Configured) throw new InvalidOperationException("The test build has no release channel.");
            if (expectedVersion == "reject-tls")
            {
                try { updater.Check(); }
                catch (WebException error)
                {
                    if (error.Status != WebExceptionStatus.TrustFailure &&
                        error.Status != WebExceptionStatus.SecureChannelFailure) throw;
                    Console.WriteLine("Windows rejected the HTTPS test certificate.");
                    return;
                }
                throw new InvalidOperationException("Windows accepted an unexpected HTTPS certificate.");
            }
            if (expectedVersion == "reject-manifest")
            {
                try { updater.Check(); }
                catch (CryptographicException)
                {
                    Console.WriteLine("Windows rejected the modified manifest signature.");
                    return;
                }
                throw new InvalidOperationException("Windows accepted a modified release manifest.");
            }
            var release = updater.Check();
            if (release.Version <= updater.InstalledVersion ||
                (expectedVersion != "reject-package" && release.Version.ToString(3) != expectedVersion) ||
                string.IsNullOrWhiteSpace(release.Notes))
                throw new InvalidOperationException("Windows did not obtain the expected newer release.");
            if (expectedVersion == "reject-package")
            {
                try { updater.Download(release, output); }
                catch (InvalidDataException)
                {
                    Console.WriteLine("Windows rejected the corrupted update package.");
                    return;
                }
                throw new InvalidOperationException("Windows accepted a corrupted update package.");
            }
            string path = updater.Download(release, output);
            if (!File.Exists(path)) throw new InvalidOperationException("The verified MSI was not staged.");
            File.Delete(path);
            Console.WriteLine("Windows validated the manifest, MSI digest, product family and version.");
            TestReleaseDialog(updater.InstalledVersion.ToString(3), expectedVersion, release.Notes);
        }

        private static void TestReleaseDialog(string current, string latest, string signedNotes)
        {
            var application = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
            var window = DesktopHost.LoadWindow();
            var controller = new DesktopHost(window, false);
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(100) };
            bool requested = false, verified = false;
            var deadline = DateTime.UtcNow.AddSeconds(18);
            timer.Tick += delegate {
                foreach (Window candidate in application.Windows)
                {
                    if (candidate.Title != "版本与更新") continue;
                    var panel = (StackPanel)candidate.Content;
                    var versions = (TextBlock)panel.Children[0];
                    var actions = (StackPanel)panel.Children[3];
                    if (!requested)
                    {
                        requested = true;
                        ((Button)actions.Children[0]).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                    }
                    verified = versions.Text.Contains("当前版本  " + current) && versions.Text.Contains("最新版本  " + latest) &&
                        ((TextBlock)((ScrollViewer)panel.Children[2]).Content).Text == signedNotes &&
                        ((Button)actions.Children[1]).Visibility == Visibility.Visible;
                    if (verified || DateTime.UtcNow >= deadline) candidate.Close();
                    break;
                }
            };
            try
            {
                window.Show();
                timer.Start();
                ((Button)window.FindName("OpenUpdates")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            }
            finally
            {
                timer.Stop();
                controller.Exit();
                application.Shutdown();
            }
            if (!verified) throw new InvalidOperationException("Windows did not display the running version and signed update.");
            Console.WriteLine("Windows displayed both versions and the verified update action.");
        }

        private static void TestVersionAppearance(string output)
        {
            var application = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
            var window = DesktopHost.LoadWindow();
            var controller = new DesktopHost(window, false);
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(100) };
            string current = ReleaseUpdates.CurrentVersion.ToString(3);
            bool readable = false;
            timer.Tick += delegate {
                foreach (Window candidate in application.Windows)
                {
                    if (candidate.Title != "版本与更新") continue;
                    var panel = (StackPanel)candidate.Content;
                    var versions = (TextBlock)panel.Children[0];
                    var surface = candidate.Background as SolidColorBrush;
                    var ink = versions.Foreground as SolidColorBrush;
                    var bitmap = new RenderTargetBitmap((int)Math.Ceiling(panel.ActualWidth + panel.Margin.Left + panel.Margin.Right),
                        (int)Math.Ceiling(panel.ActualHeight + panel.Margin.Top + panel.Margin.Bottom), 96, 96, PixelFormats.Pbgra32);
                    bitmap.Render(candidate);
                    var pixel = new byte[4];
                    bitmap.CopyPixels(new Int32Rect(12, 12, 1, 1), pixel, 4, 0);
                    readable = surface != null && surface.Color.A == 255 && pixel[3] == 255 &&
                        pixel[2] > 200 && pixel[1] > 200 && pixel[0] > 200 &&
                        ink != null && ink.Color.R < 75 && ink.Color.G < 75 && ink.Color.B < 75 &&
                        versions.Text.Contains("当前版本  " + current);
                    var png = new PngBitmapEncoder();
                    png.Frames.Add(BitmapFrame.Create(bitmap));
                    using (var file = File.Create(Path.Combine(output, "version-dialog.png"))) png.Save(file);
                    candidate.Close();
                    break;
                }
            };
            try
            {
                Directory.CreateDirectory(output);
                window.Show();
                window.Background = Brushes.Transparent;
                timer.Start();
                ((Button)window.FindName("OpenUpdates")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if (!readable) throw new InvalidOperationException("The acrylic owner's update dialog must render opaque, light and readable.");
                var footer = (TextBlock)window.FindName("HomeVersion");
                if (footer == null || footer.Text != "v" + current || !footer.IsVisible)
                    throw new InvalidOperationException("The Windows home footer must display the running version on the right.");
                var home = (FrameworkElement)window.Content;
                var corner = footer.TranslatePoint(new Point(footer.ActualWidth, footer.ActualHeight), home);
                if (corner.X < home.ActualWidth * 0.85 || corner.Y < home.ActualHeight * 0.85)
                    throw new InvalidOperationException("The Windows home version is not in the lower-right corner.");
                Capture(home, Path.Combine(output, "version-home.png"), (int)home.ActualWidth, (int)home.ActualHeight);
            }
            finally
            {
                timer.Stop();
                controller.Exit();
                application.Shutdown();
            }
            Console.WriteLine("Windows rendered a readable update dialog and the current version on the home footer.");
        }

        private static void TestControllerProfileReuse(string output)
        {
            var profile = Path.Combine(output, "controller-folders-" + Guid.NewGuid().ToString("N"));
            var primary = Path.Combine(profile, "controller-web");
            var alternate = primary + "-2";
            if (ControllerWindow.BrowserDirectory(profile) != primary)
                throw new InvalidOperationException("Unexpected initial browser folder.");
            Directory.CreateDirectory(primary);
            Directory.SetLastWriteTimeUtc(primary, DateTime.UtcNow.AddSeconds(-2));
            if (ControllerWindow.BrowserDirectory(profile) != alternate)
                throw new InvalidOperationException("Immediate reopen used a shutting-down browser folder.");
            Directory.CreateDirectory(alternate);
            if (ControllerWindow.BrowserDirectory(profile) != primary)
                throw new InvalidOperationException("Quick reopens must reuse the older of two folders.");
            Directory.SetLastWriteTimeUtc(alternate, DateTime.UtcNow.AddMinutes(-2));
            Directory.SetLastWriteTimeUtc(primary, DateTime.UtcNow.AddMinutes(-1));
            if (ControllerWindow.BrowserDirectory(profile) != primary)
                throw new InvalidOperationException("A normal open should reuse the primary browser folder.");
            Directory.Delete(alternate);
            Directory.Delete(primary);
            Directory.Delete(profile);
        }

        private static void TestLocalDeviceCard(string output)
        {
            foreach (var setting in new[] { null, "{\"Mode\":0}", "{\"Mode\":0,\"Control\":false}" })
            {
                string profile = Path.Combine(output, "device-card-" + Guid.NewGuid().ToString("N"));
                if (setting != null)
                {
                    Directory.CreateDirectory(profile);
                    File.WriteAllBytes(Path.Combine(profile, "host-settings.dpapi"), ProtectedData.Protect(
                        Encoding.UTF8.GetBytes(setting), null, DataProtectionScope.CurrentUser));
                }
                var view = DesktopHost.LoadWindow();
                var controller = new DesktopHost(view, true, profile, false);
                try
                {
                    controller.Receive(new Dictionary<string, object> { { "type", "online" } });
                    var button = (Button)view.FindName("EditControlAccess");
                    var access = (TextBlock)view.FindName("ControlAccessState");
                    bool enabled = setting == null || !setting.Contains("false");
                    if (!button.IsEnabled || access.Text != (enabled ? "已开启" : "仅观看"))
                        throw new InvalidOperationException("The local-device card did not apply the saved or default control setting.");

                    var scroll = view.FindName("LocalDeviceScroll") as ScrollViewer;
                    if (scroll == null) throw new InvalidOperationException("The local-device card has no scroll viewport.");
                    var content = (FrameworkElement)view.Content;
                    content.Measure(new Size(640, 400));
                    content.Arrange(new Rect(0, 0, 640, 400));
                    content.UpdateLayout();
                    if (scroll.ScrollableHeight <= 0) throw new InvalidOperationException("The compact window did not expose card overflow.");
                    var bar = (System.Windows.Controls.Primitives.ScrollBar)scroll.Template.FindName("PART_VerticalScrollBar", scroll);
                    var indicator = (Border)bar.Track.Thumb.Template.FindName("Indicator", bar.Track.Thumb);
                    if (indicator == null || indicator.Width != 3 || bar.ActualWidth < 10)
                        throw new InvalidOperationException("The scroll indicator should be slim within a wider drag target.");
                    if (setting == null)
                        Capture(content, Path.Combine(output, "home-compact.png"), 640, 400);
                    scroll.RaiseEvent(new MouseWheelEventArgs(Mouse.PrimaryDevice, 0, -120) { RoutedEvent = Mouse.MouseWheelEvent });
                    content.UpdateLayout();
                    if (scroll.VerticalOffset <= 0) throw new InvalidOperationException("The local-device card did not scroll with the mouse wheel.");
                    scroll.ScrollToBottom();
                    content.UpdateLayout();
                    var lowerEdge = button.TranslatePoint(new Point(0, button.ActualHeight), scroll);
                    if (lowerEdge.Y > scroll.ViewportHeight + 1)
                        throw new InvalidOperationException("Scrolling could not reveal the entire keyboard and mouse control button.");
                    if (setting == null) {
                        ((TextBox)view.FindName("SignalAddress")).Text = "https://127.0.0.1";
                        view.Show();
                        TestNetwork(view,profile,output);
                        var launch = (Button)view.FindName("ConnectWindows");
                        launch.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        launch.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        var form = Application.Current.Windows.OfType<ControllerWindow>().Single();
                        var openWall = (Button)view.FindName("OpenWall");
                        openWall.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                        var wall = Application.Current.Windows.OfType<ViewingWall>().Single();
                        view.Hide();
                        if (form.Owner != null || !form.IsVisible || !wall.IsVisible || wall.Count != 0)
                            throw new InvalidOperationException("The tray must not hide independent windows or add unapproved sessions.");
                        controller.Exit();
                        if (form.IsVisible || wall.IsVisible || Application.Current.Windows.OfType<ViewingWall>().Any())
                            throw new InvalidOperationException("Application exit kept an independent controller or wall open.");
                    }
                }
                finally { if (setting != null || view.IsLoaded) controller.Exit(); }
            }
            Console.WriteLine("Local-device scrolling, default control and explicit view-only preference verified.");
        }

        private static void TestDeviceAliases(string output)
        {
            string profile = Path.Combine(output, "device-alias-" + Guid.NewGuid().ToString("N"));
            var dashboard = new Dictionary<string, object> {
                { "type", "online" }, { "temporary", "928374650123" }, { "dashboard", new Dictionary<string, object> {
                    { "code", "123456789" }, { "devices", new[] {
                        new Dictionary<string, object> { { "code", "879123456" }, { "name", "原始设备" }, { "online", true } },
                        new Dictionary<string, object> { { "code", "579123456" }, { "name", "其他设备" }, { "online", false } }
                    } }
                } }
            };
            var original = DesktopHost.LoadWindow();
            var host = new DesktopHost(original, true, profile);
            try
            {
                ((TextBox)original.FindName("SignalAddress")).Text = "https://127.0.0.1";
                ((TextBlock)original.FindName("LocalDeviceName")).Text = "工作电脑";
                host.Receive(dashboard);
                if (!host.SaveDeviceAlias("879123456", "测试别名") || host.SaveDeviceAlias("579123456", "多行\n名称"))
                    throw new InvalidOperationException("The device alias cannot be saved or accepted invalid input.");
                CheckDeviceAliasRow(original, "测试别名");
                host.Receive(dashboard);
                CheckDeviceAliasRow(original, "测试别名");
                var content = (FrameworkElement)original.Content;
                Capture(content, Path.Combine(output, "home-assist.png"), 980, 720);
                ((Button)original.FindName("AllDevices")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                Capture(content, Path.Combine(output, "home-devices.png"));
                if (((ScrollViewer)original.FindName("SavedDevices")).Visibility != Visibility.Visible)
                    throw new InvalidOperationException("All devices did not open.");
                ((Button)((StackPanel)original.FindName("NavDevices")).Children[0]).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                ((Button)original.FindName("PeerFavorite")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                Capture(content, Path.Combine(output, "home-detail.png"), 980, 720);
                if (((TextBlock)original.FindName("PeerID")).Text != "879 123 456" ||
                    !File.Exists(Path.Combine(profile, "controller-favorites.dpapi")) || File.Exists(Path.Combine(profile, "controller-devices.dpapi")))
                    throw new InvalidOperationException("A favorite changed connection history.");
            }
            finally { host.Exit(); }

            var reopened = DesktopHost.LoadWindow();
            var restarted = new DesktopHost(reopened, true, profile);
            try
            {
                ((TextBox)reopened.FindName("SignalAddress")).Text = "https://127.0.0.1";
                restarted.Receive(dashboard);
                CheckDeviceAliasRow(reopened, "测试别名");
                ((Button)reopened.FindName("FavoriteDevices")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if (((StackPanel)reopened.FindName("DeviceRows")).Children.Count != 1)
                    throw new InvalidOperationException("A favorite did not persist across restarts.");
                Capture((FrameworkElement)reopened.Content, Path.Combine(output, "home-favorites.png"), 980, 720);
                ((Button)reopened.FindName("AllDevices")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if (!restarted.SaveDeviceAlias("879123456", "")) throw new InvalidOperationException("Could not restore the server-provided device name.");
                CheckDeviceAliasRow(reopened, "原始设备");
            }
            finally { restarted.Exit(); }
            Console.WriteLine("Device aliases persist across dashboard refresh and restart and can be restored.");
        }

        private static void CheckDeviceAliasRow(Window view, string expected)
        {
            var rows = (StackPanel)view.FindName("DeviceRows");
            var first = (DockPanel)((Border)rows.Children[0]).Child;
            var content = (StackPanel)first.Children[first.Children.Count - 1];
            var second = (DockPanel)((Border)rows.Children[1]).Child;
            var other = (StackPanel)second.Children[second.Children.Count - 1];
            if (((Button)first.Children[0]).Content.ToString() != "重命名" ||
                ((TextBlock)content.Children[0]).Text != expected ||
                !((TextBlock)content.Children[1]).Text.StartsWith("879123456", StringComparison.Ordinal) ||
                ((TextBlock)other.Children[0]).Text != "其他设备")
                throw new InvalidOperationException("A device rename changed another row or its device ID.");
        }

        private static void TestPrivacyPreferences(string output)
        {
            string profile = Path.Combine(output, "privacy-" + Guid.NewGuid().ToString("N"));
            var options = PrivacyPreferences.Read(profile);
            if (options.Background != null || options.LockAfter)
                throw new InvalidOperationException("Lock and background must be opt-in.");
            options.Background = PrivacyPreferences.Thumbnail(Path.Combine(output, "home-assist.png"));
            options.LockAfter = true;
            options.Save(profile);
            var restored = PrivacyPreferences.Read(profile);
            if (!restored.LockAfter || restored.Background == null || restored.Background.PixelWidth != 980 ||
                restored.Background.PixelHeight != 720 || !restored.Background.IsFrozen)
                throw new InvalidOperationException("Did not restore the protected thumbnail and local preference.");
            var host = new DesktopHost(DesktopHost.LoadWindow(), true, profile, false);
            int locks = 0;
            host.RequestLocalLock = delegate { locks++; return true; };
            try
            {
                host.Receive(new Dictionary<string, object> { { "type", "sharing" }, { "control", false } });
                host.Receive(new Dictionary<string, object> { { "type", "online" } });
                host.Receive(new Dictionary<string, object> { { "type", "sharing" }, { "control", true } });
                host.Receive(new Dictionary<string, object> { { "type", "recovering" } });
                host.Receive(new Dictionary<string, object> { { "type", "recovered" } });
                if (locks != 0) throw new InvalidOperationException("Viewing or network recovery locked the host.");
                host.Receive(new Dictionary<string, object> { { "type", "online" } });
                host.Receive(new Dictionary<string, object> { { "type", "online" } });
                if (locks != 1) throw new InvalidOperationException("Control termination must request one lock.");
            }
            finally { host.Exit(); }
            new PrivacyPreferences().Save(profile);
            restored = PrivacyPreferences.Read(profile);
            if (restored.Background != null || restored.LockAfter)
                throw new InvalidOperationException("Reset did not remove the local preference.");
            Console.WriteLine("Protected privacy thumbnail and post-control lock with an inert lock target verified.");
        }

        private static void TestDiagnostics(string output)
        {
            string profile = Path.Combine(output, "diagnostics-" + Guid.NewGuid().ToString("N"));
            var window = DesktopHost.LoadWindow();
            var host = new DesktopHost(window, true, profile);
            try
            {
                host.Receive(new Dictionary<string, object> {
                    { "type", "request" }, { "text", "private-fixture-client" }, { "code", "cafe1234" }
                });
                host.Receive(new Dictionary<string, object> { { "type", "connecting" } });
                host.Receive(new Dictionary<string, object> {
                    { "type", "video-prepared" }, { "text", "ready" }, { "prepareMs", 3874 }
                });
                host.Receive(new Dictionary<string, object> {
                    { "type", "video-prepared" }, { "text", "private-fixture-client" }, { "prepareMs", 777 }
                });
                host.Receive(new Dictionary<string, object> {
                    { "type", "video-prepared" }, { "text", "fallback" }, { "prepareMs", 60001 }
                });
                host.Receive(new Dictionary<string, object> { { "type", "sharing" }, { "control", true } });
                host.Receive(new Dictionary<string, object> { { "type", "recovering" } });
                host.Receive(new Dictionary<string, object> { { "type", "recovered" } });
                host.Receive(new Dictionary<string, object> {
                    { "type", "error" }, { "text", "fixture-error https://192.0.2.10/secret" }
                });
                string active = host.DiagnosticReport();
                if (!active.Contains("已授权  桌面和键鼠控制") || !active.Contains("网络已恢复") ||
                    !active.Contains("图形设备已就绪，准备耗时 3874 毫秒") || active.Contains("60001") || active.Contains("777 毫秒") ||
                    active.Contains("cafe1234") || active.Contains("private-fixture-client") || active.Contains("192.0.2.10"))
                    throw new InvalidOperationException("The host diagnostics omitted events or leaked request details.");
                if (File.Exists(Path.Combine(profile, "last-session.txt")))
                    throw new InvalidOperationException("An active session must not overwrite the most recent completed report.");
                host.Receive(new Dictionary<string, object> { { "type", "online" } });
                window.Show();
                string visibleReport = null;
                window.Dispatcher.BeginInvoke(DispatcherPriority.Background, new Action(() => {
                    foreach (Window child in Application.Current.Windows)
                    {
                        if (child.Owner != window || child.Title != "上次连接诊断") continue;
                        visibleReport = ((TextBox)((DockPanel)child.Content).Children[1]).Text;
                        child.Close();
                        break;
                    }
                }));
                ((Button)window.FindName("OpenDiagnostic")).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if (visibleReport == null || !visibleReport.Contains("会话结束，重新等待连接"))
                    throw new InvalidOperationException("The Windows settings did not display the latest report.");
            }
            finally { host.Exit(); }

            var nextWindow = DesktopHost.LoadWindow();
            var restarted = new DesktopHost(nextWindow, true, profile);
            try
            {
                string latest = restarted.DiagnosticReport();
                if (latest == null || !latest.Contains("本机确认连接") || !latest.Contains("网络已恢复") ||
                    !restarted.ClearDiagnosticReport() || restarted.DiagnosticReport() != null)
                    throw new InvalidOperationException("The Windows report did not persist and clear correctly.");
                Console.WriteLine("Windows displayed, retained and cleared a sanitized session diagnostic report.");
            }
            finally { restarted.Exit(); }
        }

        private static void TestEditableControl()
        {
            using (var editable = new Forms.TextBox { Multiline = true })
            using (var readOnly = new Forms.TextBox { Multiline = true, ReadOnly = true })
            using (var button = new Forms.Button())
            {
                if (!DesktopHost.IsEditableControl(Automation.AutomationElement.FromHandle(editable.Handle)) ||
                    DesktopHost.IsEditableControl(Automation.AutomationElement.FromHandle(readOnly.Handle)) ||
                    DesktopHost.IsEditableControl(Automation.AutomationElement.FromHandle(button.Handle)))
                    throw new InvalidOperationException("UI Automation did not classify editable, read-only and non-text controls correctly.");
            }
            Console.WriteLine("Windows UI Automation classified editable, read-only and button controls correctly.");
        }

        private static void TestClipboardSync(Window window, DesktopHost controller)
        {
            var prior = RetryClipboard(() => Clipboard.GetDataObject());
            var local = "Remote-test-out-" + Guid.NewGuid().ToString("N");
            var remote = "Remote-test-in-" + Guid.NewGuid().ToString("N");
            var option = (CheckBox)window.FindName("SyncClipboard");
            var commands = typeof(DesktopHost).GetField("commands", BindingFlags.Instance | BindingFlags.NonPublic);
            using (var log = new MemoryStream())
            using (var feed = new StreamWriter(log, new UTF8Encoding(false)) { AutoFlush = true })
            {
                commands.SetValue(controller, feed);
                try
                {
                    if (option.IsChecked != true)
                        throw new InvalidOperationException("Clipboard synchronization is not enabled by default.");
                    const string epoch = "abcdef0123456789";
                    var ready = new Dictionary<string, object> { { "type", "clipboard-ready" }, { "code", epoch } };
                    controller.Receive(ready);
                    controller.Receive(ready);
                    string preference = "clipboard-sync " + epoch + "/1";
                    if (Encoding.UTF8.GetString(log.ToArray()).Trim() != preference)
                        throw new InvalidOperationException("A new clipboard epoch did not advertise automatic synchronization once.");
                    controller.Receive(new Dictionary<string, object> { { "type", "clipboard-sync" },
                        { "code", epoch }, { "clipboard", true } });
                    SetTestClipboardText(local);
                    RunDispatcherFor(700);
                    string wanted = preference + Environment.NewLine + "clipboard-send " + epoch + " " +
                        Convert.ToBase64String(Encoding.UTF8.GetBytes(local));
                    if (Encoding.UTF8.GetString(log.ToArray()).Trim() != wanted)
                        throw new InvalidOperationException("Copying Windows text did not issue the approved clipboard command.");
                    controller.Receive(new Dictionary<string, object> { { "type", "clipboard-text" }, { "text", remote } });
                    RunDispatcherFor(700);
                    if (ReadClipboardText() != remote) throw new InvalidOperationException("Incoming text was not copied to Windows.");
                    if (Encoding.UTF8.GetString(log.ToArray()).Trim() != wanted)
                        throw new InvalidOperationException("The incoming clipboard text echoed back to the controller.");
                    controller.Receive(new Dictionary<string, object> { { "type", "clipboard-sync" },
                        { "code", epoch }, { "clipboard", false } });
                    SetTestClipboardText(local);
                    RunDispatcherFor(700);
                    if (Encoding.UTF8.GetString(log.ToArray()).Trim() != wanted)
                        throw new InvalidOperationException("Clipboard monitoring stayed active after the peer disabled synchronization.");
                    Console.WriteLine("Windows clipboard automatically sent and received synthetic text without echo.");
                }
                finally
                {
                    option.IsChecked = false;
                    commands.SetValue(controller, null);
                    string last = ReadClipboardText();
                    if (last == local || last == remote)
                    {
                        RetryClipboard(() => {
                            if (prior == null) Clipboard.Clear();
                            else Clipboard.SetDataObject(prior, true);
                            return true;
                        });
                    }
                }
            }
        }

        private static string ReadClipboardText()
        {
            return RetryClipboard(() => Clipboard.GetText());
        }

        private static void CheckPrivateCopy(Button button, string expected)
        {
            var prior = RetryClipboard(() => Clipboard.GetDataObject());
            try
            {
                button.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                var copied = RetryClipboard(() => Clipboard.GetDataObject());
                if (copied == null || !copied.GetDataPresent("ExcludeClipboardContentFromMonitorProcessing", false) ||
                    copied.GetData(DataFormats.UnicodeText) as string != expected)
                    throw new InvalidOperationException("The button did not copy the current value to the private clipboard.");
            }
            finally
            {
                if (ReadClipboardText() == expected)
                    RetryClipboard(() => {
                        if (prior == null) Clipboard.Clear();
                        else Clipboard.SetDataObject(prior, true);
                        return true;
                    });
            }
        }

        private static void SetTestClipboardText(string value)
        {
            RetryClipboard(() => { Clipboard.SetDataObject(new DataObject(DataFormats.UnicodeText, value), false); return true; });
        }

        private static T RetryClipboard<T>(Func<T> operation)
        {
            for (int attempt = 0; attempt < 8; attempt++)
            {
                try { return operation(); }
                catch (System.Runtime.InteropServices.ExternalException) { RunDispatcherFor(100); }
            }
            throw new InvalidOperationException("The Windows clipboard remained occupied during the isolated test.");
        }

        private static void RunDispatcherFor(int milliseconds)
        {
            var frame = new DispatcherFrame();
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(milliseconds) };
            timer.Tick += delegate { timer.Stop(); frame.Continue = false; };
            timer.Start();
            Dispatcher.PushFrame(frame);
        }

        private static string Digest(string text)
        {
            using (var sha = SHA256.Create())
                return BitConverter.ToString(sha.ComputeHash(Encoding.UTF8.GetBytes(text))).Replace("-", "").ToLowerInvariant();
        }

        private static void WriteProtected(string path, object value)
        {
            string json = new System.Web.Script.Serialization.JavaScriptSerializer().Serialize(value);
            File.WriteAllBytes(path, ProtectedData.Protect(Encoding.UTF8.GetBytes(json), null, DataProtectionScope.CurrentUser));
        }

        private static void TestPreviousProfile(string output)
        {
            string parent = Path.Combine(Path.GetFullPath(output), "upgrade-" + Guid.NewGuid().ToString("N"));
            string previous = Path.Combine(parent, "Romate");
            string current = Path.Combine(parent, "Remote");
            string file = "signal-" + new string('A', 64) + ".pem";
            string identity = Directory.CreateDirectory(Path.Combine(previous, "identity")).FullName;
            string record = Path.Combine(identity, "test.dpapi");
            WriteProtected(record, "fixture credential");
            byte[] original = File.ReadAllBytes(record);
            var saved = new DesktopHost.HostProfile { Certificate = Path.Combine(previous, file), DeviceDirectory = identity };
            WindowsUpdateInstall.MigrateProfile(previous, current);
            WindowsUpdateInstall.MigrateProfile(previous, current);
            WindowsUpdateInstall.RelocateDefaults(saved, previous, current);
            if (Directory.Exists(previous) || saved.Certificate != Path.Combine(current, file) ||
                saved.DeviceDirectory != Path.Combine(current, "identity") ||
                !original.SequenceEqual(File.ReadAllBytes(Path.Combine(saved.DeviceDirectory, "test.dpapi"))))
                throw new InvalidOperationException("Previous identity or certificate path was lost.");
            saved.Certificate = Path.Combine(parent, file);
            saved.DeviceDirectory = Path.Combine(parent, "custom");
            WindowsUpdateInstall.RelocateDefaults(saved, previous, current);
            if (saved.Certificate != Path.Combine(parent, file) || saved.DeviceDirectory != Path.Combine(parent, "custom"))
                throw new InvalidOperationException("A custom profile path was overwritten.");
            Directory.CreateDirectory(identity);
            File.WriteAllText(record, "other identity");
            bool blocked = false;
            try { WindowsUpdateInstall.MigrateProfile(previous, current); }
            catch (IOException) { blocked = true; }
            if (!blocked || File.ReadAllText(record) != "other identity" ||
                !original.SequenceEqual(File.ReadAllBytes(Path.Combine(current, "identity", "test.dpapi"))))
                throw new InvalidOperationException("Conflicting profiles were merged.");
            if (DesktopHost.PartnerCode("romate://connect/123456789") != "123456789" ||
                DesktopHost.PartnerCode("remote://connect/123456789") != "123456789" ||
                DesktopHost.PartnerCode("remote://connect/123456789?extra") != null)
                throw new InvalidOperationException("Invitation validation failed across the upgrade.");
        }

        private static void TestSignalMigration(string output)
        {
            var assembly = typeof(DesktopHost).Assembly;
            string oldOrigin, fileHash, next;
            using (var reader = new StreamReader(assembly.GetManifestResourceStream("Remote.SignalMigration")))
            {
                oldOrigin = reader.ReadLine();
                fileHash = reader.ReadLine();
            }
            using (var reader = new StreamReader(assembly.GetManifestResourceStream("Remote.SignalOrigin")))
                next = reader.ReadToEnd().Trim();
            const string code = "789123456";
            foreach (var scenario in new[] { "upgrade", "custom", "other-certificate", "existing", "tampered" })
            {
                string directory = Path.Combine(output, scenario + "-" + Guid.NewGuid().ToString("N"));
                string identity = Directory.CreateDirectory(Path.Combine(directory, "identity")).FullName;
                string source = scenario == "custom" ? "https://test.invalid:8443" : oldOrigin;
                string cert = Path.Combine(directory, scenario == "other-certificate" ? "custom.pem" : "signal-" + fileHash + ".pem");
                if (scenario == "tampered") File.WriteAllText(cert, "unexpected");
                string profile = Path.Combine(directory, "host-settings.dpapi");
                WriteProtected(profile, new DesktopHost.HostProfile { Mode = 2, Signal = source, Certificate = cert,
                    Control = false, Clipboard = false, PasswordAccess = true, Port = "9450" });
                byte[] original = File.ReadAllBytes(profile);
                string previous = Path.Combine(identity, "registration-" + Digest(oldOrigin) + ".dpapi");
                string target = Path.Combine(identity, "registration-" + Digest(next) + ".dpapi");
                WriteProtected(previous, "previous");
                if (scenario == "existing") WriteProtected(target, "existing");
                byte[] expected = File.ReadAllBytes(File.Exists(target) ? target : previous);
                WriteProtected(Path.Combine(directory, "controller-devices.dpapi"), new[] { oldOrigin + "\n" + code });
                string access = Path.Combine(directory, "controller-access-" + Digest(oldOrigin + "\n" + code) + ".dpapi");
                string copied = Path.Combine(directory, "controller-access-" + Digest(next + "\n" + code) + ".dpapi");
                WriteProtected(access, "protected test record");
                var view = DesktopHost.LoadWindow();
                var controller = new DesktopHost(view, true, directory, false);
                try
                {
                    bool migrate = scenario == "upgrade" || scenario == "existing";
                    if (((TextBox)view.FindName("SignalAddress")).Text != (migrate ? next : source) ||
                        (((TextBox)view.FindName("CertificatePath")).Text == cert) == migrate ||
                        ((CheckBox)view.FindName("EnableControl")).IsChecked != false ||
                        ((CheckBox)view.FindName("EnableClipboard")).IsChecked != false ||
                        ((CheckBox)view.FindName("PasswordAccess")).IsChecked != true ||
                        File.Exists(target) != migrate || File.Exists(copied) != migrate ||
                        !File.Exists(previous) || !System.Linq.Enumerable.SequenceEqual(original, File.ReadAllBytes(profile)) ||
                        (migrate && (!System.Linq.Enumerable.SequenceEqual(expected, File.ReadAllBytes(target)) ||
                         !System.Linq.Enumerable.SequenceEqual(File.ReadAllBytes(access), File.ReadAllBytes(copied)))))
                        throw new InvalidOperationException("Signal migration failed for " + scenario);
                }
                finally { controller.Exit(); }
            }
            Console.WriteLine("Windows migrated protected trial identities and retained custom settings and existing records.");
        }

        private static void TestTrialSetup(string outputDirectory)
        {
            var profileDirectory = Path.Combine(outputDirectory, "legacy-" + Guid.NewGuid().ToString("N"));
            Directory.CreateDirectory(profileDirectory);
            var profile = Path.Combine(profileDirectory, "host-settings.dpapi");
            var legacy = ProtectedData.Protect(Encoding.UTF8.GetBytes(
                "{\"Mode\":0,\"Port\":\"9450\",\"Signal\":\"\",\"Certificate\":\"\",\"Registration\":\"\"}"),
                null, DataProtectionScope.CurrentUser);
            File.WriteAllBytes(profile, legacy);
            var view = DesktopHost.LoadWindow();
            DesktopHost controller = null;
            try
            {
                controller = new DesktopHost(view, true, profileDirectory);
                var signal = ((TextBox)view.FindName("SignalAddress")).Text;
                var certificate = ((TextBox)view.FindName("CertificatePath")).Text;
                if (!signal.StartsWith("https://", StringComparison.Ordinal) || !File.Exists(certificate) ||
                    ((ComboBox)view.FindName("ConnectionMode")).SelectedIndex != 2 ||
                    ((TextBox)view.FindName("LanPort")).Text != "9450" ||
                    Convert.ToBase64String(File.ReadAllBytes(profile)) != Convert.ToBase64String(legacy))
                    throw new InvalidOperationException("An older LAN profile hid the trial service settings or was overwritten before registration.");
                if (((TextBlock)view.FindName("SetupRequired")).Visibility != Visibility.Collapsed ||
                    ((Border)view.FindName("SetupPanel")).Visibility != Visibility.Collapsed ||
                    ((Expander)view.FindName("ConnectionSetup")).IsExpanded)
                    throw new InvalidOperationException("Device registration exposed manual enrollment or transport settings.");
            }
            finally { if (controller != null) controller.Exit(); }
        }

        private static void TestAutoOnline(string profile, string signal, string certificate)
        {
            var token = Environment.GetEnvironmentVariable("REMOTE_DEVICE_TOKEN");
            string previousId = null;
            for (var attempt = 0; attempt < 2; attempt++)
            {
                var view = DesktopHost.LoadWindow();
                view.ShowActivated = false;
                view.ShowInTaskbar = false;
                view.WindowStartupLocation = WindowStartupLocation.Manual;
                view.Left = -10000;
                if (attempt == 0)
                {
                    ((TextBox)view.FindName("SignalAddress")).Text = signal;
                    ((TextBox)view.FindName("CertificatePath")).Text = certificate;
                    ((PasswordBox)view.FindName("DeviceToken")).Password = token ?? "";
                    Environment.SetEnvironmentVariable("REMOTE_DEVICE_TOKEN", null);
                }
                var controller = new DesktopHost(view, true, profile);
                bool closed = false;
                view.Closed += delegate { closed = true; };
                try
                {
                    view.Show();
                    WaitForState(view, "在线");
                    if (((TextBlock)view.FindName("DeviceId")).Text.Replace(" ", "").Length != 9 ||
                        ((TextBlock)view.FindName("TemporaryPassword")).Text != "•••• •••• ••••" ||
                        ((Button)view.FindName("StartShare")).Visibility != Visibility.Collapsed ||
                        ((Border)view.FindName("SetupPanel")).Visibility != Visibility.Collapsed)
                        throw new InvalidOperationException("The registered Windows home did not automatically open online.");
                    var deviceId = ((TextBlock)view.FindName("DeviceId")).Text;
                    if (previousId != null && previousId != deviceId)
                        throw new InvalidOperationException("Reopening Remote changed the registered device ID.");
                    previousId = deviceId;
                    view.Close();
                    if (closed || view.IsVisible || ((TextBlock)view.FindName("StateLabel")).Text != "在线")
                        throw new InvalidOperationException("Closing the window interrupted the background host.");
                    controller.Activate();
                    if (!view.IsVisible) throw new InvalidOperationException("The hidden window did not reopen.");
                }
                finally
                {
                    controller.Exit();
                    var end = DateTime.UtcNow.AddSeconds(10);
                    while (!closed && DateTime.UtcNow < end)
                        view.Dispatcher.Invoke(new Action(delegate { System.Threading.Thread.Sleep(20); }), DispatcherPriority.ApplicationIdle);
                    if (!closed) throw new InvalidOperationException("Explicit exit did not close the automatic host.");
                }
            }
            Console.WriteLine("The Windows host retained its ID across restarts and stayed online when closed to the tray.");
        }

        private static void TestHostProcess(Window window, DesktopHost controller)
        {
            var probe = new TcpListener(IPAddress.Loopback, 0);
            probe.Start();
            int port = ((IPEndPoint)probe.LocalEndpoint).Port;
            probe.Stop();
            controller.ShowRunning(false);
            var address = (ComboBox)window.FindName("LanAddress");
            address.ItemsSource = new[] { "127.0.0.1" };
            address.SelectedIndex = 0;
            ((TextBox)window.FindName("LanPort")).Text = port.ToString();
            var start = (Button)window.FindName("StartShare");
            var stop = (Button)window.FindName("StopShare");
            window.Dispatcher.BeginInvoke(new Action(delegate {
                // An unattended runner need not have a usable adapter or an editable selection yet.
                address.Text = "127.0.0.1";
                start.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            }));
            try
            {
                WaitForState(window, "等待连接");
                if (!((TextBlock)window.FindName("InviteText")).Text.StartsWith("remote1 127.0.0.1:" + port + " ", StringComparison.Ordinal))
                    throw new InvalidOperationException("The desktop app did not display the host's real invitation.");
            }
            finally { stop.RaiseEvent(new RoutedEventArgs(Button.ClickEvent)); }
            WaitForState(window, "未共享");
            Console.WriteLine("Windows desktop app started and stopped the real host on loopback.");
        }

        private static void WaitForState(Window window, string expected)
        {
            var current = (TextBlock)window.FindName("StateLabel");
            var timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(25) };
            var deadline = DateTime.UtcNow.AddSeconds(12);
            var frame = new DispatcherFrame();
            timer.Tick += delegate {
                if (current.Text == expected || DateTime.UtcNow >= deadline) frame.Continue = false;
            };
            timer.Start();
            try { Dispatcher.PushFrame(frame); }
            finally { timer.Stop(); }
            if (current.Text != expected)
            {
                var detail = ((TextBlock)window.FindName("Detail")).Text;
                throw new InvalidOperationException("The desktop app timed out in state " + current.Text +
                    " while waiting for " + expected + ". " + detail);
            }
        }

        private static void CheckApprovalButtons(Window window, FrameworkElement content, string output)
        {
            var options = (ScrollViewer)window.FindName("ApprovalDetails");
            foreach (var size in new[] { new Size(624, 461), new Size(784, 521), new Size(624, 400) })
            {
                options.ScrollToTop();
                Capture(content, Path.Combine(output, "approval-" + size.Height + ".png"),
                    (int)size.Width, (int)size.Height);
                CheckApprovalHit(content, (FrameworkElement)window.FindName("ApprovalCode"), size);
                options.ScrollToBottom();
                content.UpdateLayout();
                CheckApprovalHit(content, (FrameworkElement)window.FindName("GrantFiles"), size);
                foreach (var name in new[] { "Decline", "Approve" })
                {
                    var button = (Button)window.FindName(name);
                    if (button.ActualWidth < 40 || button.ActualHeight < 30)
                        throw new InvalidOperationException("Missing approval action " + name);
                    CheckApprovalHit(content, button, size);
                }
            }
            Console.WriteLine("Approval code, last permission and both actions reachable at three client sizes.");
        }

        private static void CheckApprovalHit(FrameworkElement content, FrameworkElement element, Size size)
        {
            foreach (var y in new[] { 3, element.ActualHeight / 2, element.ActualHeight - 3 })
            {
                var x = element is CheckBox ? 8 : element.ActualWidth / 2;
                var point = element.TranslatePoint(new Point(x, y), content);
                var hit = VisualTreeHelper.HitTest(content, point);
                if (hit == null || (hit.VisualHit != element && !element.IsAncestorOf(hit.VisualHit)))
                    throw new InvalidOperationException(element.Name + " clipped at client size " + size);
            }
        }

        private static void Capture(FrameworkElement content, string path, int width = 824, int height = 560)
        {
            content.Measure(new Size(width, height));
            content.Arrange(new Rect(0, 0, width, height));
            content.UpdateLayout();
            var bitmap = new RenderTargetBitmap(width, height, 96, 96, PixelFormats.Pbgra32);
            bitmap.Render(content);
            var image = new PngBitmapEncoder();
            image.Frames.Add(BitmapFrame.Create(bitmap));
            using (var stream = File.Create(path)) image.Save(stream);
        }
    }
}
