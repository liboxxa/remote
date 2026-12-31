using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;

namespace Remote.Desktop
{
    internal sealed partial class ControllerWindow
    {
        private readonly StackPanel screenTabs = new StackPanel { Orientation = Orientation.Horizontal };
        private readonly DockPanel screenBar = new DockPanel { Visibility = Visibility.Collapsed,
            Background = new SolidColorBrush(Color.FromRgb(243, 246, 252)), Margin = new Thickness(12, 0, 12, 6) };
        private readonly Button separateScreen = new Button { Content = "分离副屏", ToolTip = "拖出非当前屏幕的页签，也可以分离预览" };
        private readonly DispatcherTimer displayTimeout = new DispatcherTimer { Interval = TimeSpan.FromSeconds(2) };
        private readonly DispatcherTimer previewTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(610) };
        private readonly Stopwatch previewAge = new Stopwatch();
        private readonly Image secondaryImage = new Image { Stretch = Stretch.Uniform };
        private readonly TextBlock secondaryStatus = new TextBlock { VerticalAlignment = VerticalAlignment.Center,
            TextTrimming = TextTrimming.CharacterEllipsis, Margin = new Thickness(10, 0, 8, 0) };
        private Window secondary;
        private string secondaryName, activeDisplay;
        private bool canPreview, switchingScreen;
        private int previewToken;

        private void BuildScreenBar(DockPanel root)
        {
            DockPanel.SetDock(screenBar, Dock.Top);
            DockPanel.SetDock(separateScreen, Dock.Right);
            separateScreen.Margin = new Thickness(6, 3, 4, 3);
            separateScreen.Padding = new Thickness(11, 4, 11, 4);
            separateScreen.Click += delegate {
                if (secondary != null) secondary.Activate();
                else OpenSecondary(AdjacentScreen(1));
            };
            screenBar.Children.Add(separateScreen);
            screenBar.Children.Add(new ScrollViewer { Content = screenTabs,
                VerticalScrollBarVisibility = ScrollBarVisibility.Disabled, HorizontalScrollBarVisibility = ScrollBarVisibility.Auto });
            displayTimeout.Tick += delegate { CancelScreenRequest(); };
            previewTimer.Tick += delegate { RequestPreview(); };
            root.Children.Add(screenBar);
        }

        private void UpdateScreens()
        {
            screenBar.Visibility = !PreviewOnly && sharing && displayChoice.Items.Count > 1 ? Visibility.Visible : Visibility.Collapsed;
            screenBar.IsEnabled = sharing && !switchingScreen && displayChoice.IsEnabled;
            separateScreen.Visibility = canPreview ? Visibility.Visible : Visibility.Collapsed;
            separateScreen.Content = secondary == null ? "分离副屏" : "查看副屏";
        }

        private string AdjacentScreen(int step)
        {
            int n = displayChoice.Items.Count;
            if (n < 2) return null;
            for (int i = 0; i < n; ++i)
                if ((string)((ComboBoxItem)displayChoice.Items[i]).Tag == activeDisplay)
                    return (string)((ComboBoxItem)displayChoice.Items[(i+n+step)%n]).Tag;
            return null;
        }

        private void SelectScreen(string name)
        {
            if (String.IsNullOrEmpty(name) || name == activeDisplay || !sharing || PreviewOnly ||
                switchingScreen || !displayChoice.IsEnabled || ended) return;
            Post("release", null);
            Post("display", name);
            switchingScreen = true;
            displayChoice.IsEnabled = false;
            displayTimeout.Start();
            UpdateScreens();
            browser.Focus();
        }

        private void CancelScreenRequest()
        {
            displayTimeout.Stop();
            if (!switchingScreen) return;
            switchingScreen = false;
            syncingDisplays = true;
            try { displayChoice.SelectedValue = activeDisplay; }
            finally { syncingDisplays = false; }
            displayChoice.IsEnabled = displayChoice.Items.Count > 1;
            UpdateScreens();
        }

