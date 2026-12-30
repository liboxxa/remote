using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;

namespace Romate.Desktop
{
    // This is a local user action, never a command accepted on the network.
    // The card carries only a device ID and a physical address. The short
    // checksum catches typing mistakes and does not authenticate a device.
    internal sealed class WakeAdapter
    {
        private readonly string label;
        internal readonly string Card;
        private readonly IPAddress local, broadcast;

        private WakeAdapter(string name, string card, IPAddress address, IPAddress target)
        {
            label = name;
            Card = card;
            local = address;
            broadcast = target;
        }

        public override string ToString() { return label + "   " + local; }

        internal static string Format(string code, byte[] mac)
        {
            if (mac == null || mac.Length != 6 || (mac[0] & 1) != 0 || mac.All(b => b == 0) ||
                !Regex.IsMatch(code ?? "", @"\A[1-9][0-9]{8}\z")) return null;
            var text = "RW1-" + code + "-" + BitConverter.ToString(mac).Replace("-", "");
            using (var sha = SHA256.Create())
                return text + "-" + BitConverter.ToString(sha.ComputeHash(Encoding.ASCII.GetBytes(text)), 0, 2).Replace("-", "");
        }

        internal static byte[] Packet(string code, string card)
        {
            if (card == null || card.Length != 31 ||
                !Regex.IsMatch(card, @"\ARW1-[1-9][0-9]{8}-[0-9A-F]{12}-[0-9A-F]{4}\z")) return null;
            var mac = new byte[6];
            for (int i = 0; i < 6; ++i) mac[i] = Convert.ToByte(card.Substring(14 + 2*i, 2), 16);
            if (card != Format(code, mac)) return null;
            var bytes = new byte[102];
            for (int i = 0; i < 6; ++i) bytes[i] = 255;
            for (int i = 0; i < 16; ++i) mac.CopyTo(bytes, 6 + 6*i);
            return bytes;
        }

        internal static IPAddress LocalBroadcast(IPAddress address, IPAddress mask)
        {
            if (address == null || mask == null || address.AddressFamily != AddressFamily.InterNetwork ||
                mask.AddressFamily != AddressFamily.InterNetwork) return null;
            var ip = address.GetAddressBytes();
            int lower = ip[0] == 10 ? 8 : ip[0] == 172 && ip[1] >= 16 && ip[1] < 32 ? 12 :
                ip[0] == 192 && ip[1] == 168 ? 16 : 33;
            var net = mask.GetAddressBytes();
            int bits = 0;
            bool zero = false;
            for (int i = 0; i < 4; ++i) {
                for (int k = 128; k > 0; k >>= 1) {
                    if ((net[i] & k) == 0) zero = true;
                    else if (zero) return null;
                    else ++bits;
                }
                ip[i] |= (byte)(255 - net[i]);
            }
            return bits >= lower && bits <= 30 ? new IPAddress(ip) : null;
        }

        internal static IEnumerable<WakeAdapter> List(string code)
        {
            var result = new List<WakeAdapter>();
            try {
                foreach (var nic in NetworkInterface.GetAllNetworkInterfaces()) {
                    if (nic.OperationalStatus != OperationalStatus.Up ||
                        (nic.NetworkInterfaceType != NetworkInterfaceType.Ethernet &&
                         nic.NetworkInterfaceType != NetworkInterfaceType.Wireless80211) ||
                        Regex.IsMatch(nic.Description, @"virtual|vmware|vpn|tunnel|loopback|hyper-v|tap-windows",
                            RegexOptions.IgnoreCase | RegexOptions.CultureInvariant)) continue;
                    var card = Format(code, nic.GetPhysicalAddress().GetAddressBytes());
                    if (card == null) continue;
                    foreach (var entry in nic.GetIPProperties().UnicastAddresses) {
                        if (entry.Address.AddressFamily != AddressFamily.InterNetwork) continue;
                        var target = LocalBroadcast(entry.Address, entry.IPv4Mask);
                        if (target != null) result.Add(new WakeAdapter(nic.Name, card, entry.Address, target));
                    }
                }
            } catch (NetworkInformationException) { }
            return result;
        }

