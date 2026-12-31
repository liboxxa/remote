using System;
using System.Collections.Generic;
using System.Linq;
using System.Text.RegularExpressions;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Shapes;
using System.Windows.Threading;

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private enum HomePage { Assist, All, Favorites, Device }
        private HomePage page;
        private string peerCode, originalName, temporaryCode;
        private readonly DispatcherTimer maskCode = new DispatcherTimer { Interval = TimeSpan.FromSeconds(20) };
        private static readonly Brush OnlineBrush = new SolidColorBrush(Color.FromRgb(25, 190, 101));
        private static readonly Brush OfflineBrush = new SolidColorBrush(Color.FromRgb(145, 155, 168));

        private static string FormatID(string code) { return code.Insert(6, " ").Insert(3, " "); }

        internal static string PartnerCode(string raw)
        {
            const string prefix = "remote://connect/";
            var value = raw.Trim();
            if (value.StartsWith(prefix, StringComparison.OrdinalIgnoreCase) ||
                value.StartsWith("romate://connect/", StringComparison.OrdinalIgnoreCase))
                value = value.Substring(prefix.Length);
            if (Regex.IsMatch(value, @"\A[1-9][0-9]{2} [0-9]{3} [0-9]{3}\z")) value = value.Replace(" ", "");
            return AliasDeviceCode.IsMatch(value) ? value : null;
        }

        private void WireHome()
        {
            Ui<Button>("Minimize").Click += delegate { window.WindowState = WindowState.Minimized; };
            Ui<Button>("HideHome").Click += delegate { window.Close(); };
            Ui<Button>("Maximize").Click += delegate {
                window.WindowState = window.WindowState == WindowState.Maximized ? WindowState.Normal : WindowState.Maximized;
            };
            window.StateChanged += delegate {
                bool full = window.WindowState == WindowState.Maximized;
                Ui<Grid>("Canvas").Margin = new Thickness(full ? 7 : 0);
                Ui<Button>("Maximize").Content = full ? "\uE923" : "\uE922";
            };
            Ui<Button>("HeaderDiagnostic").Click += delegate { OpenDiagnostic(); };
            Ui<Button>("AllDevices").Click += delegate { Navigate(HomePage.All); };
            Ui<Button>("FavoriteDevices").Click += delegate { Navigate(HomePage.Favorites); };
            Ui<Button>("StartAssist").Click += delegate { Navigate(HomePage.Assist); };
            Ui<Button>("ToggleDevices").Click += delegate { FoldGroup("MyDevices", "DeviceFold"); };
            Ui<Button>("ToggleAssist").Click += delegate { FoldGroup("Assistance", "AssistFold"); };
            Ui<Button>("ToggleReceiving").Click += delegate {
                if (running) {
                    if (Ui<TextBlock>("StateLabel").Text == "在线") StopShare();
                } else if (ReadyToGoOnline()) StartShare(null, null);
                else SetSetup(true);
            };
            maskCode.Tick += delegate { ConcealCode(); };
            window.Deactivated += delegate { ConcealCode(); };
            window.Closed += delegate { maskCode.Stop(); };
            Ui<Button>("ShowCode").Click += delegate {
                if (maskCode.IsEnabled || temporaryCode == null) { ConcealCode(); return; }
                Ui<TextBlock>("TemporaryPassword").Text = temporaryCode.Insert(8, " ").Insert(4, " ");
                SetEye(true);
                maskCode.Start();
            };
            var field = Ui<TextBox>("PartnerID");
            field.TextChanged += delegate {
                bool blank = field.Text.Length == 0;
                Ui<TextBlock>("PartnerHint").Visibility = blank ? Visibility.Visible : Visibility.Collapsed;
                Ui<Button>("ClearPartner").Visibility = blank ? Visibility.Collapsed : Visibility.Visible;
            };
            Ui<Button>("ClearPartner").Click += delegate { field.Clear(); field.Focus(); };
            Ui<Button>("ConnectPartner").Click += delegate { ConnectPartner(); };
            field.KeyDown += delegate(object sender, KeyEventArgs args) {
                if (args.Key == Key.Enter) { args.Handled = true; ConnectPartner(); }
            };
            Ui<Button>("ClearHistory").Click += delegate {
                if (MessageBox.Show(window, "清除本机最近连接记录？收藏和已保存的连接授权会保留。", "清除记录",
                    MessageBoxButton.OKCancel, MessageBoxImage.Question, MessageBoxResult.Cancel) != MessageBoxResult.OK) return;
                var prefix = CurrentOriginPrefix();
                SaveControllerDevices(controllerDevices.Where(k => !k.StartsWith(prefix, StringComparison.Ordinal)).ToList());
            };
            Ui<Button>("EnterDesktop").Click += delegate { if (peerCode != null) OpenController(peerCode); };
            Ui<Button>("PeerFavorite").Click += delegate { if (peerCode != null) ToggleFavorite(peerCode); };
            Ui<Button>("PeerRename").Click += delegate { if (peerCode != null) EditDeviceAlias(peerCode, originalName); };
            Ui<Button>("PeerWake").Click += delegate { if (peerCode != null) WakeSettings(peerCode); };
            Ui<Button>("LocalWake").Click += delegate { WakeSettings(null); };
            Ui<Button>("AddFavorite").Click += delegate { AddFavorite(); };
            Ui<Grid>("Canvas").SizeChanged += delegate(object sender, SizeChangedEventArgs args) {
                bool small = args.NewSize.Width < 830;
                foreach (var name in new[] { "AssistContent", "DeviceContent", "DeviceDetailContent" })
                    Ui<StackPanel>(name).Margin = small ? new Thickness(16, 12, 10, 0) : new Thickness(38, 20, 32, 0);
                Ui<TextBlock>("DeviceId").FontSize = Ui<TextBlock>("TemporaryPassword").FontSize = small ? 18 : 23;
                Ui<TextBlock>("LocalDeviceName").Visibility = small ? Visibility.Collapsed : Visibility.Visible;
            };
        }

        private void ConnectPartner()
        {
            var field = Ui<TextBox>("PartnerID");
            var code = PartnerCode(field.Text);
            if (code == null || code == deviceCode) {
                Detail(code == null ? "请输入九位设备 ID 或有效的邀请链接。" : "请选择另一台 Windows 设备。");
                field.Focus();
                field.SelectAll();
                return;
            }
            Detail("");
            OpenController(code);
        }

        private void ShowTemporaryPassword(string password)
        {
            temporaryCode = Regex.IsMatch(password, @"\A[0-9]{12}\z") ? password : null;
            Ui<Button>("ShowCode").IsEnabled = Ui<Button>("CopyTemporaryPassword").IsEnabled = temporaryCode != null;
            ConcealCode();
        }

        private void SetEye(bool shown)
        {
            var eye = Ui<Button>("ShowCode");
            eye.Content = shown ? "\uED1A" : "\uE890";
            eye.ToolTip = shown ? "隐藏验证码" : "显示验证码";
            AutomationProperties.SetName(eye, (string)eye.ToolTip);
        }

        private void ConcealCode()
        {
            maskCode.Stop();
            Ui<TextBlock>("TemporaryPassword").Text = temporaryCode == null ? "—" : "•••• •••• ••••";
            SetEye(false);
        }

        private void FoldGroup(string group, string icon)
        {
            var stack = Ui<StackPanel>(group);
            bool expanded = stack.Visibility != Visibility.Visible;
            stack.Visibility = expanded ? Visibility.Visible : Visibility.Collapsed;
            Ui<TextBlock>(icon).Text = expanded ? "\uE70E" : "\uE70D";
        }

        private void Navigate(HomePage next, string code = null)
        {
            page = next;
            peerCode = code;
            ConcealCode();
            UpdatePage();
            RenderDeviceRows();
            Ui<ScrollViewer>(page == HomePage.Assist ? "LocalDeviceScroll" :
                page == HomePage.Device ? "DeviceDetail" : "SavedDevices").ScrollToTop();
        }

        private void UpdateHomeStatus(string state)
        {
            if (wakeDialog != null && wakeDialog.IsVisible && state != "在线") wakeDialog.Close();
            bool online = state == "在线";
            Ui<Ellipse>("StateDot").Fill = online || state == "共享中" ? OnlineBrush :
                state == "离线" || state == "未共享" ? OfflineBrush : Brushes.DarkOrange;
            bool receiving = online || (running && !stopping);
            Ui<Border>("SwitchTrack").Background = receiving ? (Brush)window.FindResource("Accent") : OfflineBrush;
            Ui<Ellipse>("SwitchThumb").HorizontalAlignment = receiving ? HorizontalAlignment.Right : HorizontalAlignment.Left;
            var toggle = Ui<Button>("ToggleReceiving");
            toggle.IsEnabled = !running || (online && !stopping);
            toggle.ToolTip = receiving ? "暂停接收连接" : "恢复接收连接";
            AutomationProperties.SetHelpText(toggle, receiving ? "已开启" : "已关闭");
            if (!online) ConcealCode();
            UpdatePage();
        }

        private void UpdatePage()
        {
            bool setup = Ui<Border>("SetupPanel").Visibility == Visibility.Visible;
            bool busy = Ui<Border>("LivePanel").Visibility == Visibility.Visible;
            bool home = !setup && !busy;
            Ui<ScrollViewer>("LocalDeviceScroll").Visibility = home && page == HomePage.Assist ? Visibility.Visible : Visibility.Collapsed;
            Ui<ScrollViewer>("SavedDevices").Visibility = home && (page == HomePage.All || page == HomePage.Favorites) ? Visibility.Visible : Visibility.Collapsed;
            Ui<ScrollViewer>("DeviceDetail").Visibility = home && page == HomePage.Device ? Visibility.Visible : Visibility.Collapsed;
            Ui<StackPanel>("MyDevices").IsEnabled = Ui<StackPanel>("Assistance").IsEnabled = home;
            Ui<Button>("StartAssist").Tag = home && page == HomePage.Assist ? "selected" : null;
            Ui<Button>("AllDevices").Tag = home && page == HomePage.All ? "selected" : null;
            Ui<Button>("FavoriteDevices").Tag = home && page == HomePage.Favorites ? "selected" : null;
            Ui<TextBlock>("DevicesTitle").Text = page == HomePage.Favorites ? "收藏设备" : "全部设备";
            Ui<Button>("AddFavorite").Visibility = page == HomePage.Favorites ? Visibility.Visible : Visibility.Collapsed;
        }

        private string CurrentOriginPrefix()
        {
            return ControllerOrigin(Ui<TextBox>("SignalAddress").Text.Trim()) + "\n";
        }

        private void AddFavorite()
        {
            var prompt = new Window { Owner = window, Title = "添加收藏设备", Width = 374, SizeToContent = SizeToContent.Height,
                ResizeMode = ResizeMode.NoResize, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                FontFamily = window.FontFamily, FontSize = 14, ShowInTaskbar = false };
            var panel = new StackPanel { Margin = new Thickness(22) };
            var field = new TextBox { MaxLength = 63, MinHeight = 36, VerticalContentAlignment = VerticalAlignment.Center, Padding = new Thickness(8, 4, 8, 4) };
            AutomationProperties.SetName(field, "设备 ID 或邀请链接");
            var notice = new TextBlock { Margin = new Thickness(0, 6, 0, 10), TextWrapping = TextWrapping.Wrap };
            var buttons = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            var save = new Button { Content = "添加", IsDefault = true, Padding = new Thickness(15, 6, 15, 6) };
            buttons.Children.Add(new Button { Content = "取消", IsCancel = true, Padding = save.Padding, Margin = new Thickness(0, 0, 10, 0) });
            buttons.Children.Add(save);
            save.Click += delegate {
                var code = PartnerCode(field.Text);
                if (code == null || code == deviceCode) { notice.Text = "请填写其他设备的九位 ID。"; return; }
                if (favorites.Contains(CurrentOriginPrefix() + code)) { notice.Text = "这台设备已经在收藏中。"; return; }
                if (ToggleFavorite(code)) prompt.DialogResult = true;
                else notice.Text = "收藏未保存，请检查信令配置、收藏数量和存储空间。";
            };
            panel.Children.Add(new TextBlock { Text = "设备 ID 或邀请链接", Margin = new Thickness(0, 0, 0, 9) });
            panel.Children.Add(field);
            panel.Children.Add(notice);
            panel.Children.Add(buttons);
            prompt.Content = panel;
            prompt.Loaded += delegate { field.Focus(); };
            prompt.ShowDialog();
        }

        private bool ToggleFavorite(string code)
        {
            var prefix = CurrentOriginPrefix();
            if (!AliasDeviceCode.IsMatch(code) || code == deviceCode || prefix.Length <= 1 || prefix.Length > 513) {
                Detail("请先配置连接服务。");
                return false;
            }
            var next = new List<string>(favorites);
            if (!next.Remove(prefix + code)) {
                if (next.Count >= 64) { Detail("最多可收藏 64 台设备。"); return false; }
                next.Insert(0, prefix + code);
            }
            if (!SaveDeviceKeys(FavoritePath, next)) return false;
            favorites = next;
            RenderDeviceRows();
            return true;
        }

        private Button SmallAction(string text, Action click, string label = null)
        {
            var b = new Button { Content = text, MinHeight = 32, Padding = new Thickness(10, 3, 10, 3),
                Margin = new Thickness(6, 0, 0, 0), VerticalAlignment = VerticalAlignment.Center };
            if (label != null) { AutomationProperties.SetName(b, label); b.ToolTip = label; }
            b.Click += delegate { click(); };
            DockPanel.SetDock(b, Dock.Right);
            return b;
        }

        private Button Star(string code, bool saved)
        {
            string label = saved ? "取消收藏" : "收藏设备";
            var star = SmallAction(saved ? "\uE735" : "\uE734", () => ToggleFavorite(code), label);
            star.Style = (Style)window.FindResource("Glyph");
            star.Padding = new Thickness(3);
            star.Margin = new Thickness(0);
            star.Foreground = (Brush)window.FindResource(saved ? "Accent" : "Muted");
            return star;
        }

        private void RenderHistory(string prefix)
        {
            var recent = Ui<WrapPanel>("RecentRows");
            recent.Children.Clear();
            foreach (var key in controllerDevices.Where(k => k.StartsWith(prefix, StringComparison.Ordinal)).Take(8)) {
                var code = key.Substring(prefix.Length);
                var group = new StackPanel { Orientation = Orientation.Horizontal };
                group.Children.Add(Star(code, favorites.Contains(key)));
                var connect = SmallAction(code, () => OpenController(code), "连接 " + code);
                connect.Style = (Style)window.FindResource("Plain");
                connect.Margin = connect.Padding = new Thickness(0);
                connect.FontSize = 13;
                group.Children.Add(connect);
                var clear = SmallAction("\uE711", () => SaveControllerDevices(controllerDevices.Where(k => k != key).ToList()), "移除记录 " + code);
                clear.Style = (Style)window.FindResource("Glyph");
                clear.Margin = clear.Padding = new Thickness(0);
                clear.FontSize = 11;
                group.Children.Add(clear);
                recent.Children.Add(new Border { Child = group, BorderBrush = (Brush)window.FindResource("CardEdge"),
                    BorderThickness = new Thickness(1), CornerRadius = new CornerRadius(4), Margin = new Thickness(0, 0, 9, 8) });
            }
            bool empty = recent.Children.Count == 0;
            Ui<TextBlock>("EmptyHistory").Visibility = empty ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("ClearHistory").Visibility = empty ? Visibility.Collapsed : Visibility.Visible;
        }


        private void RenderDeviceRows()
        {
            var rows = Ui<StackPanel>("DeviceRows");
            var nav = Ui<StackPanel>("NavDevices");
            rows.Children.Clear();
            nav.Children.Clear();
            string prefix = CurrentOriginPrefix();
            RenderHistory(prefix);
            bool found = false;
            foreach (var entry in ControllerRows()) {
                var code = Text(entry, "code");
                if (!AliasDeviceCode.IsMatch(code) || code == deviceCode) continue;
                string original = Text(entry, "name");
                if (original.Length == 0) original = "Windows";
                string label = DisplayDeviceName(code, original);
                bool starred = favorites.Contains(prefix + code);
                bool online = Flag(entry, "online");
                bool saved = Flag(entry, "saved");
                string state = online ? "在线" : saved ? "待连接" : "离线";
                if (nav.Children.Count < 6 || code == peerCode) {
                    var line = new DockPanel();
                    line.Children.Add(new Ellipse { Width = 7, Height = 7, Fill = online ? OnlineBrush : OfflineBrush,
                        Margin = new Thickness(0, 0, 8, 0) });
                    line.Children.Add(DeviceIcon(21));
                    line.Children.Add(new TextBlock { Text = label, TextWrapping = TextWrapping.NoWrap,
                        TextTrimming = TextTrimming.CharacterEllipsis, VerticalAlignment = VerticalAlignment.Center });
                    var link = new Button { Content = line, Style = (Style)window.FindResource("Rail"),
                        Padding = new Thickness(21, 4, 8, 4), Tag = peerCode == code ? "selected" : null };
                    AutomationProperties.SetName(link, label + " · " + state);
                    link.Click += delegate { Navigate(HomePage.Device, code); };
                    nav.Children.Add(link);
                }
                if (code == peerCode) {
                    found = true;
                    originalName = original;
                    Ui<TextBlock>("PeerName").Text = label;
                    Ui<TextBlock>("PeerID").Text = FormatID(code);
                    Ui<Ellipse>("PeerLight").Fill = online ? OnlineBrush : OfflineBrush;
                    Ui<TextBlock>("PeerStatus").Text = state;
                    Ui<Button>("EnterDesktop").IsEnabled = online || saved;
                    Ui<Button>("PeerFavorite").Content = starred ? "取消收藏" : "收藏设备";
                    Ui<Button>("PeerRename").IsEnabled = deviceCode != null;
                    Ui<Button>("PeerWake").IsEnabled = deviceCode != null;
                }
                if (page == HomePage.Favorites && !starred) continue;
                var row = new DockPanel();
                var rename = SmallAction("重命名", () => EditDeviceAlias(code, original), "重命名设备 · " + label);
                rename.IsEnabled = deviceCode != null;
                row.Children.Add(rename);
                var connect = SmallAction("连接", () => OpenController(code), "连接 " + code);
                connect.IsEnabled = online || saved;
                row.Children.Add(connect);
                row.Children.Add(Star(code, starred));
                row.Children.Add(DeviceIcon(32));
                var item = new StackPanel();
                item.Children.Add(new TextBlock { Text = label, FontWeight = FontWeights.SemiBold,
                    TextTrimming = TextTrimming.CharacterEllipsis, TextWrapping = TextWrapping.NoWrap });
                item.Children.Add(new TextBlock { Text = code + "  ·  " + state, TextWrapping = TextWrapping.NoWrap,
                    Foreground = (Brush)window.FindResource("Muted"), FontSize = 12, Margin = new Thickness(0, 3, 0, 0) });
                item.Cursor = Cursors.Hand;
                item.MouseLeftButtonUp += delegate { Navigate(HomePage.Device, code); };
                row.Children.Add(item);
                rows.Children.Add(new Border { Child = row, Style = (Style)window.FindResource("SectionCard"),
                    Padding = new Thickness(14, 10, 12, 10), Margin = new Thickness(0, 0, 0, 6) });
            }
            if (page == HomePage.Device && !found) {
                page = HomePage.All;
                peerCode = null;
                UpdatePage();
            }
            Ui<TextBlock>("EmptyDevices").Text = page == HomePage.Favorites ? "暂无收藏设备" : "暂无其他设备";
            Ui<TextBlock>("EmptyDevices").Visibility = rows.Children.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
        }

        private static Border DeviceIcon(int size)
        {
            return new Border { CornerRadius = new CornerRadius(4), Width = size, Height = size, Margin = new Thickness(0, 0, 11, 0),
                VerticalAlignment = VerticalAlignment.Center,
                Background = new LinearGradientBrush(Color.FromRgb(50, 111, 245), Color.FromRgb(74, 162, 255), 60),
                Child = new TextBlock { Text = "\uE7F4", FontFamily = new FontFamily("Segoe MDL2 Assets"), FontSize = size * 0.65,
                    HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center, Foreground = Brushes.White } };
        }
    }
}