        private void ScreenPending()
        {
            displayTimeout.Stop(); // Host confirmed. Only a rendered new picture may finish the switch.
            switchingScreen = false;
            displayChoice.IsEnabled = false;
            ClearSecondary();
            UpdateScreens();
        }

        private void DrawScreenTabs(string active, Dictionary<string,string> items)
        {
            string previous = activeDisplay;
            activeDisplay = active;
            switchingScreen = false;
            displayTimeout.Stop();
            screenTabs.Children.Clear();
            if (secondary != null && secondaryName == active) {
                if (previous == null || previous == active || !items.ContainsKey(previous)) CloseSecondary();
                else SetSecondary(previous);
            }
            if (secondary != null && !items.ContainsKey(secondaryName)) CloseSecondary();
            foreach (var entry in items) {
                string name = entry.Key;
                bool current = name == active;
                var tab = new Button { Content = "屏幕 " + name.Substring(7), Tag = name, ToolTip = entry.Value +
                    (current ? "  · 当前屏幕" : "  · 点击切换，拖出可单独查看"),
                    BorderThickness = new Thickness(0), Margin = new Thickness(4, 3, 0, 3), Padding = new Thickness(16, 4, 16, 4),
                    Background = current ? Brushes.White : Brushes.Transparent,
                    Foreground = current ? new SolidColorBrush(Color.FromRgb(40, 96, 222)) : Brushes.SlateGray,
                    FontWeight = current ? FontWeights.SemiBold : FontWeights.Normal };
                tab.Click += delegate { SelectScreen(name); };
                Point start = new Point();
                bool dragging = false;
                tab.PreviewMouseLeftButtonDown += delegate(object sender, MouseButtonEventArgs args) {
                    dragging = canPreview && !current;
                    start = args.GetPosition(screenBar);
                };
                tab.PreviewMouseLeftButtonUp += delegate { dragging = false; };
                tab.MouseMove += delegate(object sender, MouseEventArgs args) {
                    if (!dragging || args.LeftButton != MouseButtonState.Pressed) return;
                    var p = args.GetPosition(screenBar);
                    if (Math.Abs(p.Y - start.Y) <= SystemParameters.MinimumVerticalDragDistance ||
                        p.Y >= 0 && p.Y <= screenBar.ActualHeight) return;
                    dragging = false;
                    tab.ReleaseMouseCapture();
                    OpenSecondary(name);
                };
                tab.MouseRightButtonUp += delegate { if (!current) OpenSecondary(name); };
                screenTabs.Children.Add(tab);
                if (current) Dispatcher.BeginInvoke(DispatcherPriority.Loaded, new Action(() => tab.BringIntoView()));
            }
            UpdateScreens();
        }

        private void OpenSecondary(string name)
        {
            if (ended || !sharing || PreviewOnly || !canPreview || switchingScreen || !displayChoice.IsEnabled ||
                name == null || name == activeDisplay) return;
            if (secondary != null) {
                SetSecondary(name);
                if (secondary.WindowState == WindowState.Minimized) secondary.WindowState = WindowState.Normal;
                secondary.Activate();
                return;
            }
            Post("release", null);
            var panel = new DockPanel { Background = new SolidColorBrush(Color.FromRgb(23, 30, 43)) };
            var tools = new DockPanel { Background = Brushes.White, LastChildFill = true, MinHeight = 44 };
            DockPanel.SetDock(tools, Dock.Top);
            var activate = new Button { Content = "切到主窗口", Margin = new Thickness(6), Padding = new Thickness(10,4,10,4) };
            DockPanel.SetDock(activate, Dock.Right);
            activate.Click += delegate {
                if (secondaryImage.Source == null) return;
                ShowController();
                SelectScreen(secondaryName);
            };
            tools.Children.Add(activate);
            tools.Children.Add(secondaryStatus);
            panel.Children.Add(tools);
            panel.Children.Add(secondaryImage);
            secondary = new Window { Owner = this, Content = panel, Width = 660, Height = 462,
                MinWidth = 388, MinHeight = 200, FontFamily = FontFamily, FontSize = 14,
                WindowStartupLocation = WindowStartupLocation.CenterOwner };
            secondary.Closed += delegate {
                previewTimer.Stop();
                ClearSecondary();
                panel.Children.Remove(secondaryImage);
                tools.Children.Remove(secondaryStatus);
                secondary = null;
                secondaryName = null;
                UpdateScreens();
            };
            SetSecondary(name);
            secondary.Show();
            UpdateScreens();
            RequestPreview();
            previewTimer.Start();
        }