        internal void Send(string code, string card, CancellationToken cancel)
        {
            var packet = Packet(code, card);
            if (packet == null) throw new InvalidDataException();
            using (var udp = new UdpClient(new IPEndPoint(local, 0))) {
                udp.EnableBroadcast = true;
                udp.Client.SendTimeout = 1000;
                udp.Ttl = 1;
                var target = new IPEndPoint(broadcast, 9);
                for (int i = 0; i < 3; ++i) {
                    cancel.ThrowIfCancellationRequested();
                    udp.Send(packet, packet.Length, target);
                }
            }
        }
    }

    internal sealed partial class DesktopHost
    {
        private readonly Stopwatch wakeClock = new Stopwatch();
        private Window wakeDialog;

        private MenuItem LocalWakeMenuItem(bool idle)
        {
            var item = new MenuItem { Header = "本机远程开机", IsEnabled = idle && deviceCode != null };
            item.Click += delegate { WakeSettings(null); };
            return item;
        }

        private string WakePath(string key)
        {
            return Path.Combine(ProfileDirectory, "wake-" + key.TrimEnd('=').Replace('/','_').Replace('+','-') + ".dpapi");
        }

        private string LoadWake(string key, string code)
        {
            var path = new FileInfo(WakePath(key));
            if (!path.Exists || path.Length > 4096 || (path.Attributes & FileAttributes.ReparsePoint) != 0) return "";
            var bytes = ProtectedData.Unprotect(File.ReadAllBytes(path.FullName), Encoding.UTF8.GetBytes(key),
                DataProtectionScope.CurrentUser);
            string card = Encoding.ASCII.GetString(bytes);
            return WakeAdapter.Packet(code, card) != null ? card : "";
        }

        private void StoreWake(string key, string card)
        {
            string file = WakePath(key);
            if (card.Length == 0) { File.Delete(file); return; }
            Directory.CreateDirectory(ProfileDirectory);
            var temp = file + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                File.WriteAllBytes(temp, ProtectedData.Protect(Encoding.ASCII.GetBytes(card),
                    Encoding.UTF8.GetBytes(key), DataProtectionScope.CurrentUser));
                if (File.Exists(file)) File.Replace(temp, file, null);
                else File.Move(temp, file);
            } finally { File.Delete(temp); }
        }

