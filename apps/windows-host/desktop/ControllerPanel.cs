using System;
using System.Diagnostics;
using System.Text.RegularExpressions;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;

namespace Remote.Desktop
{
    internal sealed partial class ControllerWindow
    {
        private readonly Button fullScreen = new Button { Content = "全屏", IsEnabled = false, ToolTip = "切换全屏  Ctrl+Alt+F" };
        private readonly ComboBox displayChoice = new ComboBox { MinHeight = 32, SelectedValuePath = "Tag",
            VerticalContentAlignment = VerticalAlignment.Center };
        private readonly StackPanel limitPanel = new StackPanel { Visibility = Visibility.Collapsed };
        private readonly TextBlock limitHint = new TextBlock { TextWrapping = TextWrapping.Wrap, FontSize = 12,
            Foreground = Brushes.SlateGray, Margin = new Thickness(0, 5, 0, 0) };
        private readonly TextBox limitInput = new TextBox { MaxLength = 6, MinHeight = 30,
            ToolTip = "视频码率上限，单位 kbps。留空或输入 0 取消限制。" };
        private readonly Button applyLimit = new Button { Content = "应用", Margin = new Thickness(6, 0, 0, 0),
            Padding = new Thickness(12, 4, 12, 4) };
        private int maximumKbps;
        private readonly CheckBox viewOnly = new CheckBox { Content = "仅观看", VerticalAlignment = VerticalAlignment.Center };
        private readonly CheckBox color = new CheckBox { Content = "真彩 4:4:4", Visibility = Visibility.Collapsed,
            ToolTip = "保留彩色文字和细线的色彩细节。需要更多带宽和解码资源，4K 下最高 120 FPS。",
            Margin = new Thickness(0, 12, 0, 2) };
        private bool usingColor;
        private readonly CheckBox av1 = new CheckBox { Content = "AV1 高效编码", Visibility = Visibility.Collapsed,
            ToolTip = "文字和细节优先，最高 60 FPS。开启后关闭真彩和 H.265。解码失败时自动恢复 H.264。",
            Margin = new Thickness(0, 12, 0, 2) };
        private readonly CheckBox hevc = new CheckBox { Content = "H.265 高效编码", Visibility = Visibility.Collapsed,
            ToolTip = "使用 HEVC Main，最高 60 FPS。开启后关闭真彩和 AV1。解码失败时自动恢复 H.264。",
            Margin = new Thickness(0, 12, 0, 2) };
        private bool usingAV1, usingHEVC;
        private readonly Button desktopAction = new Button { Content = "显示桌面", ToolTip = "Win+D" };
        private readonly Button taskAction = new Button { Content = "任务视图", ToolTip = "Win+Tab" };
        private readonly Button routeButton = new Button { Content = "切换线路", Visibility = Visibility.Collapsed,
            Padding = new Thickness(8, 6, 8, 6), Margin = new Thickness(0, 10, 0, 0),
            ToolTip = "本次连接内重新选路，切换期间会短暂暂停控制。连接状态显示实际线路。" };
        private readonly TextBlock sessionTime = new TextBlock { VerticalAlignment = VerticalAlignment.Center,
            Foreground = Brushes.SlateGray, FontSize = 13 };
        private readonly TextBlock details = new TextBlock { Foreground = Brushes.DarkSlateGray,
            LineHeight = 23, TextWrapping = TextWrapping.Wrap, FontSize = 13 };
        private readonly Stopwatch elapsed = new Stopwatch();
        private bool hostControl, shortcutsSupported, syncingDisplays, fullscreen;
        private WindowState previousWindowState;
        private ResizeMode previousResizeMode;

        private static TextBlock Caption(string value)
        {
            return new TextBlock { Text = value, FontWeight = FontWeights.SemiBold, FontSize = 15,
                Margin = new Thickness(0, 16, 0, 8), Foreground = new SolidColorBrush(Color.FromRgb(22, 34, 52)) };
        }

