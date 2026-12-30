using System;
using System.Diagnostics;
using System.IO;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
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
        private ReleaseUpdates.Release preparedRelease;
        private ReleaseUpdates.Release pendingInstall;
        private Version autoDownloadAttempt, failedAutoInstall;
        private string drainCode;
        private bool automaticUpdates, pendingAuto, drainAccepted, resumeAfterUpdate;
        private string installResultStatus = "";

        private bool HasUpdate { get { return updater != null && latestRelease != null && latestRelease.Version > updater.InstalledVersion; } }
        private string UpdateSettingsLabel { get { return HasUpdate ? "设置 · 有更新" : "设置"; } }
        private bool CanInstallUpdate
        {
            get
            {
                return !exitRequested && pendingInstall == null && controllerWindows.Count == 0 &&
                    (!running || (!stopping && directoryMode && commands != null && Ui<TextBlock>("StateLabel").Text == "在线"));
            }
        }

        private bool SupportsAutomaticUpdates
        {
            get { return rememberSettings && updater != null && updater.Configured &&
                WindowsUpdateInstall.IsInstalledApplication(typeof(DesktopHost).Assembly.Location); }
        }

        private bool UpdatePrepared
        {
            get { return HasUpdate && preparedRelease != null && preparedRelease.Version == latestRelease.Version &&
                preparedRelease.Digest == latestRelease.Digest; }
        }

        private void InitializeUpdates()
        {
            try { updater = new ReleaseUpdates(); }
            catch (SystemException) { updateStatus = "更新服务配置无效。"; }
            if (!rememberSettings || updater == null || !updater.Configured) return;
            if (SupportsAutomaticUpdates)
            {
                automaticUpdates = WindowsUpdateInstall.Enabled;
                Version attempted;
                int result;
                if (WindowsUpdateInstall.TryReadResult(out attempted, out result) && attempted >= updater.InstalledVersion)
                {
                    if (result == WindowsUpdateInstall.RebootRequired)
                        installResultStatus = "更新需要重启 Windows 才能完成。";
                    else if (result == 0)
                        installResultStatus = "已自动更新到 " + attempted.ToString(3) + "。";
                    else installResultStatus = "上次自动更新未完成，可手动重试。";
                    if (result != 0) failedAutoInstall = attempted;
                }
            }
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
            if (updater == null || !updater.Configured || checkingUpdate || downloadingUpdate || pendingInstall != null) return;
            checkingUpdate = true;
            updateStatus = "正在检查更新…";
            NotifyUpdateState();
            try
            {
                latestRelease = await Task.Run(() => updater.Check());
                autoDownloadAttempt = null;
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
                TryAutomaticUpdate();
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
                Background = (Brush)window.FindResource("Surface"), Foreground = window.Foreground,
                FontFamily = window.FontFamily, FontSize = 14, ShowInTaskbar = false
            };
            var panel = new StackPanel { Margin = new Thickness(22) };
            var versions = new TextBlock { LineHeight = 23 };
            var status = new TextBlock { Margin = new Thickness(0, 8, 0, 0), TextWrapping = TextWrapping.Wrap };
            var notes = new TextBlock { TextWrapping = TextWrapping.Wrap };
            var scroll = new ScrollViewer { Content = notes, Margin = new Thickness(0, 10, 0, 0), MaxHeight = 168,
                Style = (Style)window.FindResource("CardScroll") };
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                Margin = new Thickness(0, 15, 0, 0) };
            Style style = (Style)window.FindResource(typeof(Button));
            var check = new Button { Content = "检查更新", Style = style };
            var install = new Button { Content = "下载并安装", Style = style, Margin = new Thickness(8, 0, 0, 0) };
            var close = new Button { Content = "关闭", Style = style, IsCancel = true, Margin = new Thickness(8, 0, 0, 0) };
            var automatic = new CheckBox { Content = "空闲时自动安装更新", IsChecked = automaticUpdates,
                Foreground = dialog.Foreground,
                Visibility = SupportsAutomaticUpdates ? Visibility.Visible : Visibility.Collapsed, Margin = new Thickness(0, 10, 0, 0),
                ToolTip = "等待正在进行的远程连接结束。更新后自动启动 Romate。" };
            panel.Children.Add(versions);
            panel.Children.Add(status);
            panel.Children.Add(scroll);
            panel.Children.Add(actions);
            panel.Children.Add(automatic);
            actions.Children.Add(check);
            actions.Children.Add(install);
            actions.Children.Add(close);
            dialog.Content = panel;
            showUpdateState = delegate {
                bool configured = updater != null && updater.Configured;
                versions.Text = "当前版本  " + ReleaseUpdates.CurrentVersion.ToString(3) +
                    "\n最新版本  " + (latestRelease == null ? "—" : latestRelease.Version.ToString(3));
                status.Text = updateStatus.Length != 0 ? updateStatus : configured ? "" : "此安装包尚未配置更新渠道。";
                if (installResultStatus.Length != 0)
                    status.Text = installResultStatus + (status.Text.Length == 0 ? "" : "\n" + status.Text);
                notes.Text = latestRelease == null ? "" : latestRelease.Notes;
                scroll.Visibility = notes.Text.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
                check.IsEnabled = configured && !checkingUpdate && !downloadingUpdate;
                install.Visibility = HasUpdate ? Visibility.Visible : Visibility.Collapsed;
                install.IsEnabled = !checkingUpdate && !downloadingUpdate && pendingInstall == null;
                install.Content = UpdatePrepared ? "安装更新" : "下载并安装";
            };
            check.Click += delegate { CheckForUpdate(false); };
            install.Click += delegate { PrepareUpdate(dialog); };
            RoutedEventHandler applyAutomaticChoice = delegate {
                bool enabled = automatic.IsChecked == true;
                if (enabled == automaticUpdates) return;
                try
                {
                    WindowsUpdateInstall.SaveChoice(enabled);
                    automaticUpdates = enabled;
                    updateStatus = enabled ? "已开启闲时自动安装。" : "已关闭闲时自动安装。";
                }
                catch (SystemException)
                {
                    automatic.IsChecked = automaticUpdates;
                    updateStatus = "无法保存自动更新设置。";
                }
                NotifyUpdateState();
            };
            automatic.Checked += applyAutomaticChoice;
            automatic.Unchecked += applyAutomaticChoice;
            dialog.Closed += delegate { showUpdateState = null; };
            NotifyUpdateState();
            dialog.ShowDialog();
            TryAutomaticUpdate();
        }

        private async void PrepareUpdate(Window dialog)
        {
            if (!HasUpdate || checkingUpdate || downloadingUpdate || pendingInstall != null) return;
            if (!UpdatePrepared) await DownloadUpdate();
            if (!UpdatePrepared || !dialog.IsVisible) return;
            if (!CanInstallUpdate)
            {
                updateStatus = "安装包已准备好。当前连接结束后，请点「安装更新」。";
                NotifyUpdateState();
                return;
            }
            var release = preparedRelease;
            dialog.Close();
            RequestUpdateDrain(release, false);
        }

        private async Task DownloadUpdate()
        {
            var release = latestRelease;
            downloadingUpdate = true;
            updateStatus = "正在下载并校验安装包…";
            NotifyUpdateState();
            try
            {
                preparedPackage = await Task.Run(() => updater.Download(release, ProfileDirectory));
                preparedRelease = release;
                updateStatus = "安装包已通过校验。";
            }
            catch (SystemException) { updateStatus = "下载或校验未成功，请重试。"; }
            finally { downloadingUpdate = false; NotifyUpdateState(); }
        }

        private bool CanAutomaticallyInstall()
        {
            if (!automaticUpdates || !HasUpdate ||
                failedAutoInstall == latestRelease.Version || showUpdateState != null || !CanInstallUpdate)
                return false;
            foreach (Window child in window.OwnedWindows)
                if (child.IsVisible) return false;
            return true;
        }

        private async void TryAutomaticUpdate()
        {
            if (downloadingUpdate || checkingUpdate || !CanAutomaticallyInstall()) return;
            if (!UpdatePrepared)
            {
                if (autoDownloadAttempt == latestRelease.Version) return;
                autoDownloadAttempt = latestRelease.Version;
                await DownloadUpdate();
            }
            if (UpdatePrepared && CanAutomaticallyInstall())
                RequestUpdateDrain(preparedRelease, true);
        }

        private void RequestUpdateDrain(ReleaseUpdates.Release release, bool automatically)
        {
            pendingInstall = release;
            pendingAuto = automatically;
            resumeAfterUpdate = running;
            if (!running)
            {
                drainAccepted = true;
                FinishUpdateDrain();
                return;
            }
            drainCode = Convert.ToBase64String(Guid.NewGuid().ToByteArray()).TrimEnd('=').Replace('+', '-').Replace('/', '_');
            string code = drainCode;
            SendCommand("pause-for-update " + code);
            var timeout = new DispatcherTimer { Interval = TimeSpan.FromSeconds(8) };
            timeout.Tick += delegate {
                timeout.Stop();
                if (drainCode != code || drainAccepted || exitRequested) return;
                pendingInstall = null;
                updateStatus = "等待主机确认空闲，暂未安装更新。";
                NotifyUpdateState();
            };
            timeout.Start();
        }

        private void ReceiveUpdateDrain(string code, bool idle)
        {
            if (drainCode == null || drainCode != code) return;
            if (idle)
            {
                drainAccepted = true;
                stopping = true;
                Status("准备更新", "", "");
                ShowTemporaryPassword("");
                return;
            }
            pendingInstall = null;
            drainCode = null;
            updateStatus = pendingAuto ? "安装包已准备好，连接结束后将自动安装。" :
                "当前连接结束后，请点「安装更新」。";
            NotifyUpdateState();
        }

        private void FinishUpdateDrain()
        {
            var release = pendingInstall;
            pendingInstall = null;
            drainCode = null;
            bool restartHost = resumeAfterUpdate && (release != null || drainAccepted);
            bool apply = release != null && drainAccepted && (!pendingAuto || automaticUpdates);
            drainAccepted = false;
            if (exitRequested) return;
            if (!apply)
            {
                if (restartHost) StartShare(null, null);
                else TryAutomaticUpdate();
                return;
            }
            if (pendingAuto)
            {
                try
                {
                    tray.ShowBalloonTip(2500, "Romate 正在更新", "安装完成后将自动启动 Romate。",
                        System.Windows.Forms.ToolTipIcon.Info);
                    WindowsUpdateInstall.LaunchHelper(typeof(DesktopHost).Assembly.Location, release, resumeAfterUpdate,
                        window.IsVisible && window.WindowState != WindowState.Minimized);
                }
                catch (SystemException)
                {
                    failedAutoInstall = release.Version;
                    updateStatus = "无法启动自动更新，可手动重试。";
                    NotifyUpdateState();
                    if (resumeAfterUpdate) StartShare(null, null);
                    return;
                }
                Exit();
                return;
            }
            var package = preparedPackage;
            window.Closed += delegate {
                try
                {
                    using (updater.OpenVerifiedInstaller(package, release))
                    using (Process.Start(new ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "msiexec.exe"),
                        "/i \"" + package + "\" /norestart MSIRESTARTMANAGERCONTROL=DisableShutdown") { UseShellExecute = true })) { }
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
