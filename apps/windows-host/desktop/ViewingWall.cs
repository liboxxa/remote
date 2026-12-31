using System;
using System.Collections.Generic;
using System.Linq;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Data;
using System.Windows.Media;
using System.Windows.Threading;

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private ViewingWall viewingWall;

        private void OpenViewingWall()
        {
            if (exitRequested || pendingInstall != null) return;
            if (viewingWall == null) {
                var wall = new ViewingWall(window, () => controllerWindows.ToArray(), AddWallDevices);
                viewingWall = wall;
                wall.Closed += delegate { viewingWall = null; };
                wall.Show();
                wall.IncludeAll();
            } else {
                if (viewingWall.WindowState == WindowState.Minimized) viewingWall.WindowState = WindowState.Normal;
                viewingWall.Activate();
            }
        }

        private void AddWallDevices(ContextMenu menu)
        {
            string prefix = CurrentOriginPrefix();
            var saved = new MenuItem { Header = "收藏设备" };
            menu.Items.Add(saved);
            foreach (var row in ControllerRows()) {
                string code = Text(row, "code");
                if (!AliasDeviceCode.IsMatch(code) || deviceCode == code) continue;
                var choice = new MenuItem { Header = DisplayDeviceName(code, Text(row, "name")) + "  ·  " + FormatID(code) };
                choice.Click += delegate { OpenController(code, viewingWall); };
                if (favorites.Contains(prefix + code)) saved.Items.Add(choice);
                else menu.Items.Add(choice);
            }
            saved.IsEnabled = saved.Items.Count > 0;
            menu.Items.Add(new Separator());
            var partner = new MenuItem { Header = "输入设备 ID 或邀请链接…" };
            partner.Click += delegate { OpenController(null, viewingWall); };
            menu.Items.Add(partner);
        }
    }

    internal sealed partial class ControllerWindow
    {
        private ViewingWall wall;
        private Grid homePanel;
        private bool wallSound;
        internal bool PreviewOnly { get { return miniature || wall != null; } }
        internal string RemoteCode { get { return targetCode; } }

        // Move the existing decoder. No second offer, password or screenshot.
        internal bool JoinWall(ViewingWall target, DockPanel panel, TextBlock info)
        {
            if (!sharing || ended || closingBrowser || FileBusy || wall != null || !(browser.Parent is Grid))
                return false;
            if (fullscreen) ToggleFullScreen();
            if (miniature) ToggleMini();
            settings.IsChecked = false;
            wall = target;
            CloseSecondary();
            UpdateScreens();
            Post("release", null);
            ChangeLocalControl(false);
            ClipboardPreference();
            wallSound = sound.IsChecked == true;
            sound.IsChecked = false;
            browser.IsHitTestVisible = false;
            browser.Focusable = false;
            info.SetBinding(TextBlock.TextProperty, new Binding("Text") { Source = status });
            homePanel = (Grid)browser.Parent;
            homePanel.Children.Remove(browser);
            panel.Children.Add(browser);
            Hide();
            return true;
        }

        internal void LeaveWall(bool resume, bool show)
        {
            if (wall == null) return;
            wall = null;
            UpdateScreens();
            var parent = browser.Parent as Panel;
            if (parent != null) parent.Children.Remove(browser);
            if (ended) return;
            homePanel.Children.Insert(0, browser);
            homePanel = null;
            browser.IsHitTestVisible = browser.Focusable = true;
            if (!show) return;
            // Closing the entire wall leaves every session in viewing mode.
            // Only explicitly entering one desktop restores that window's preferences.
            if (!resume) viewOnly.IsChecked = true;
            if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
            Show();
            ChangeLocalControl(resume && viewOnly.IsChecked != true);
            ClipboardPreference();
            if (resume && wallSound && sound.IsEnabled) sound.IsChecked = true;
            if (resume) { Activate(); browser.Focus(); }
        }
    }

    internal sealed class ViewingWall : Window
    {
        private readonly Func<ControllerWindow[]> controllers;
        private readonly Grid grid = new Grid();
        private readonly TextBlock empty = new TextBlock {
            Text = "还没有可查看的设备\n添加设备并分别完成授权，或加入已连接的窗口。",
            FontSize = 16, Foreground = Brushes.DimGray, TextAlignment = TextAlignment.Center,
            HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center
        };
        private readonly TextBlock note = new TextBlock { FontSize = 13, Foreground = Brushes.DimGray,
            Margin = new Thickness(10, 6, 8, 2), TextWrapping = TextWrapping.Wrap };
        private readonly ComboBox patrol = new ComboBox { MinWidth = 110, SelectedIndex = 0, VerticalContentAlignment = VerticalAlignment.Center };
        private readonly List<ControllerWindow> members = new List<ControllerWindow>();
        private readonly DispatcherTimer timer = new DispatcherTimer();
        private int index;
        private bool exiting;
        internal int Count { get { return members.Count; } }

        private static Button Tool(Window theme, string caption, Action click)
        {
            var button = new Button { Content = caption, MinHeight = 30, Padding = new Thickness(12, 5, 12, 5),
                Margin = new Thickness(5, 0, 5, 0), Style = theme.TryFindResource("Plain") as Style };
            button.Click += delegate { click(); };
            return button;
        }

        internal ViewingWall(Window theme, Func<ControllerWindow[]> sessions, Action<ContextMenu> devices)
        {
            controllers = sessions;
            Title = "Remote · 屏幕墙";
            Width = 1080; Height = 700; MinWidth = 712; MinHeight = 410;
            WindowStartupLocation = WindowStartupLocation.CenterScreen;
            FontFamily = theme.FontFamily; FontSize = 14;
            Background = new SolidColorBrush(Color.FromRgb(243, 246, 250));
            var root = new DockPanel { Margin = new Thickness(14) };
            var bar = new DockPanel { Margin = new Thickness(6, 4, 6, 11), LastChildFill = false };
            bar.Children.Add(new TextBlock { Text = "屏幕墙", FontSize = 22, FontWeight = FontWeights.SemiBold,
                Margin = new Thickness(0, 0, 18, 0), VerticalAlignment = VerticalAlignment.Center });
            Button add = null;
            add = Tool(theme, "添加设备", delegate {
                var menu = new ContextMenu { PlacementTarget = add, Placement = PlacementMode.Bottom };
                devices(menu);
                menu.IsOpen = true;
            });
            add.Style = theme.TryFindResource("Primary") as Style;
            bar.Children.Add(add);
            bar.Children.Add(Tool(theme, "加入已连接", IncludeAll));
            var stop = Tool(theme, "全部断开", StopAll);
            stop.Foreground = Brushes.Firebrick;
            DockPanel.SetDock(stop, Dock.Right);
            bar.Children.Add(stop);
            foreach (string option in new[] { "平铺查看", "5 秒巡查", "15 秒巡查", "30 秒巡查", "60 秒巡查" })
                patrol.Items.Add(option);
            patrol.SelectedIndex = 0;
            System.Windows.Automation.AutomationProperties.SetName(patrol, "查看方式");
            patrol.SelectionChanged += delegate { index = 0; ArrangeTiles(); };
            timer.Tick += delegate { index++; ArrangeTiles(); };
            DockPanel.SetDock(patrol, Dock.Right);
            bar.Children.Add(patrol);
            DockPanel.SetDock(bar, Dock.Top);
            root.Children.Add(bar);
            DockPanel.SetDock(note, Dock.Bottom);
            root.Children.Add(note);
            var surface = new Grid();
            surface.Children.Add(grid);
            surface.Children.Add(empty);
            root.Children.Add(surface);
            Content = root;
            Closed += delegate {
                foreach (var member in members.ToArray()) Remove(member, false, !exiting);
                timer.Stop();
            };
            ArrangeTiles();
        }

        internal void IncludeAll()
        {
            foreach (var current in controllers()) Include(current);
        }

        internal bool Include(ControllerWindow current)
        {
            if (!IsVisible) return false;
            if (members.Contains(current)) { index = members.IndexOf(current); ArrangeTiles(); Activate(); return true; }
            var box = new DockPanel();
            var title = new DockPanel { Margin = new Thickness(10, 7, 7, 7) };
            var detach = Tool(this, "进入", () => Restore(current));
            var stop = Tool(this, "断开", () => current.Close());
            stop.Foreground = Brushes.Firebrick;
            DockPanel.SetDock(stop, Dock.Right); title.Children.Add(stop);
            DockPanel.SetDock(detach, Dock.Right); title.Children.Add(detach);
            title.Children.Add(new TextBlock { Text = current.RemoteCode, VerticalAlignment = VerticalAlignment.Center,
                FontWeight = FontWeights.SemiBold, TextTrimming = TextTrimming.CharacterEllipsis });
            DockPanel.SetDock(title, Dock.Top); box.Children.Add(title);
            var info = new TextBlock { Foreground = Brushes.DimGray, TextTrimming = TextTrimming.CharacterEllipsis,
                Margin = new Thickness(10, 5, 10, 8), FontSize = 12 };
            DockPanel.SetDock(info, Dock.Bottom); box.Children.Add(info);
            var card = new Border { Background = Brushes.White, CornerRadius = new CornerRadius(9),
                Margin = new Thickness(6), Child = box, ClipToBounds = true };
            grid.Children.Add(card);
            if (!current.JoinWall(this, box, info)) {
                grid.Children.Remove(card);
                return false;
            }
            members.Add(current);
            ArrangeTiles();
            return true;
        }

        internal void StopAll()
        {
            foreach (var member in members.ToArray()) member.Close();
        }

        // The wall is independent of the main window so it works with the
        // tray. On application exit, detach without flashing any windows.
        // The host closes all controllers, including hidden ones, exactly once.
        internal void CloseForExit()
        {
            exiting = true;
            Close();
        }

        internal void Ended(ControllerWindow current) { Remove(current, false, true); }
        internal void Restore(ControllerWindow current) { Remove(current, true, true); }

        private void Remove(ControllerWindow current, bool resume, bool show)
        {
            int pos = members.IndexOf(current);
            if (pos < 0) return;
            members.RemoveAt(pos);
            current.LeaveWall(resume, show);
            grid.Children.RemoveAt(pos);
            ArrangeTiles();
        }

        // Keep all decoders visible during patrol. A minimized or collapsed
        // browser may pause presentation callbacks used by the recovery gate.
        private void ArrangeTiles()
        {
            timer.Stop();
            empty.Visibility = Count == 0 ? Visibility.Visible : Visibility.Collapsed;
            note.Text = Count + " 台  ·  仅观看，已暂停键鼠、剪贴板和声音。关闭屏幕墙后返回独立窗口，仍为仅观看。";
            bool scan = Count > 1 && patrol.SelectedIndex > 0;
            index = Count == 0 ? 0 : index % Count;
            if (scan) {
                timer.Interval = TimeSpan.FromSeconds(new[] { 0, 5, 15, 30, 60 }[patrol.SelectedIndex]);
                timer.Start();
            }
            int columns = scan ? 1 : Math.Max(1, (int)Math.Ceiling(Math.Sqrt(Count)));
            int rows = scan ? Count - 1 : Math.Max(1, (Count + columns - 1) / columns);
            grid.ColumnDefinitions.Clear();
            grid.RowDefinitions.Clear();
            if (scan) grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(2, GridUnitType.Star) });
            for (int col = 0; col < columns; col++) grid.ColumnDefinitions.Add(new ColumnDefinition());
            for (int row = 0; row < rows; row++) grid.RowDefinitions.Add(new RowDefinition());
            for (int i = 0, n = 0; i < Count; ++i) {
                var card = grid.Children[i];
                bool selected = scan && i == index;
                Grid.SetRow(card, selected ? 0 : n / columns);
                Grid.SetRowSpan(card, selected ? rows : 1);
                Grid.SetColumn(card, selected ? 0 : n % columns + (scan ? 1 : 0));
                if (!selected) n++;
            }
        }
    }
}
