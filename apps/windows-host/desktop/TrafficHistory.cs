using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Text;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private TrafficHistory.Record sharingTraffic;

        private MenuItem TrafficMenuItem()
        {
            var item = new MenuItem { Header = "流量记录" };
            item.Click += delegate { TrafficHistory.Show(window, ProfileDirectory); };
            return item;
        }

        private void FinishTraffic()
        {
            if (rememberSettings) TrafficHistory.Save(ProfileDirectory, sharingTraffic);
            sharingTraffic = null;
            Ui<TextBlock>("SharingTraffic").Visibility = Visibility.Collapsed;
        }
    }

    internal static class TrafficHistory
    {
        private const int EntryLimit = 100;
        private const int FileLimit = 32 * 1024;
        private const long MaxBytes = 9007199254740991L;
        private static readonly JavaScriptSerializer Json = new JavaScriptSerializer { MaxJsonLength = FileLimit };
        private static readonly string[] Routes = { "", "直连 UDP", "直连", "中继 UDP", "中继 TCP", "中继 TLS", "中继" };
        private static readonly string[] Mappings = { "双方均未见", "仅本端", "仅对端", "双方均有" };
        private static readonly string[] Rates = { "流畅", "均衡", "清晰", "超清", "高清" };
        private static readonly Dictionary<string, string> Checks = new Dictionary<string, string> {
            { "waiting", "等待直连检测" }, { "pinned", "已指定中继" }, { "unavailable", "并行切路未就绪" },
            { "deferred", "等待网络或操作稳定" }, { "checking", "正在检测直连" },
            { "timeout", "直连建连超时" }, { "failed", "直连未建立" }, { "slower", "直连延迟不占优" },
            { "preview", "画面或回声未确认" }, { "unverified", "未完成直连验证" },
            { "declined", "对端未准备好" }, { "busy", "未在时限内完成交接" }, { "restored", "已从中继转为直连" }
        };

        public sealed class Record
        {
            public long Started { get; set; }
            public long Bytes { get; set; }
            public long RelayBytes { get; set; }
            public bool Sharing { get; set; }
            public int LastRoute { get; set; }
            public int RttMs { get; set; }
            public int MaxBufferMs { get; set; }
            public int MaxLossTenths { get; set; }
            public string Probe { get; set; }
            public int Tries { get; set; }
            public int Mapped { get; set; }
            public bool DirectPair { get; set; }
            public int Guards { get; set; }
            public int MinBudgetKbps { get; set; }
            public int Requested { get; set; }
            public int Applied { get; set; }

            // Only bounded counters and fixed codes reach disk. In particular,
            // never persist the WebView's diagnostic text, SDP or addresses.
            internal void Sample(Dictionary<string, object> message)
            {
                object path, protocol, state, success;
                message.TryGetValue("path", out path);
                message.TryGetValue("protocol", out protocol);
                var transport = protocol as string;
                if ((path as string) == "direct") LastRoute = transport == "udp" ? 1 : 2;
                else if ((path as string) == "relay")
                    LastRoute = transport == "udp" ? 3 : transport == "tcp" ? 4 : transport == "tls" ? 5 : 6;
                else return;
                RttMs = Metric(message, "rtt", 600000);
                MaxBufferMs = Math.Max(MaxBufferMs, Metric(message, "buffer", 600000));
                MaxLossTenths = Math.Max(MaxLossTenths, Metric(message, "loss", 1000));
                int budget = Metric(message, "budget", 79999);
                if (budget > 0 && (MinBudgetKbps == 0 || budget < MinBudgetKbps)) MinBudgetKbps = budget;
                int guard = Metric(message, "rescue", 2);
                object constrained;
                if (message.TryGetValue("constrained", out constrained) && true.Equals(constrained)) guard |= 4;
                Guards |= guard;
                long requested, applied;
                if (guard != 0 && ReadSize(message, "requested", out requested) && ReadSize(message, "applied", out applied) &&
                    requested < Rates.Length && applied < Rates.Length && requested != applied) {
                    Requested = (int)requested;
                    Applied = (int)applied;
                }
                if (message.TryGetValue("probe", out state) && state is string && Checks.ContainsKey((string)state)) {
                    Probe = (string)state;
                    Mapped = Metric(message, "mapped", 3);
                    Tries = Metric(message, "checks", 4);
                    DirectPair = message.TryGetValue("succeeded", out success) && true.Equals(success);
                } else Probe = null;
            }

            private static int Metric(Dictionary<string, object> message, string key, int max)
            {
                long value;
                return ReadSize(message, key, out value) && value <= max ? (int)value : 0;
            }

            internal string ProbeSummary()
            {
                string label;
                if (Probe == null || !Checks.TryGetValue(Probe, out label)) return "";
                if (Probe == "pinned" || Probe == "restored") return "\n" + label;
                return "\n" + label + (Tries > 0 ? " · 已试 " + Tries + " 次" : "") +
                    "\n初始 STUN 映射  " + Mappings[Mapped] + (DirectPair ? " · 有直连候选对通过检查" : "");
            }

            internal string RouteSummary()
            {
                if (LastRoute == 0) return "";
                return "\n最后采样  " + Routes[LastRoute] + (RttMs > 0 ? " · " + RttMs + " ms" : "") +
                    (MaxBufferMs > 0 || MaxLossTenths > 0 ? "\n采样峰值  缓冲 " + MaxBufferMs +
                    " ms · 丢包 " + (MaxLossTenths / 10d).ToString("F1", CultureInfo.CurrentCulture) + "%" : "") +
                    ProbeSummary() +
                    (Guards == 0 ? "" : "\n曾触发保护" + ((Guards & 1) != 0 ? " · 停帧" : "") +
                        ((Guards & 2) != 0 ? " · 解码" : "") + ((Guards & 4) != 0 ? " · 弱网" : "")) +
                    (Requested != Applied ? "\n保护期间曾选用" + Rates[Requested] + "，实际为" + Rates[Applied] : "") +
                    (MinBudgetKbps > 0 ? "\n采样最低网络预算  " + MinBudgetKbps + " kbps" : "");
            }

            internal bool Update(Dictionary<string, object> message)
            {
                long bytes, relay;
                if (!ReadSize(message, "bytes", out bytes) || !ReadSize(message, "relayBytes", out relay) ||
                    !ValidSizes(bytes, relay) || bytes < Bytes || relay < RelayBytes) return false;
                Bytes = bytes;
                RelayBytes = relay;
                return true;
            }

            internal string Summary()
            {
                return Bytes == 0 ? "本次 — · 服务器 —" : "本次 " + Size(Bytes) + " · 服务器≈" + Size(RelayBytes);
            }
        }

        internal static Record Start(bool sharing)
        {
            return new Record { Started = DateTime.UtcNow.Ticks, Sharing = sharing };
        }

        internal static void Save(string profile, Record record)
        {
            if (record == null || !ValidSizes(record.Bytes, record.RelayBytes)) return;
            string path = Path.Combine(profile, "traffic-history.json");
            string candidate = path + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                var history = Read(path);
                history.Insert(0, record);
                if (history.Count > EntryLimit) history.RemoveRange(EntryLimit, history.Count - EntryLimit);
                Directory.CreateDirectory(profile);
                File.WriteAllText(candidate, Json.Serialize(history), Encoding.UTF8);
                if (File.Exists(path)) File.Replace(candidate, path, null);
                else File.Move(candidate, path);
            } catch (IOException) { }
            catch (UnauthorizedAccessException) { }
            finally {
                try { File.Delete(candidate); }
                catch (IOException) { }
                catch (UnauthorizedAccessException) { }
            }
        }

        internal static void Show(Window owner, string profile)
        {
            var history = Read(Path.Combine(profile, "traffic-history.json"));
            var dialog = new Window { Owner = owner, Title = "流量记录", Width = 470, Height = 380,
                MinWidth = 340, MinHeight = 250, ShowInTaskbar = false, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                FontFamily = owner.FontFamily, Background = new SolidColorBrush(Color.FromRgb(248, 250, 252)) };
            var panel = new DockPanel { Margin = new Thickness(18) };
            var close = new Button { Content = "关闭", IsCancel = true, HorizontalAlignment = HorizontalAlignment.Right,
                Padding = new Thickness(15, 6, 15, 6), Margin = new Thickness(0, 10, 0, 0) };
            DockPanel.SetDock(close, Dock.Bottom);
            panel.Children.Add(close);
            var entries = new StackPanel();
            var description = history.Count == 0 ? "暂无会话流量记录。" : "本次为 WebRTC 收发量。服务器流量为中继收发估算。";
            entries.Children.Add(new TextBlock { Text = description, TextWrapping = TextWrapping.Wrap });
            foreach (var row in history) {
                string time = new DateTime(row.Started, DateTimeKind.Utc).ToLocalTime().ToString("g", CultureInfo.CurrentCulture);
                entries.Children.Add(new TextBlock { Text = time + " · " + (row.Sharing ? "被控" : "控制") + "\n" + row.Summary() + row.RouteSummary(),
                    Margin = new Thickness(0, 12, 8, 0), TextWrapping = TextWrapping.Wrap });
            }
            panel.Children.Add(new ScrollViewer { Content = entries, VerticalScrollBarVisibility = ScrollBarVisibility.Auto });
            dialog.Content = panel;
            dialog.ShowDialog();
        }

        private static List<Record> Read(string path)
        {
            try {
                if (File.Exists(path) && new FileInfo(path).Length <= FileLimit) {
                    var history = Json.Deserialize<List<Record>>(File.ReadAllText(path, Encoding.UTF8));
                    if (history != null) {
                        history.RemoveAll(row => row == null || row.Started <= 0 || row.Started > DateTime.MaxValue.Ticks ||
                            row.LastRoute < 0 || row.LastRoute >= Routes.Length || row.Mapped < 0 || row.Mapped >= Mappings.Length ||
                            row.Tries < 0 || row.Tries > 4 || row.RttMs < 0 || row.RttMs > 600000 ||
                            row.MaxBufferMs < 0 || row.MaxBufferMs > 600000 || row.MaxLossTenths < 0 || row.MaxLossTenths > 1000 ||
                            row.Guards < 0 || row.Guards > 7 || row.MinBudgetKbps < 0 || row.MinBudgetKbps >= 80000 ||
                            row.Requested < 0 || row.Requested >= Rates.Length || row.Applied < 0 || row.Applied >= Rates.Length ||
                            row.Probe != null && !Checks.ContainsKey(row.Probe) ||
                            !ValidSizes(row.Bytes, row.RelayBytes));
                        if (history.Count > EntryLimit) history.RemoveRange(EntryLimit, history.Count - EntryLimit);
                        return history;
                    }
                }
            } catch (IOException) { }
            catch (UnauthorizedAccessException) { }
            catch (ArgumentException) { }
            catch (InvalidOperationException) { }
            return new List<Record>();
        }

        private static bool ReadSize(Dictionary<string, object> message, string key, out long value)
        {
            value = 0;
            object number;
            if (!message.TryGetValue(key, out number)) return key == "relayBytes";
            if (number is int) value = (int)number;
            else if (number is long) value = (long)number;
            else return false;
            return value >= 0 && value <= MaxBytes;
        }

        private static bool ValidSizes(long bytes, long relay)
        {
            return bytes > 0 && bytes <= MaxBytes && relay >= 0 && relay <= MaxBytes && relay <= 4 * bytes;
        }

        private static string Size(long bytes)
        {
            if (bytes < 1000) return bytes + " B";
            if (bytes < 1000000) return (bytes / 1000d).ToString("F1", CultureInfo.CurrentCulture) + " KB";
            if (bytes < 1000000000) return (bytes / 1000000d).ToString("F1", CultureInfo.CurrentCulture) + " MB";
            return (bytes / 1000000000d).ToString("F2", CultureInfo.CurrentCulture) + " GB";
        }
    }
}
