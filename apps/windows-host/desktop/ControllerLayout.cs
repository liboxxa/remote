using System;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Data;
using System.Windows.Interop;
using System.Windows.Media;

namespace Romate.Desktop
{
    internal sealed partial class ControllerWindow
    {
        private readonly Button mini = new Button { Content = "小窗模式", IsEnabled = false, ToolTip = "Ctrl+Alt+U · 小窗仅观看" };
        private readonly Button tile = new Button { Content = "平铺远控窗口", Margin = new Thickness(0, 6, 0, 0),
            Visibility = Visibility.Collapsed };
        private readonly Button restore = new Button { Content = "退出小窗", ToolTip = "Ctrl+Alt+U" };
        private readonly DockPanel miniBar = new DockPanel { Visibility = Visibility.Collapsed,
            Background = Brushes.White, LastChildFill = true, Margin = new Thickness(4) };
        private readonly CheckBox pin = new CheckBox { Content = "置顶", IsChecked = true };
        private readonly Slider opacity = new Slider { Minimum = 60, Maximum = 100, Value = 100, ToolTip = "小窗不透明度",
            IsSnapToTickEnabled = true, TickFrequency = 5, VerticalAlignment = VerticalAlignment.Center, MinWidth = 40 };
        private FrameworkElement normalBar;
        private bool miniature, multiple, ownedLayer;
        private Rect original;
        private WindowState originalState;
        private Action<ControllerWindow> arrange;
        internal Func<string, bool> AlreadyConnecting;

        internal bool Connecting(string origin, string code)
        {
            return !ended && origin == signal && (starting || worker != null) && targetCode == code;
        }

        internal bool Matches(string origin, string code)
        {
            return Connecting(origin, code) || (!ended && !starting && worker == null && origin == signal &&
                DesktopHost.PartnerCode(codeInput.Text) == code);
        }

        internal void ShowController()
        {
            if (wall != null) wall.Restore(this);
            if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
            Activate();
        }

        private bool CanSyncClipboard
        {
            get { return !ended && !PreviewOnly && (!multiple || IsActive) && sync.IsChecked == true; }
        }

        internal void SetCompanions(int count, Action<ControllerWindow> position)
        {
            arrange = position;
            multiple = count > 1;
            tile.Visibility = multiple ? Visibility.Visible : Visibility.Collapsed;
            sync.ToolTip = multiple ? "多个远控窗口同时打开时，只同步当前激活的窗口。" : null;
            ClipboardPreference();
        }

        private void BuildMiniBar(DockPanel root, FrameworkElement bar)
        {
            normalBar = bar;
            mini.Click += delegate { ToggleMini(); };
            restore.Click += delegate { ToggleMini(); };
            tile.Click += delegate { if (arrange != null) arrange(this); };
            var mute = new CheckBox { Content = "声音" };
            mute.SetBinding(CheckBox.IsCheckedProperty, new Binding("IsChecked") { Source = sound, Mode = BindingMode.TwoWay });
            mute.SetBinding(IsEnabledProperty, new Binding("IsEnabled") { Source = sound });
            pin.Checked += delegate { if (miniature) Topmost = true; };
            pin.Unchecked += delegate { Topmost = false; };
            var stop = new Button { Content = "断开", Foreground = Brushes.Firebrick };
            stop.Click += delegate { Finish("已断开。", true); };
            foreach (var control in new Control[] { restore, pin, mute, stop }) {
                if (control is Button) control.Padding = new Thickness(6, 4, 6, 4);
                control.Margin = new Thickness(3, 0, 3, 0);
                control.VerticalAlignment = VerticalAlignment.Center;
                DockPanel.SetDock(control, control == stop ? Dock.Right : Dock.Left);
                miniBar.Children.Add(control);
            }
            System.Windows.Automation.AutomationProperties.SetName(opacity, "小窗不透明度");
            opacity.ValueChanged += delegate { if (miniature) SetMiniOpacity(opacity.Value); };
            miniBar.Children.Add(opacity);
            DockPanel.SetDock(miniBar, Dock.Top);
            root.Children.Add(miniBar);
        }