        private void SetSecondary(string name)
        {
            secondaryName = name;
            secondary.Title = "Remote · 屏幕 " + name.Substring(7) + " · 仅观看";
            ClearSecondary();
        }

        private void ClearSecondary()
        {
            previewToken = 0;
            secondaryImage.Source = null;
            previewAge.Reset();
            secondaryStatus.Text = "仅观看 · 主画面优先，等待可用带宽";
        }

        private void CloseSecondary()
        {
            var window = secondary;
            if (window != null && window.IsVisible) window.Close();
            previewTimer.Stop();
            ClearSecondary();
        }

        private int nextPreview;
        private void RequestPreview()
        {
            if (secondary == null || secondary.WindowState == WindowState.Minimized || ended || !sharing || PreviewOnly ||
                !displayChoice.IsEnabled || switchingScreen || !canPreview || FileBusy) { ClearSecondary(); return; }
            if (previewAge.IsRunning && previewAge.ElapsedMilliseconds > 2500) ClearSecondary();
            if (nextPreview == Int32.MaxValue) nextPreview = 0;
            previewToken = ++nextPreview;
            Post("preview", new { attempt = generation, name = secondaryName, token = previewToken });
        }

        // Accept only one small baseline JPEG without application,
        // comment, embedded thumbnail, profile or progressive markers.
        internal static bool ValidPreview(byte[] data)
        {
            if (data == null || data.Length < 160 || data.Length > 49152 || data[0] != 255 || data[1] != 216) return false;
            int offset = 2;
            foreach (int marker in new[] { 219,192,196,218 }) {
                if (offset + 4 >= data.Length || data[offset] != 255 || data[offset+1] != marker) return false;
                int size = data[offset+2] * 256 + data[offset+3];
                if (size < 2 || offset+size+2 >= data.Length) return false;
                if (marker == 192) {
                    if (size != 17 || data[offset+4] != 8 || data[offset+9] != 3) return false;
                    int h = data[offset+5] * 256 + data[offset+6], w = data[offset+7] * 256 + data[offset+8];
                    if (w < 1 || w > 896 || h < 1 || h > 896) return false;
                }
                offset += 2 + size;
            }
            for (; offset < data.Length-2; ++offset)
                if (data[offset] == 255 && data[++offset] != 0) return false;
            return offset == data.Length-2 && data[offset] == 255 && data[offset+1] == 217;
        }

        private void AcceptSecondary(string name, Dictionary<string,object> message)
        {
            object id;
            if (!sharing || PreviewOnly || secondary == null || !canPreview || !displayChoice.IsEnabled ||
                secondaryName != name || name == activeDisplay || previewToken == 0 || !message.TryGetValue("token",out id) ||
                !(id is int) || (int)id != previewToken) return;
            previewToken = 0;
            string payload = Text(message, "payload");
            if (payload.Length > 65536) return;
            try {
                var bytes = Convert.FromBase64String(payload);
                if (!ValidPreview(bytes)) return;
                using (var input = new MemoryStream(bytes,false)) {
                    var decoded = new JpegBitmapDecoder(input,BitmapCreateOptions.IgnoreColorProfile,BitmapCacheOption.OnLoad);
                    if (decoded.Frames.Count != 1) return;
                    var picture = decoded.Frames[0];
                    picture.Freeze();
                    secondaryImage.Source = picture;
                }
                previewAge.Restart();
                secondaryStatus.Text = "仅观看 · 屏幕 " + name.Substring(7) + " · 低带宽预览";
            } catch (Exception error) {
                if (!(error is SystemException) && !(error is FileFormatException)) throw;
                ClearSecondary();
            }
        }
    }
}