        private void WakeSettings(string peer)
        {
            bool exporting = peer == null;
            string self = deviceCode;
            string key = exporting ? null : DeviceAliasKey(peer);
            if (sharingScope != null || String.IsNullOrEmpty(self) || (!exporting && key == null)) {
                Detail("请在本机上线并结束共享后设置远程开机。");
                return;
            }
            var prompt = new Window { Owner = window, Title = exporting ? "本机远程开机" : "远程开机 · " + FormatID(peer),
                Width = 432, SizeToContent = SizeToContent.Height, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                ResizeMode = ResizeMode.NoResize, ShowInTaskbar = false, FontFamily = window.FontFamily, FontSize = 14 };
            var body = new StackPanel { Margin = new Thickness(22) };
            body.Children.Add(new TextBlock { TextWrapping = TextWrapping.Wrap, LineHeight = 23, Text = exporting ?
                "请在 BIOS 和网卡电源管理中开启网络唤醒，优先用有线连接。选择本机网卡，将开机码交给你授权的设备。开机码含网卡物理地址，不能用来登录或控制电脑。" :
                "在目标电脑的「设置 → 本机远程开机」复制开机码，粘贴到下方保存。仅唤醒你有权管理的电脑。发送时，两台设备须在同一局域网内。" });
            var cards = new ComboBox { Margin = new Thickness(0,14,0,8), Padding = new Thickness(7), MinHeight = 34 };
            foreach (var nic in WakeAdapter.List(self)) cards.Items.Add(nic);
            body.Children.Add(cards);
            var input = new TextBox { IsReadOnly = exporting, MaxLength = 56, Padding = new Thickness(8),
                FontFamily = new System.Windows.Media.FontFamily("Consolas"), FontSize = 16, MinHeight = 36 };
            body.Children.Add(input);
            var note = new TextBlock { Margin = new Thickness(0,10,0,12), TextWrapping = TextWrapping.Wrap,
                Text = "开机后仍需按原授权流程连接。" };
            body.Children.Add(note);
            var actions = new WrapPanel { HorizontalAlignment = HorizontalAlignment.Right };
            body.Children.Add(actions);
            var forget = new Button { Content = "清除", Padding = new Thickness(13,6,13,6), Margin = new Thickness(0,0,8,0) };
            var save = new Button { Content = "保存", Padding = forget.Padding, Margin = forget.Margin };
            var send = new Button { Content = exporting ? "复制开机码" : "发送唤醒", Padding = forget.Padding };
            string saved = "";
            if (!exporting) {
                try { saved = LoadWake(key, peer); }
                catch (Exception error) { if (!ProfileError(error)) throw; note.Text = "读取失败，请重新粘贴开机码。"; }
                input.Text = saved;
                actions.Children.Add(forget);
                actions.Children.Add(save);
            }
            actions.Children.Add(send);
            Action update = delegate {
                var nic = cards.SelectedItem as WakeAdapter;
                if (exporting && nic != null) input.Text = nic.Card;
                string value = input.Text.Trim().ToUpperInvariant();
                send.IsEnabled = nic != null && (exporting || (saved != "" && saved == value));
                save.IsEnabled = value != saved && value != "";
                forget.IsEnabled = saved != "";
            };
            if (!exporting) input.TextChanged += delegate { update(); };
            cards.SelectionChanged += delegate { update(); };
            cards.SelectedIndex = cards.Items.Count == 0 ? -1 : 0;
            if (cards.Items.Count == 0) note.Text = "未找到已连接的局域网网卡。";
            update();
            Action<bool> store = clear => {
                if (sharingScope != null || key != DeviceAliasKey(peer)) { prompt.Close(); return; }
                string value = clear ? "" : input.Text.Trim().ToUpperInvariant();
                if (!clear && WakeAdapter.Packet(peer, value) == null) {
                    note.Text = "开机码与设备 ID 不符或内容不完整。";
                    return;
                }
                try {
                    StoreWake(key, value);
                    input.Text = saved = value;
                    note.Text = clear ? "已清除开机码。" : "开机码已保存在本机。";
                    update();
                } catch (Exception error) { if (!ProfileError(error)) throw; note.Text = "写入失败，请检查存储权限。"; }
            };
            save.Click += delegate { store(false); };
            forget.Click += delegate { store(true); };
            send.Click += async delegate {
                var nic = cards.SelectedItem as WakeAdapter;
                if (nic == null || self != deviceCode || sharingScope != null) { prompt.Close(); return; }
                if (exporting) {
                    try { WritePrivateClipboard(nic.Card); note.Text = "已复制，请只向可信设备分享。"; }
                    catch (ExternalException) { note.Text = "剪贴板被占用，请重试。"; }
                    return;
                }
                if (wakeClock.IsRunning && wakeClock.ElapsedMilliseconds < 10000) { note.Text = "请等待 10 秒再试。"; return; }
                if (key != DeviceAliasKey(peer) || saved == "" || saved != input.Text.Trim().ToUpperInvariant()) return;
                string card = saved;
                wakeClock.Restart();
                actions.IsEnabled = false;
                input.IsEnabled = cards.IsEnabled = false;
                var cancel = new CancellationTokenSource(TimeSpan.FromSeconds(3));
                EventHandler stop = delegate { cancel.Cancel(); };
                prompt.Closed += stop;
                try {
                    await Task.Run(() => nic.Send(peer, card, cancel.Token));
                    note.Text = "已在所选局域网发送。请稍后查看目标设备是否上线。";
                } catch (SystemException) { note.Text = "发送失败，请检查本机网络和防火墙。"; }
                finally {
                    prompt.Closed -= stop;
                    cancel.Dispose();
                    input.IsEnabled = cards.IsEnabled = actions.IsEnabled = true;
                }
            };
            prompt.Content = body;
            wakeDialog = prompt;
            try { prompt.ShowDialog(); }
            finally { wakeDialog = null; }
        }
    }
}