        // The WebView has its own child HWND. Apply a uniform opacity to the
        // containing native window, retaining the normal opaque WPF surface.
        [DllImport("user32.dll", EntryPoint = "GetWindowLongW")] private static extern int WindowStyleBits(IntPtr hwnd, int index);
        [DllImport("user32.dll", EntryPoint = "SetWindowLongW")] private static extern int SetStyleBits(IntPtr hwnd, int index, int value);
        [DllImport("user32.dll")] private static extern bool SetLayeredWindowAttributes(IntPtr hwnd, uint key, byte alpha, uint flags);

        // HwndTarget normally strips WS_EX_LAYERED when a WPF window uses
        // opaque composition. Only handle our own synchronous style request.
        private static IntPtr UniformOpacity(IntPtr hwnd, int message, IntPtr w, IntPtr l, ref bool handled)
        {
            if (message == 0x007C && unchecked((int)w.ToInt64()) == -20 && l != IntPtr.Zero &&
                (Marshal.ReadInt32(l, 4) ^ Marshal.ReadInt32(l)) == 0x80000) handled = true;
            return IntPtr.Zero;
        }
        private void SetMiniOpacity(double value)
        {
            const int extended = -20, layered = 0x80000;
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd == IntPtr.Zero) return;
            int flags = WindowStyleBits(hwnd, extended);
            if (value >= 100) {
                if (!ownedLayer) return;
                SetLayeredWindowAttributes(hwnd, 0, 255, 2);
                SetStyleBits(hwnd, extended, flags & ~layered);
                ownedLayer = false;
                return;
            }
            if ((flags & layered) == 0) {
                var source = HwndSource.FromHwnd(hwnd);
                if (source == null) return;
                source.AddHook(UniformOpacity);
                try { SetStyleBits(hwnd, extended, flags | layered); }
                finally { source.RemoveHook(UniformOpacity); }
                ownedLayer = (WindowStyleBits(hwnd, extended) & layered) != 0;
            }
            if (!ownedLayer || !SetLayeredWindowAttributes(hwnd, 0, (byte)Math.Round(255 * value / 100), 2)) {
                SetMiniOpacity(100);
                opacity.IsEnabled = false;
            }
        }

        private void ToggleMini()
        {
            if (ended || wall != null || (!sharing && !miniature)) return;
            if (!miniature && FileBusy) {
                settings.IsChecked = true;
                fileLabel.Text = "请先完成或取消文件传输，再切换到小窗。";
                return;
            }
            if (fullscreen) ToggleFullScreen();
            if (sharing) Post("release", null);
            settings.IsChecked = false;
            miniature = !miniature;
            if (miniature) CloseSecondary();
            UpdateScreens();
            ChangeLocalControl(!miniature && viewOnly.IsChecked != true);
            ClipboardPreference();
            normalBar.Visibility = miniature ? Visibility.Collapsed : Visibility.Visible;
            miniBar.Visibility = miniature ? Visibility.Visible : Visibility.Collapsed;
            browser.IsHitTestVisible = !miniature;
            if (miniature) {
                originalState = WindowState;
                original = WindowState == WindowState.Normal ? new Rect(Left, Top, Width, Height) : RestoreBounds;
                WindowState = WindowState.Normal;
                MinWidth = 345; MinHeight = 190;
                WindowStyle = WindowStyle.ToolWindow;
                Title = "仅观看 · " + targetCode;
                Topmost = pin.IsChecked == true;
                Width = 428; Height = 318;
                SetMiniOpacity(opacity.Value);
                restore.Focus();
            } else {
                Topmost = false;
                SetMiniOpacity(100);
                WindowState = WindowState.Normal;
                WindowStyle = WindowStyle.SingleBorderWindow;
                Title = sharing ? "Romate · " + targetCode : "Romate · 远程控制";
                MinWidth = 510; MinHeight = 405;
                Left = original.Left; Top = original.Top; Width = original.Width; Height = original.Height;
                WindowState = originalState;
                if (sharing) browser.Focus();
            }
        }

        internal void Place(Rect bounds)
        {
            if (ended || wall != null) return;
            if (fullscreen) ToggleFullScreen();
            if (sharing) Post("release", null);
            settings.IsChecked = false;
            if (sharing && !miniature && (bounds.Width < MinWidth || bounds.Height < MinHeight)) ToggleMini();
            WindowState = WindowState.Normal;
            Width = Math.Max(MinWidth, Math.Floor(bounds.Width));
            Height = Math.Max(MinHeight, Math.Floor(bounds.Height));
            Left = Math.Floor(bounds.Left); Top = Math.Floor(bounds.Top);
        }
    }
}
