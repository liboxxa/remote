using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Text;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;

namespace Romate.Desktop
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

        public sealed class Record
        {
            public long Started { get; set; }
            public long Bytes { get; set; }
            public long RelayBytes { get; set; }
            public bool Sharing { get; set; }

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
                entries.Children.Add(new TextBlock { Text = time + " · " + (row.Sharing ? "被控" : "控制") + "\n" + row.Summary(),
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
