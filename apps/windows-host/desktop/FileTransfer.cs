using System;
using System.Collections.Generic;
using System.IO;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using Microsoft.Win32;

namespace Romate.Desktop
{
    // Only local file picker / shell selections populate this list. The
    // wire protocol still offers each basename and size for separate consent.
    internal sealed class FileBatch : IDisposable
    {
        internal const int MaxFiles = 32;
        private readonly string[] paths;
        private int index;
        private SessionPackage snapshot;

        private FileBatch(string[] values) { paths = values; }
        internal bool More { get { return index < paths.Length; } }
        internal bool Generated { get { return snapshot != null; } }
        internal string Next() { return paths[index++]; }
        internal string Position { get { return paths.Length > 1 ? index + "/" + paths.Length + "  " : ""; } }

        internal static FileBatch Snapshot(SessionPackage package)
        {
            return new FileBatch(new[] { package.PathName }) { snapshot = package };
        }

        public void Dispose()
        {
            if (snapshot != null) snapshot.Dispose();
            snapshot = null;
        }

        internal static FileBatch Create(string[] paths)
        {
            if (paths == null || paths.Length < 1 || paths.Length > MaxFiles) return null;
            var selected = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
            try {
                foreach (var path in paths) {
                    if (String.IsNullOrEmpty(path) || !Path.IsPathRooted(path) ||
                        !ControllerFile.ValidName(Path.GetFileName(path)) ||
                        !selected.Add(Path.GetFullPath(path))) return null;
                }
            } catch (SystemException) { return null; }
            return new FileBatch((string[])paths.Clone());
        }

        internal static OpenFileDialog Picker(string title)
        {
            return new OpenFileDialog { Title = title + "（最多 32 个）", CheckFileExists = true,
                Multiselect = true, DereferenceLinks = false, RestoreDirectory = true };
        }

        // Only a user-initiated local paste can offer shell files. Never
        // resolve a UNC/device path or auto-upload on clipboard changes.
        internal static bool ValidPaste(string[] paths)
        {
            if (Create(paths) == null) return false;
            foreach (string path in paths) {
                if (!Regex.IsMatch(path, @"\A[A-Za-z]:\\[^:\p{Cc}\p{Cf}]+\z") ||
                    !String.Equals(Path.GetFullPath(path), path, StringComparison.OrdinalIgnoreCase)) return false;
            }
            return true;
        }

        internal static string[] Paste(Window owner, Action<string, bool> preview)
        {
            try {
                var selections = Clipboard.GetFileDropList();
                if (selections.Count == 0 && Clipboard.ContainsImage()) {
                    preview(null, true);
                    return new string[0];
                }
                if (selections.Count < 1 || selections.Count > MaxFiles) return null;
                var paths = new string[selections.Count];
                selections.CopyTo(paths, 0);
                if (!ValidPaste(paths)) return null;
                if (PackageDialog.FolderDrop(paths)) {
                    preview(paths[0], false);
                    return new string[0];
                }
                var dialog = new Window {
                    Title = "粘贴文件", Owner = owner, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                    Width = Math.Min(512, SystemParameters.WorkArea.Width), Height = Math.Min(385, SystemParameters.WorkArea.Height),
                    Background = Brushes.White, FontFamily = owner.FontFamily, FontSize = 14, ShowInTaskbar = false
                };
                var body = new DockPanel { Margin = new Thickness(20) };
                var title = new TextBlock { Text = "发送到当前远控会话 · " + paths.Length + " 个文件",
                    FontSize = 19, FontWeight = FontWeights.SemiBold, Margin = new Thickness(0, 0, 0, 6) };
                var help = new TextBlock { Text = "请核对下方路径。接收方需要逐个确认。文件夹请单独选择。",
                    TextWrapping = TextWrapping.Wrap, Foreground = Brushes.SlateGray, Margin = new Thickness(0, 4, 0, 12) };
                DockPanel.SetDock(title, Dock.Top); body.Children.Add(title);
                DockPanel.SetDock(help, Dock.Top); body.Children.Add(help);
                var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                    Margin = new Thickness(0, 14, 0, 0) };
                DockPanel.SetDock(actions, Dock.Bottom); body.Children.Add(actions);
                var cancel = new Button { Content = "取消", IsCancel = true, Padding = new Thickness(18, 6, 18, 6) };
                var send = new Button { Content = "确认发送", Margin = new Thickness(12, 0, 0, 0), Background = Brushes.RoyalBlue,
                    BorderThickness = new Thickness(0), Foreground = Brushes.White, Padding = cancel.Padding };
                actions.Children.Add(cancel); actions.Children.Add(send);
                send.Click += delegate { dialog.DialogResult = true; };
                var files = new StackPanel();
                foreach (var path in paths) files.Children.Add(new TextBlock { Text = path, TextWrapping = TextWrapping.Wrap,
                    Padding = new Thickness(8), Background = Brushes.AliceBlue, Margin = new Thickness(0, 0, 0, 4) });
                body.Children.Add(new ScrollViewer { Content = files, VerticalScrollBarVisibility = ScrollBarVisibility.Auto });
                dialog.Content = body;
                if (dialog.ShowDialog() != true) return new string[0];
                foreach (string path in paths) if (!File.Exists(path)) return null;
                return paths;
            } catch (SystemException) { return null; }
        }

