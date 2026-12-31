using System;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Net;
using System.Security.Cryptography;
using System.Text;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Automation;

namespace Remote.Desktop
{
    // This preference belongs to one local Windows user and one service.
    // No proxy address or secret is accepted from a remote device.
    internal static class NetworkPreferences
    {
        private static string Location(string root, string origin)
        {
            using (var sha = SHA256.Create()) {
                var key = sha.ComputeHash(Encoding.UTF8.GetBytes(origin));
                return Path.Combine(root, "network-" + BitConverter.ToString(key, 0, 16).Replace("-", "") + ".dpapi");
            }
        }

        internal static string Address(string scheme, string host, string port)
        {
            if (scheme == "") return "";
            ushort number;
            if ((scheme != "http" && scheme != "socks5") || String.IsNullOrEmpty(host) ||
                host.Length > 253 || !ushort.TryParse(port, NumberStyles.None, CultureInfo.InvariantCulture, out number) ||
                number == 0 || number.ToString(CultureInfo.InvariantCulture) != port)
                throw new FormatException();
            if (host.Length > 2 && host.StartsWith("[") && host.EndsWith("]"))
                host = host.Substring(1, host.Length - 2);
            IPAddress ip;
            if (host.IndexOf('%') == -1 && IPAddress.TryParse(host, out ip)) {
                bool v6 = ip.AddressFamily == System.Net.Sockets.AddressFamily.InterNetworkV6;
                if (ip.Equals(IPAddress.Any) || ip.Equals(IPAddress.IPv6Any) || ip.IsIPv6Multicast ||
                    (!v6 && (ip.ToString() != host || (ip.GetAddressBytes()[0] & 240) == 224))) throw new FormatException();
                host = v6 ? "[" + ip.ToString() + "]" : ip.ToString();
            } else {
                foreach (var part in host.Split('.')) {
                    if (part.Length == 0 || part.Length > 63 || part[0] == '-' || part[part.Length - 1] == '-')
                        throw new FormatException();
                    foreach (char c in part)
                        if (!(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-'))
                            throw new FormatException();
                }
                host = host.ToLowerInvariant();
            }
            return scheme + "://" + host + ":" + port;
        }

        internal static Uri Checked(string text)
        {
            if (String.IsNullOrEmpty(text)) return null;
            Uri result;
            if (text.Length > 300 || !Uri.TryCreate(text, UriKind.Absolute, out result) ||
                Address(result.Scheme, result.Host, result.Port.ToString(CultureInfo.InvariantCulture)) != text)
                throw new FormatException();
            return result;
        }

        internal static string Load(string root, string origin)
        {
            try {
                var file = new FileInfo(Location(root, origin));
                if (!file.Exists) return "";
                if (file.Length > 4096) throw new InvalidDataException();
                var bytes = ProtectedData.Unprotect(File.ReadAllBytes(file.FullName),
                    Encoding.UTF8.GetBytes(origin), DataProtectionScope.CurrentUser);
                var address = Encoding.UTF8.GetString(bytes);
                if (Checked(address) == null) throw new FormatException();
                return address;
            } catch (Exception e) {
                throw new InvalidOperationException("无法读取网络设置，请到「设置 → 网络与连接检测」重新保存。", e);
            }
        }

        internal static void Save(string root, string origin, string address)
        {
            var path = Location(root, origin);
            if (Checked(address) == null) {
                if (Directory.Exists(root)) File.Delete(path);
                return;
            }
            Directory.CreateDirectory(root);
            var temp = path + "." + Guid.NewGuid().ToString("N");
            try {
                File.WriteAllBytes(temp, ProtectedData.Protect(Encoding.UTF8.GetBytes(address),
                    Encoding.UTF8.GetBytes(origin), DataProtectionScope.CurrentUser));
                if (File.Exists(path)) File.Replace(temp, path, null);
                else File.Move(temp, path);
            } finally { File.Delete(temp); }
        }

        internal static string FromSystem(string signal)
        {
            var endpoint = new Uri(signal, UriKind.Absolute);
            if (endpoint.Scheme != "https" || endpoint.UserInfo != "") throw new FormatException();
            var system = WebRequest.GetSystemWebProxy();
            var address = system.GetProxy(endpoint);
            if (address == null || address == endpoint) return "";
            if (address.UserInfo != "" || address.AbsolutePath != "/" || address.Query != "" || address.Fragment != "")
                throw new FormatException();
            return Address(address.Scheme, address.Host, address.Port.ToString(CultureInfo.InvariantCulture));
        }

        internal sealed class Result
        {
            public int TotalMS { get; set; }
            public int TLSMS { get; set; }
        }

        internal static Result Test(string program, string signal, string certificate, string address)
        {
            Checked(address);
            var json = new JavaScriptSerializer { MaxJsonLength = 4096 };
            using (var check = new Process()) {
                check.StartInfo = new ProcessStartInfo(program, "-network-check") {
                    CreateNoWindow = true, UseShellExecute = false, RedirectStandardInput = true,
                    RedirectStandardOutput = true, WorkingDirectory = Path.GetDirectoryName(program)
                };
                if (!check.Start()) throw new IOException();
                using (var writer = new StreamWriter(check.StandardInput.BaseStream, new UTF8Encoding(false)))
                    writer.WriteLine(json.Serialize(new { Signal = signal, Certificate = certificate, Proxy = address }));
                if (!check.WaitForExit(10000)) {
                    check.Kill();
                    throw new TimeoutException();
                }
                if (check.ExitCode != 0) throw new IOException();
                var result = json.Deserialize<Result>(check.StandardOutput.ReadLine());
                if (result == null || result.TotalMS < 0 || result.TLSMS < 0 || result.TLSMS > result.TotalMS)
                    throw new IOException();
                return result;
            }
        }
    }

    internal sealed partial class DesktopHost
    {
        private Window networkWindow;

        private void OpenNetwork()
        {
            if (networkWindow != null) {
                networkWindow.Activate();
                return;
            }
            networkWindow = NetworkDialog();
            networkWindow.Closed += delegate { networkWindow = null; };
            // Do not block approval or local disconnect during a check.
            networkWindow.Show();
        }

        private MenuItem NetworkMenuItem()
        {
            var item = new MenuItem { Header = "网络与连接检测" };
            item.Click += delegate { OpenNetwork(); };
            return item;
        }

        private Window NetworkDialog()
        {
            string endpoint = Ui<TextBox>("SignalAddress").Text.Trim();
            string ca = Ui<TextBox>("CertificatePath").Text.Trim();
            string program = ProgramPath("remote-lan-host.exe");
            var dialog = new Window {
                Title = "网络与连接检测", Owner = window, Width = 478, ShowInTaskbar = false,
                FontFamily = window.FontFamily, FontSize = 14, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                ResizeMode = ResizeMode.NoResize, SizeToContent = SizeToContent.Height,
                MaxHeight = Math.Max(290, SystemParameters.WorkArea.Height - 32),
                Background = new SolidColorBrush(Color.FromRgb(247,249,252))
            };
            var body = new StackPanel { Margin = new Thickness(22,18,22,20) };
            dialog.Content = new ScrollViewer { Content = body, Background = dialog.Background,
                VerticalScrollBarVisibility = ScrollBarVisibility.Auto };
            var muted = new SolidColorBrush(Color.FromRgb(81,95,116));
            body.Children.Add(new TextBlock { Text = "连接信令服务", FontWeight = FontWeights.SemiBold, FontSize = 19 });
            body.Children.Add(new TextBlock { Text = "用于本机上线、设备查询、发起连接和本机被控时的 TCP 中继。UDP 直连和控制端媒体仍由 WebRTC 选择。",
                TextWrapping = TextWrapping.Wrap, Foreground = muted, Margin = new Thickness(0,7,0,15) });
            var row = new DockPanel();
            var read = new Button { Content = "读取系统代理", Padding = new Thickness(13,5,13,5),
                Margin = new Thickness(10,0,0,0), Style = (Style)window.FindResource(typeof(Button)) };
            DockPanel.SetDock(read,Dock.Right);
            row.Children.Add(read);
            var mode = new ComboBox { ItemsSource = new[] { "不使用代理", "HTTP 代理", "SOCKS5 代理" },
                Style = (Style)window.FindResource(typeof(ComboBox)),
                ItemContainerStyle = (Style)window.FindResource(typeof(ComboBoxItem)),
                SelectedIndex = 0, MinHeight = 34, VerticalContentAlignment = VerticalAlignment.Center };
            AutomationProperties.SetName(mode,"信令代理模式");
            row.Children.Add(mode);
            body.Children.Add(row);
            var fields = new DockPanel { Margin = new Thickness(0,12,0,0) };
            var port = new TextBox { Width = 88, MaxLength = 5, MinHeight = 34, VerticalContentAlignment = VerticalAlignment.Center };
            var server = new TextBox { MaxLength = 253, MinHeight = 34, VerticalContentAlignment = VerticalAlignment.Center };
            AutomationProperties.SetName(server,"代理主机");
            AutomationProperties.SetName(port,"代理端口");
            foreach (var field in new[] { port,server }) field.Style = (Style)window.FindResource(typeof(TextBox));
            DockPanel.SetDock(port,Dock.Right);
            fields.Children.Add(port);
            var label = new TextBlock { Text = "端口", Margin = new Thickness(12,0,8,0), Foreground = muted,
                VerticalAlignment = VerticalAlignment.Center };
            DockPanel.SetDock(label,Dock.Right);
            fields.Children.Add(label);
            fields.Children.Add(new TextBlock { Text = "主机", Margin = new Thickness(0,0,8,0),
                Foreground = muted, VerticalAlignment = VerticalAlignment.Center });
            fields.Children.Add(server);
            body.Children.Add(fields);
            body.Children.Add(new TextBlock { Text = "仅支持免认证代理。读取系统设置后保存的是当前地址。新建控制连接立即生效，接收连接下次上线时生效。",
                Margin = new Thickness(0,12,0,0), Foreground = muted, TextWrapping = TextWrapping.Wrap });
            var status = new TextBlock { Margin = new Thickness(0,14,0,14), MinHeight = 36,
                TextWrapping = TextWrapping.Wrap, Foreground = muted };
            body.Children.Add(status);
            var actions = new DockPanel();
            body.Children.Add(actions);
            var save = new Button { Content = "保存", Style = (Style)window.FindResource("Primary"), MinWidth = 78 };
            var cancel = new Button { Content = "取消", Style = read.Style, IsCancel = true, Margin = new Thickness(0,0,10,0) };
            cancel.Click += delegate { dialog.Close(); };
            var test = new Button { Content = "检测连接", Style = read.Style, HorizontalAlignment = HorizontalAlignment.Left };
            foreach (var button in new[] { save,cancel,test }) { DockPanel.SetDock(button,Dock.Right); actions.Children.Add(button); }
            Action reset = delegate {
                fields.Visibility = mode.SelectedIndex == 0 ? Visibility.Collapsed : Visibility.Visible;
                status.Text = "检测只验证 HTTPS 连接和证书，不发起远控。";
            };
            Action<bool> busy = value => {
                read.IsEnabled = test.IsEnabled = save.IsEnabled = fields.IsEnabled = mode.IsEnabled = !value;
            };
            Func<string> valueOf = () => NetworkPreferences.Address(
                mode.SelectedIndex == 0 ? "" : mode.SelectedIndex == 1 ? "http" : "socks5",
                server.Text.Trim(), port.Text.Trim());
            Action<string> display = text => {
                var proxy = NetworkPreferences.Checked(text);
                mode.SelectedIndex = proxy == null ? 0 : proxy.Scheme == "http" ? 1 : 2;
                server.Text = proxy == null ? "" : proxy.HostNameType == UriHostNameType.IPv6
                    ? IPAddress.Parse(proxy.Host.Trim('[',']')).ToString() : proxy.Host;
                port.Text = proxy == null ? "" : proxy.Port.ToString(CultureInfo.InvariantCulture);
                reset();
            };
            mode.SelectionChanged += delegate { reset(); };
            port.TextChanged += delegate { reset(); };
            server.TextChanged += delegate { reset(); };
            try { display(NetworkPreferences.Load(ProfileDirectory,endpoint)); }
            catch (InvalidOperationException e) { reset(); status.Text = e.Message; }
            if (endpoint.Length == 0) {
                busy(true);
                status.Text = "请先配置 HTTPS 信令地址。";
            }
            read.Click += async delegate {
                busy(true);
                status.Text = "正在读取当前系统配置…";
                try {
                    var result = Task.Run(() => NetworkPreferences.FromSystem(endpoint));
                    if (await Task.WhenAny(result,Task.Delay(7000)) != result) throw new TimeoutException();
                    display(await result);
                    status.Text = mode.SelectedIndex == 0 ? "系统选择直连。" : "已读取系统当前使用的代理地址，保存前可先检测。";
                } catch (Exception) { status.Text = "无法读取可用的代理，可选择直连或手动填写。"; }
                finally { busy(false); }
            };
            test.Click += async delegate {
                busy(true);
                status.Text = "正在检测服务连接…";
                try {
                    string path = valueOf();
                    var result = await Task.Run(() => NetworkPreferences.Test(program,endpoint,ca,path));
                    status.Text = "HTTPS 可达　总耗时 " + result.TotalMS + " ms，TLS 握手 " + result.TLSMS +
                        " ms。\n此结果不代表控制延迟。";
                } catch (FormatException) { status.Text = "请分别填写主机地址和 1 至 65535 的端口，不要填写账号或密码。"; }
                catch (Exception) { status.Text = "无法建立受信任的连接，请检查网络、代理地址和服务证书。"; }
                finally { busy(false); }
            };
            save.Click += delegate {
                try {
                    NetworkPreferences.Save(ProfileDirectory,endpoint,valueOf());
                    dialog.Close();
                } catch (FormatException) { status.Text = "仅填写主机地址和 1 至 65535 的端口。"; }
                catch (SystemException) { status.Text = "无法保存网络设置，请检查本机设置目录。"; }
            };
            return dialog;
        }
    }
}
