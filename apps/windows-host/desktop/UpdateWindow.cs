using System;
using System.Diagnostics;
using System.IO;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;

namespace Romate.Desktop
{
    internal sealed partial class DesktopHost
    {
        private ReleaseUpdates updater;
        private ReleaseUpdates.Release latestRelease;
        private DispatcherTimer updateTimer;
        private Action showUpdateState;
        private bool checkingUpdate, downloadingUpdate;
        private string updateStatus = "";
        private string announcedVersion;
        private string preparedPackage;
        private Version preparedVersion;

        private bool HasUpdate { get { return updater != null && latestRelease != null && latestRelease.Version > updater.InstalledVersion; } }
        private string UpdateSettingsLabel { get { return HasUpdate ? "设置 · 有更新" : "设置"; } }
        private bool CanInstallUpdate
        {
            get { return !exitRequested && (!running || (!stopping && Ui<TextBlock>("StateLabel").Text == "在线")); }
        }

        private void InitializeUpdates()
        {
            try { updater = new ReleaseUpdates(); }
            catch (SystemException) { updateStatus = "更新服务配置无效。"; }
            if (!rememberSettings || updater == null || !updater.Configured) return;
            updateTimer = new DispatcherTimer { Interval = TimeSpan.FromHours(12) };
            updateTimer.Tick += delegate { CheckForUpdate(true); };
            window.Loaded += delegate {
                if (updateTimer.IsEnabled) return;
                updateTimer.Start();
                CheckForUpdate(true);
            };
            window.Closed += delegate { updateTimer.Stop(); };
        }

        private MenuItem UpdateMenuItem()
        {
            var item = new MenuItem { Header = HasUpdate ? "版本与更新 · 有更新" : "版本与更新" };
            item.Click += delegate { OpenUpdates(); };
            return item;
        }

        private async void CheckForUpdate(bool background)
        {
            if (updater == null || !updater.Configured || checkingUpdate || downloadingUpdate) return;
            checkingUpdate = true;
            updateStatus = "正在检查更新…";
            NotifyUpdateState();
            try
            {
                latestRelease = await Task.Run(() => updater.Check());
                updateStatus = HasUpdate ? "发现新版本。" : "当前版本已是最新，或高于此发布渠道。";
                if (background && HasUpdate && !exitRequested && announcedVersion != latestRelease.Version.ToString(3))
                {
                    announcedVersion = latestRelease.Version.ToString(3);
                    tray.ShowBalloonTip(3500, "Romate 有新版本", "在「设置 → 版本与更新」中查看 " + announcedVersion + "。",
                        System.Windows.Forms.ToolTipIcon.Info);
                }
            }
            catch (SystemException) { updateStatus = "无法验证最新版本，请稍后重试。"; }
            finally
            {
                checkingUpdate = false;
                NotifyUpdateState();
            }
        }

        private void NotifyUpdateState()
        {
            if (window.Dispatcher.HasShutdownStarted || exitRequested) return;
            if (Ui<Border>("SetupPanel").Visibility != Visibility.Visible)
                Ui<Button>("OpenSettings").Content = UpdateSettingsLabel;
            if (showUpdateState != null) showUpdateState();
        }

        private void OpenUpdates()
        {
            if (showUpdateState != null) return;
            var dialog = new Window {
                Owner = window, Title = "版本与更新", Width = 438, SizeToContent = SizeToContent.Height,
                ResizeMode = ResizeMode.NoResize, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                Background = window.Background, FontFamily = window.FontFamily, FontSize = 14, ShowInTaskbar = false
            };
            var panel = new StackPanel { Margin = new Thickness(22) };
            var versions = new TextBlock { LineHeight = 23 };
            var status = new TextBlock { Margin = new Thickness(0, 8, 0, 0), TextWrapping = TextWrapping.Wrap };
            var notes = new TextBlock { TextWrapping = TextWrapping.Wrap };
            var scroll = new ScrollViewer { Content = notes, Margin = new Thickness(0, 10, 0, 0), MaxHeight = 168 };
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                Margin = new Thickness(0, 15, 0, 0) };
            Style style = (Style)window.FindResource(typeof(Button));
            var check = new Button { Content = "检查更新", Style = style };
            var install = new Button { Content = "下载并安装", Style = style, Margin = new Thickness(8, 0, 0, 0) };
            var close = new Button { Content = "关闭", Style = style, IsCancel = true, Margin = new Thickness(8, 0, 0, 0) };
            panel.Children.Add(versions);
            panel.Children.Add(status);
            panel.Children.Add(scroll);
            panel.Children.Add(actions);
            actions.Children.Add(check);
            actions.Children.Add(install);
            actions.Children.Add(close);
            dialog.Content = panel;
            showUpdateState = delegate {
                bool configured = updater != null && updater.Configured;
                versions.Text = "当前版本  " + ReleaseUpdates.CurrentVersion.ToString(3) +
                    "\n最新版本  " + (latestRelease == null ? "—" : latestRelease.Version.ToString(3));
                status.Text = updateStatus.Length != 0 ? updateStatus : configured ? "" : "此安装包尚未配置更新渠道。";
                notes.Text = latestRelease == null ? "" : latestRelease.Notes;
                scroll.Visibility = notes.Text.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
                check.IsEnabled = configured && !checkingUpdate && !downloadingUpdate;
                install.Visibility = HasUpdate ? Visibility.Visible : Visibility.Collapsed;
                install.IsEnabled = !checkingUpdate && !downloadingUpdate;
                install.Content = preparedVersion != null && latestRelease != null && preparedVersion == latestRelease.Version ?
                    "安装更新" : "下载并安装";
            };
            check.Click += delegate { CheckForUpdate(false); };
            install.Click += delegate { PrepareUpdate(dialog); };
            dialog.Closed += delegate { showUpdateState = null; };
            NotifyUpdateState();
            dialog.ShowDialog();
        }

        private async void PrepareUpdate(Window dialog)
        {
            if (!HasUpdate || checkingUpdate || downloadingUpdate) return;
            var release = latestRelease;
            if (preparedVersion != release.Version)
            {
                downloadingUpdate = true;
                updateStatus = "正在下载并校验安装包…";
                NotifyUpdateState();
                try
                {
                    preparedPackage = await Task.Run(() => updater.Download(release, ProfileDirectory));
                    preparedVersion = release.Version;
                    updateStatus = "安装包已通过校验。";
                }
                catch (SystemException) { updateStatus = "下载或校验未成功，请重试。"; }
                finally { downloadingUpdate = false; NotifyUpdateState(); }
            }
            if (preparedVersion != release.Version || !dialog.IsVisible) return;
            if (!CanInstallUpdate)
            {
                updateStatus = "安装包已准备好。当前连接结束后，请点「安装更新」。";
                NotifyUpdateState();
                return;
            }
            var package = preparedPackage;
            dialog.Close();
            window.Closed += delegate {
                try
                {
                    Process.Start(new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "msiexec.exe"),
                        "/i \"" + package + "\" /norestart") { UseShellExecute = true });
                }
                catch (SystemException)
                {
                    MessageBox.Show("无法启动安装程序，请从安装包重新安装。", "Romate", MessageBoxButton.OK, MessageBoxImage.Error);
                }
            };
            Exit();
        }
    }
}