        internal static void AcceptDrops(StackPanel panel, Func<bool> enabled, Action<string[]> select)
        {
            panel.AllowDrop = true;
            panel.Background = Brushes.Transparent;
            DragEventHandler drag = delegate(object sender, DragEventArgs e) {
                e.Handled = true;
                e.Effects = DragDropEffects.None;
                if (!enabled() || (e.AllowedEffects & DragDropEffects.Copy) == 0) return;
                try {
                    if (e.Data.GetDataPresent(DataFormats.FileDrop, false)) e.Effects = DragDropEffects.Copy;
                } catch (SystemException) { }
            };
            panel.PreviewDragEnter += drag;
            panel.PreviewDragOver += drag;
            panel.PreviewDrop += delegate(object sender, DragEventArgs e) {
                drag(sender, e);
                if (e.Effects != DragDropEffects.Copy) return;
                try {
                    var paths = e.Data.GetData(DataFormats.FileDrop, false) as string[];
                    if (enabled() && ValidPaste(paths)) select(paths);
                } catch (SystemException) { e.Effects = DragDropEffects.None; }
            };
        }
    }

    internal sealed partial class DesktopHost
    {
        private string fileEpoch;
        private string fileId;
        private string incomingName;
        private FileBatch sendingBatch;
        private bool extendedFiles;

        private void WireFilePanel()
        {
            FileBatch.AcceptDrops(Ui<StackPanel>("FilePanel"),
                () => fileEpoch != null && fileId == null && sendingBatch == null, BeginFileBatch);
            Ui<Button>("SendFile").Click += delegate { ChooseOutgoingFile(); };
            Ui<Button>("SendFolder").Click += delegate { PrepareHostPackage(null, false); };
            Ui<Button>("PasteFiles").Click += delegate {
                string epoch = fileEpoch;
                if (epoch == null || fileId != null || sendingBatch != null) return;
                var paths = FileBatch.Paste(window, PrepareHostPackage);
                if (epoch != fileEpoch || fileId != null || sendingBatch != null) return;
                if (paths == null) FileFinished("请先复制本地文件、单个文件夹或一张图片。");
                else if (paths.Length > 0) BeginFileBatch(paths);
            };
            Ui<Button>("AcceptFile").Click += delegate { ChooseIncomingLocation(); };
            Ui<Button>("CancelFile").Click += delegate {
                if (fileId != null) SendCommand("file cancel " + fileId);
                else if (sendingBatch != null) FileFinished("已取消后续文件。");
            };
        }

        private void ChooseOutgoingFile()
        {
            var epoch = fileEpoch;
            if (epoch == null || fileId != null || sendingBatch != null) return;
            var chooser = FileBatch.Picker("选择发给控制端的文件");
            if (chooser.ShowDialog(window) == true && epoch == fileEpoch && fileId == null)
                BeginFileBatch(chooser.FileNames);
        }

        private void PrepareHostPackage(string folder, bool picture)
        {
            var epoch = fileEpoch;
            PackageDialog.Show(window, folder, picture, extendedFiles ? ControllerFile.ExtendedLimit : ControllerFile.Limit,
                () => epoch != null && epoch == fileEpoch && fileId == null && sendingBatch == null,
                batch => { sendingBatch = batch; OfferNextFile(); });
        }

        private void BeginFileBatch(string[] selection)
        {
            if (fileEpoch == null || fileId != null || sendingBatch != null) return;
            if (PackageDialog.FolderDrop(selection)) { PrepareHostPackage(selection[0], false); return; }
            sendingBatch = FileBatch.Create(selection);
            if (sendingBatch == null) { FileFinished("请选择最多 32 个文件，检查文件名是否有效。"); return; }
            OfferNextFile();
        }

        private void OfferNextFile()
        {
            var file = sendingBatch.Next();
            FileControls("正在准备 · " + Path.GetFileName(file), false, false);
            Ui<Button>("CancelFile").IsEnabled = false;
            SendPath("send", fileEpoch, file);
        }

        private async void SentFile(string name)
        {
            var batch = sendingBatch;
            if (batch == null || !batch.More) { FileFinished("控制端已接收 · " + name); return; }
            fileId = null;
            FileControls("已发送 · " + name, false, false);
            await Task.Delay(1250);
            if (sendingBatch == batch && fileEpoch != null && fileId == null) OfferNextFile();
        }

        private void ChooseIncomingLocation()
        {
            var id = fileId;
            if (id == null || incomingName == null) return;
            var chooser = new SaveFileDialog {
                Title = "选择接收文件的位置", FileName = incomingName, AddExtension = false,
                CheckPathExists = true, OverwritePrompt = false, RestoreDirectory = true
            };
            if (chooser.ShowDialog(window) == true && id == fileId && incomingName != null)
            {
                Ui<Button>("AcceptFile").IsEnabled = false;
                SendPath("accept", id, chooser.FileName);
            }
        }

        private void SendPath(string action, string id, string path)
        {
            SendCommand("file " + action + " " + id + " " + Convert.ToBase64String(Encoding.UTF8.GetBytes(path)));
        }

        private void ReceiveFileEvent(string type, Dictionary<string, object> data)
        {
            var id = Text(data, "code");
            if (type == "file-ready" && sharingScope != null && Regex.IsMatch(id, @"\A[0-9a-f]{16}\z"))
            {
                ClearFiles();
                fileEpoch = id;
                FileControls("可多选或将文件拖到此处 · 单个最多 128 MiB", false, false);
                Ui<StackPanel>("FilePanel").Visibility = Visibility.Visible;
                return;
            }
            if (type == "file-unavailable")
            {
                ClearFiles();
                return;
            }
            if (fileEpoch == null) return;
            string name = Text(data, "text");
            double size = FileNumber(data, "size");
            switch (type)
            {
                case "file-expanded":
                    if (id != fileEpoch) return;
                    extendedFiles = true;
                    if (fileId == null && sendingBatch == null)
                        FileControls("可多选或将文件拖到此处 · 单个小于 2 GiB", false, false);
                    break;
                case "file-request":
                    if (sendingBatch != null) sendingBatch.Dispose();
                    sendingBatch = null;
                    incomingName = name;
                    fileId = id;
                    FileControls(name + " · " + FileSize(size), true, false);
                    break;
                case "file-offered":
                    fileId = id;
                    FileControls("等待控制端接收 · " + name, false, false);
                    break;
                case "file-progress":
                    incomingName = null;
                    var offset = FileNumber(data, "offset");
                    FileControls(name + " · " + FileSize(offset) + " / " + FileSize(size), false, true);
                    Ui<ProgressBar>("FileProgress").Value = size == 0 ? 100 : 100 * offset / size;
                    break;
                case "file-saved":
                    FileFinished("已保存 · " + name);
                    break;
                case "file-sent":
                    SentFile(name);
                    break;
                case "file-canceled":
                    FileFinished("文件传输已取消。");
                    break;
                case "file-timeout":
                    FileFinished("文件传输超时，可重新发送。");
                    break;
                case "file-exists":
                    FileFinished("目标位置已有同名文件，请使用新文件名。");
                    break;
                case "file-error":
                    FileFinished("传输失败，请检查文件和路径。单个文件" + (extendedFiles ? "小于 2 GiB。" : "最多 128 MiB。"));
                    break;
            }
        }

        private static double FileNumber(Dictionary<string, object> data, string key)
        {
            object value;
            return data.TryGetValue(key, out value) && value is int ? (int)value : 0;
        }

        private static string FileSize(double size)
        {
            if (size < 1024) return size.ToString("0") + " B";
            if (size < 1024 * 1024) return (size / 1024).ToString("0.0") + " KiB";
            return (size / (1024 * 1024)).ToString("0.0") + " MiB";
        }

        private void FileControls(string detail, bool offer, bool progress)
        {
            Ui<TextBlock>("FileName").Text = (sendingBatch == null ? "" : sendingBatch.Position) + detail;
            bool busy = fileId != null || sendingBatch != null;
            Ui<Button>("SendFile").Visibility = busy ? Visibility.Collapsed : Visibility.Visible;
            Ui<Button>("PasteFiles").Visibility = Ui<Button>("SendFile").Visibility;
            Ui<Button>("SendFolder").Visibility = Ui<Button>("SendFile").Visibility;
            Ui<Button>("SendFile").IsEnabled = true;
            Ui<Button>("AcceptFile").Visibility = offer ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("AcceptFile").IsEnabled = offer;
            Ui<Button>("CancelFile").Visibility = busy ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("CancelFile").IsEnabled = true;
            Ui<Button>("CancelFile").Content = offer ? "拒绝" : sendingBatch != null && sendingBatch.More ? "取消整批" : "取消传输";
            Ui<ProgressBar>("FileProgress").Visibility = progress ? Visibility.Visible : Visibility.Collapsed;
        }

        private void FileFinished(string detail)
        {
            fileId = incomingName = null;
            if (sendingBatch != null) sendingBatch.Dispose();
            sendingBatch = null;
            FileControls(detail, false, false);
        }

        private void ClearFiles()
        {
            fileEpoch = null;
            extendedFiles = false;
            FileFinished("");
            Ui<StackPanel>("FilePanel").Visibility = Visibility.Collapsed;
        }
    }
}