        private readonly StackPanel desktopOptions = new StackPanel();

        private StackPanel BuildControlCenter(DockPanel root, Window owner)
        {
            foreach (Type type in new[] { typeof(Button), typeof(PasswordBox), typeof(TextBox), typeof(CheckBox) }) {
                var style = owner.TryFindResource(type) as Style;
                if (style != null) Resources[type] = style;
            }
            UseLayoutRounding = true;
            var accent = new SolidColorBrush(Color.FromRgb(49, 110, 232));
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            var bar = new DockPanel { Margin = new Thickness(14, 8, 14, 8) };
            DockPanel.SetDock(bar, Dock.Top);
            DockPanel.SetDock(actions, Dock.Right);
            bar.Children.Add(actions);
            sessionTime.Margin = new Thickness(0, 0, 10, 0);
            actions.Children.Add(sessionTime);
            settings.Background = accent;
            settings.Foreground = Brushes.White;
            settings.BorderThickness = new Thickness(0);
            settings.Cursor = Cursors.Hand;
            disconnect.Foreground = new SolidColorBrush(Color.FromRgb(192, 52, 56));
            fullScreen.Padding = disconnect.Padding;
            foreach (FrameworkElement button in new FrameworkElement[] { settings, fullScreen, disconnect }) {
                button.Margin = new Thickness(6, 0, 0, 0);
                button.MinHeight = 34;
                actions.Children.Add(button);
            }
            var indicators = new StackPanel { VerticalAlignment = VerticalAlignment.Center };
            status.Foreground = new SolidColorBrush(Color.FromRgb(15, 27, 45));
            trafficStatus.FontSize = 12;
            trafficStatus.Foreground = Brushes.SlateGray;
            indicators.Children.Add(status);
            indicators.Children.Add(trafficStatus);
            bar.Children.Add(indicators);
            root.Children.Add(bar);
            BuildScreenBar(root);
            BuildMiniBar(root, bar);

            // WebView2 is a child HWND. Dock controls beside it so transitions
            // cannot overlay native controls with a live remote hit target.
            var sidebar = new StackPanel { Margin = new Thickness(18, 13, 16, 18) };
            var scroller = new ScrollViewer { Content = sidebar, Visibility = Visibility.Collapsed,
                Width = 282, Background = Brushes.White,
                VerticalScrollBarVisibility = ScrollBarVisibility.Auto, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
            DockPanel.SetDock(scroller, Dock.Right);
            root.Children.Add(scroller);
            var title = new DockPanel();
            var close = new Button { Content = "\uE711", FontFamily = new FontFamily("Segoe MDL2 Assets"),
                Padding = new Thickness(7), ToolTip = "收起控制中心", BorderThickness = new Thickness(0) };
            System.Windows.Automation.AutomationProperties.SetName(close, "收起控制中心");
            DockPanel.SetDock(close, Dock.Right);
            close.Click += delegate { settings.IsChecked = false; };
            title.Children.Add(close);
            title.Children.Add(new TextBlock { Text = "控制中心", FontSize = 20, VerticalAlignment = VerticalAlignment.Center,
                FontWeight = FontWeights.SemiBold });
            sidebar.Children.Add(title);
            sidebar.Children.Add(desktopOptions);
            desktopOptions.Children.Add(Caption("显示与画质"));
            System.Windows.Automation.AutomationProperties.SetName(displayChoice, "显示器");
            displayChoice.Visibility = Visibility.Collapsed;
            displayChoice.SelectionChanged += delegate(object sender, SelectionChangedEventArgs args) {
                if (!syncingDisplays && sharing && displayChoice.IsEnabled && args.AddedItems.Count == 1) {
                    SelectScreen((string)((ComboBoxItem)args.AddedItems[0]).Tag);
                }
            };
            desktopOptions.Children.Add(displayChoice);
            settings.Checked += delegate {
                if (sharing) Post("release", null);
                scroller.Visibility = Visibility.Visible;
            };
            settings.Unchecked += delegate {
                scroller.Visibility = Visibility.Collapsed;
                if (sharing) browser.Focus();
            };
            fullScreen.Click += delegate { ToggleFullScreen(); };
            PreviewKeyDown += LocalKeyDown;
            SizeChanged += delegate {
                sessionTime.Visibility = ActualWidth >= 720 ? Visibility.Visible : Visibility.Collapsed;
                scroller.Width = Math.Min(282, Math.Max(221, ActualWidth * 0.4));
            };
            Deactivated += delegate {
                if (sharing) Post("release", null);
                if (multiple) ClipboardPreference();
            };
            Activated += delegate { if (multiple) ClipboardPreference(); };
            return sidebar;
        }

        private void AddSessionTools(StackPanel windowTools)
        {
            var sidebar = desktopOptions;
            var row = new DockPanel();
            DockPanel.SetDock(applyLimit, Dock.Right);
            row.Children.Add(applyLimit);
            System.Windows.Automation.AutomationProperties.SetName(limitInput, "视频码率上限（kbps）");
            row.Children.Add(limitInput);
            limitPanel.Children.Add(Caption("码率上限（kbps）"));
            limitPanel.Children.Add(row);
            limitPanel.Children.Add(limitHint);
            sidebar.Children.Add(limitPanel);
            sidebar.Children.Add(hevc);
            hevc.Click += delegate {
                hevc.IsChecked = usingHEVC;
                if (!sharing || PreviewOnly || !hevc.IsEnabled) return;
                hevc.IsEnabled = false;
                status.Text = usingHEVC ? "正在恢复 H.264…" : "正在切换到 H.265…";
                Post("hevc", !usingHEVC);
            };
            sidebar.Children.Add(av1);
            av1.Click += delegate {
                av1.IsChecked = usingAV1;
                if (!sharing || PreviewOnly || !av1.IsEnabled) return;
                av1.IsEnabled = false;
                status.Text = usingAV1 ? "正在恢复 H.264…" : "正在切换到 AV1…";
                Post("av1", !usingAV1);
            };
            sidebar.Children.Add(color);
            color.Click += delegate {
                if (!sharing || PreviewOnly || !color.IsEnabled) { color.IsChecked = usingColor; return; }
                color.IsEnabled = false;
                color.IsChecked = usingColor;
                status.Text = "正在切换色彩模式…";
                Post("color", !usingColor);
            };
            applyLimit.Click += delegate { ApplyVideoLimit(); };
            limitInput.KeyDown += delegate(object sender, KeyEventArgs e) {
                if (e.Key == Key.Enter) { e.Handled = true; ApplyVideoLimit(); }
            };
            sidebar.Children.Add(Caption("操作"));
            foreach (var option in new[] { viewOnly, sync }) {
                option.Margin = new Thickness(0, 5, 0, 6);
                sidebar.Children.Add(option);
            }
            sidebar.Children.Add(privacy);
            var shortcuts = new System.Windows.Controls.Primitives.UniformGrid { Columns = 2 };
            foreach (var button in new[] { desktopAction, taskAction }) {
                button.Margin = new Thickness(0, 10, 4, 0);
                button.Padding = new Thickness(5, 7, 5, 7);
                shortcuts.Children.Add(button);
            }
            sidebar.Children.Add(shortcuts);
            var keys = new Button { Content = "功能快捷键", Padding = new Thickness(4, 7, 4, 7), Margin = new Thickness(0, 8, 0, 0) };
            keys.Click += delegate { ControllerKeys.Edit(this, profile); };
            sidebar.Children.Add(keys);
            viewOnly.Checked += delegate { ChangeLocalControl(false); };
            viewOnly.Unchecked += delegate { ChangeLocalControl(true); };
            desktopAction.Click += delegate { SendDesktopAction("desktop"); };
            taskAction.Click += delegate { SendDesktopAction("windows"); };
            AddFileTools(sidebar);
            sidebar = windowTools;
            // Phone viewers have no desktop controls. The same audio
            // switch is available only after the sender has opted in.
            sound.Margin = new Thickness(0, 16, 0, 6);
            sidebar.Children.Add(sound);
            sidebar.Children.Add(Caption("窗口"));
            sidebar.Children.Add(mini);
            sidebar.Children.Add(tile);
            sidebar.Children.Add(Caption("连接诊断"));
            sidebar.Children.Add(details);
            sidebar.Children.Add(routeButton);
            routeButton.Click += delegate {
                if (!sharing || routeButton.ContextMenu == null) return;
                routeButton.ContextMenu.PlacementTarget = routeButton;
                routeButton.ContextMenu.Placement = System.Windows.Controls.Primitives.PlacementMode.Bottom;
                routeButton.ContextMenu.IsOpen = true;
            };
            var history = new Button { Content = "流量记录", Padding = disconnect.Padding, Margin = new Thickness(0, 10, 0, 0) };
            history.Click += delegate { TrafficHistory.Show(this, profile); };
            sidebar.Children.Add(history);
            UpdateControlTools();
        }

        private void ChangeLocalControl(bool enabled)
        {
            if (sharing) Post("local-control", enabled && !PreviewOnly);
            UpdateControlTools();
        }

        private void ApplyVideoLimit()
        {
            if (!sharing || maximumKbps == 0) return;
            int value;
            string text = limitInput.Text.Trim();
            if (!Int32.TryParse(text == "" ? "0" : text, out value) || value < 0 || value > maximumKbps ||
                value % (value > 16000 ? 1000 : 250) != 0) {
                limitHint.Text = "最高 " + maximumKbps + "。请输入 250 的倍数，超过 16000 时请输入 1000 的倍数。";
                return;
            }
            Post("video-limit", value);
        }

        private void SyncVideoLimit(int value, int maximum)
        {
            if (maximum < 0 || maximum > 500000 || maximum % 1000 != 0 || value < 0 || value > maximum ||
                value % (value > 16000 ? 1000 : 250) != 0) return;
            maximumKbps = maximum;
            limitInput.Text = value == 0 ? "" : value.ToString();
            limitHint.Text = (value == 0 ? "未限制" : "已限制至 " + value) + "  ·  本次最高 " + maximum + "，留空取消";
            if (maximum > 80000) limitHint.Text += "\n高码率需原始分辨率、最高画质和稳定的高速网络。";
            limitPanel.Visibility = maximum == 0 ? Visibility.Collapsed : Visibility.Visible;
        }

        private void SyncRoutes(string options)
        {
            if (routeButton.ContextMenu != null) routeButton.ContextMenu.IsOpen = false;
            routeButton.ContextMenu = null;
            routeButton.Visibility = Visibility.Collapsed;
            if (options != "u" && options != "t" && options != "ut") return;
            var menu = new ContextMenu();
            int attempt = generation;
            foreach (var type in "a" + options) {
                var route = type == 'u' ? "udp" : type == 't' ? "tcp" : "auto";
                var item = new MenuItem { Header = type == 'u' ? "中继 UDP" : type == 't' ? "中继 TCP" : "自动（直连优先）" };
                item.Click += delegate {
                    if (attempt != generation || !sharing || routeButton.ContextMenu != menu) return;
                    Post("route", route);
                };
                menu.Items.Add(item);
            }
            routeButton.ContextMenu = menu;
            routeButton.Visibility = Visibility.Visible;
        }

        private void UpdateControlTools()
        {
            bool active = sharing && hostControl && viewOnly.IsChecked != true && !PreviewOnly;
            viewOnly.Visibility = hostControl || viewOnly.IsChecked == true ? Visibility.Visible : Visibility.Collapsed;
            viewOnly.IsEnabled = sharing && hostControl;
            desktopAction.Visibility = taskAction.Visibility =
                active && shortcutsSupported ? Visibility.Visible : Visibility.Collapsed;
            privacy.Visibility = active && privacyState.Length != 0 ? Visibility.Visible : Visibility.Collapsed;
        }

        private void SendDesktopAction(string action)
        {
            if (!sharing || !hostControl || !shortcutsSupported || viewOnly.IsChecked == true || PreviewOnly) return;
            Post("shortcut", action);
            settings.IsChecked = false;
        }

        private void SyncDisplays(string active, string list)
        {
            if (list.Length > 640) return;
            var rows = list.Split('/');
            if (rows.Length > 16) return;
            var items = new System.Collections.Generic.Dictionary<string, string>();
            foreach (var row in rows) {
                var match = Regex.Match(row, @"\ADISPLAY([0-9]{1,4}),([0-9]{1,5}),([0-9]{1,5}),(true|false)\z");
                if (!match.Success) return;
                var name = "DISPLAY" + match.Groups[1].Value;
                if (items.ContainsKey(name)) return;
                items[name] = "显示器 " + match.Groups[1].Value + "   " + match.Groups[2].Value + "×" + match.Groups[3].Value +
                    (match.Groups[4].Value == "true" ? " · 主屏" : "");
            }
            if (!items.ContainsKey(active)) return;
            syncingDisplays = true;
            try {
                displayChoice.Items.Clear();
                foreach (var item in items)
                    displayChoice.Items.Add(new ComboBoxItem { Content = item.Value, Tag = item.Key });
                displayChoice.SelectedValue = active;
                displayChoice.Visibility = Visibility.Visible;
                displayChoice.IsEnabled = items.Count > 1;
            } finally { syncingDisplays = false; }
            DrawScreenTabs(active, items);
        }

        private void ToggleFullScreen()
        {
            if (PreviewOnly) return;
            if (ended || (!sharing && !fullscreen)) return;
            Post("release", null);
            fullscreen = !fullscreen;
            if (fullscreen) {
                previousWindowState = WindowState;
                previousResizeMode = ResizeMode;
                WindowState = WindowState.Normal;
                WindowStyle = WindowStyle.None;
                ResizeMode = ResizeMode.NoResize;
                WindowState = WindowState.Maximized;
            } else {
                WindowState = WindowState.Normal;
                WindowStyle = WindowStyle.SingleBorderWindow;
                ResizeMode = previousResizeMode;
                WindowState = previousWindowState;
            }
            fullScreen.Content = fullscreen ? "退出全屏" : "全屏";
            if (sharing) browser.Focus();
        }

        private void ResetControlCenter()
        {
            if (miniature && !ended) ToggleMini();
            mini.IsEnabled = false;
            SyncVideoLimit(0, 0);
            ChangeFileEpoch("");
            if (fullscreen && !ended) ToggleFullScreen();
            elapsed.Reset();
            sessionTime.Text = details.Text = "";
            fullScreen.IsEnabled = false;
            hostControl = shortcutsSupported = false;
            viewOnly.IsChecked = false;
            usingColor = false;
            color.IsChecked = false;
            color.Visibility = Visibility.Collapsed;
            usingAV1 = false;
            av1.IsChecked = false;
            av1.Visibility = Visibility.Collapsed;
            usingHEVC = false;
            hevc.IsChecked = false;
            hevc.Visibility = Visibility.Collapsed;
            CloseSecondary();
            displayTimeout.Stop();
            canPreview = switchingScreen = false;
            activeDisplay = null;
            screenTabs.Children.Clear();
            screenBar.Visibility = Visibility.Collapsed;
            displayChoice.Items.Clear();
            displayChoice.Visibility = Visibility.Collapsed;
            SyncRoutes("");
            UpdateControlTools();
        }
    }
}
