using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Net.Sockets;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;

namespace Romate.Desktop
{
    internal static class SmokeTest
    {
        [STAThread]
        private static int Main(string[] arguments)
        {
            if (arguments.Length != 1 && arguments.Length != 3) return 2;
            var app = new Application();
            if (arguments.Length == 3)
            {
                app.ShutdownMode = ShutdownMode.OnExplicitShutdown;
                try { TestAutoOnline(arguments[0], arguments[1], arguments[2]); }
                finally { app.Shutdown(); }
                return 0;
            }
            var window = DesktopHost.LoadWindow();
            try
            {
                var controller = new DesktopHost(window, false);
                ((TextBlock)window.FindName("HostName")).Text = "测试电脑";
                var address = (ComboBox)window.FindName("LanAddress");
                address.ItemsSource = new[] { "192.168.1.20" };
                address.SelectedIndex = 0;
                ((CheckBox)window.FindName("EnableAudio")).IsEnabled = true;
                var target = (FrameworkElement)window.Content;
                Directory.CreateDirectory(arguments[0]);
                Capture(target, Path.Combine(arguments[0], "ready.png"));

                var request = new Dictionary<string, object> {
                    { "type", "request" }, { "text", "测试控制端" }, { "code", "cafe1234" },
                    { "control", true }, { "audio", true }, { "clipboard", true }, { "files", true }
                };
                controller.ShowRunning(true);
                controller.Receive(request);
                var control = (CheckBox)window.FindName("GrantControl");
                var audio = (CheckBox)window.FindName("GrantAudio");
                var clipboard = (CheckBox)window.FindName("GrantClipboard");
                var files = (CheckBox)window.FindName("GrantFiles");
                var code = (TextBlock)window.FindName("ApprovalCode");
                if (code.Text != "cafe1234" || control.IsChecked != false || audio.IsChecked != false ||
                    clipboard.IsChecked != false || files.IsChecked != false || control.Visibility != Visibility.Visible ||
                    audio.Visibility != Visibility.Visible || clipboard.Visibility != Visibility.Visible ||
                    files.Visibility != Visibility.Visible)
                    throw new InvalidOperationException("A new request must show its code with unselected permissions.");
                Capture(target, Path.Combine(arguments[0], "approval.png"));
                if (controller.TakeDecision(true) != "allow cafe1234" || controller.TakeDecision(true) != null)
                    throw new InvalidOperationException("An approval reused its code or granted extra permissions.");
                controller.Receive(request);
                control.IsChecked = true;
                audio.IsChecked = true;
                clipboard.IsChecked = true;
                files.IsChecked = true;
                if (controller.TakeDecision(true) != "control-audio-clipboard-files cafe1234")
                    throw new InvalidOperationException("Selected permissions were missing from the request.");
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
                if (((TextBlock)window.FindName("DeviceId")).Text != "123456789" ||
                    ((TextBlock)window.FindName("TemporaryPassword")).Text != "928374650123" ||
                    ((TextBlock)window.FindName("FixedPasswordState")).Text != "已设置" ||
                    ((StackPanel)window.FindName("DeviceRows")).Children.Count != 1 ||
                    ((ScrollViewer)window.FindName("SavedDevices")).Visibility != Visibility.Visible)
                    throw new InvalidOperationException("The online home must display the current credentials and device list.");
                Capture(target, Path.Combine(arguments[0], "password-setup.png"));
                ((Expander)window.FindName("ConnectionSetup")).IsExpanded = false;
                controller.ShowRunning(true);
                Capture(target, Path.Combine(arguments[0], "password.png"));
                if (((Button)window.FindName("StartShare")).Visibility != Visibility.Collapsed ||
                    ((Border)window.FindName("SetupPanel")).Visibility != Visibility.Collapsed)
                    throw new InvalidOperationException("The online home exposed the initial setup.");
                controller.Receive(new Dictionary<string, object> { { "type", "temporary-used" } });
                if (((TextBlock)window.FindName("TemporaryPassword")).Text != "—")
                    throw new InvalidOperationException("The consumed password is still visible.");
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

        private static void TestAutoOnline(string profile, string signal, string certificate)
        {
            var token = Environment.GetEnvironmentVariable("ROMATE_DEVICE_TOKEN");
            if (String.IsNullOrEmpty(token)) throw new InvalidOperationException("Set a dedicated test host token.");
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
                    ((PasswordBox)view.FindName("DeviceToken")).Password = token;
                    Environment.SetEnvironmentVariable("ROMATE_DEVICE_TOKEN", null);
                }
                new DesktopHost(view, true, profile);
                try
                {
                    view.Show();
                    WaitForState(view, "在线");
                    if (((TextBlock)view.FindName("DeviceId")).Text.Length != 9 ||
                        ((TextBlock)view.FindName("TemporaryPassword")).Text.Length != 12 ||
                        ((Button)view.FindName("StartShare")).Visibility != Visibility.Collapsed ||
                        ((Border)view.FindName("SetupPanel")).Visibility != Visibility.Collapsed)
                        throw new InvalidOperationException("The registered Windows home did not automatically open online.");
                }
                finally
                {
                    view.Close();
                    var end = DateTime.UtcNow.AddSeconds(10);
                    while (view.IsVisible && DateTime.UtcNow < end)
                        view.Dispatcher.Invoke(new Action(delegate { System.Threading.Thread.Sleep(20); }), DispatcherPriority.ApplicationIdle);
                    if (view.IsVisible) throw new InvalidOperationException("The automatic host did not close.");
                }
            }
            Console.WriteLine("Registered Windows home automatically went online twice, including after DPAPI profile restore.");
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
                if (!((TextBlock)window.FindName("InviteText")).Text.StartsWith("romate1 127.0.0.1:" + port + " ", StringComparison.Ordinal))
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

        private static void Capture(FrameworkElement content, string path)
        {
            const int width = 824;
            const int height = 560;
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
