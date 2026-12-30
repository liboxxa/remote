using System;
using System.Collections.Generic;
using System.IO;
using System.IO.Compression;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Microsoft.Win32.SafeHandles;
using Forms = System.Windows.Forms;

namespace Romate.Desktop
{
    // The generated file has no lifetime beyond the local selection and
    // the file sender. There is no remote path selection or unpack command.
    internal sealed class SessionPackage : IDisposable
    {
        private FileStream output;
        internal readonly string PathName;
        internal Stream Output { get { return output; } }

        internal SessionPackage(string name)
        {
            if (!ControllerFile.ValidName(name)) throw new IOException();
            var scratch = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
                "Romate", "Transfer", Guid.NewGuid().ToString("N"));
            PathName = Path.Combine(scratch, name);
            Directory.CreateDirectory(scratch);
            try {
                output = new FileStream(PathName, FileMode.CreateNew, FileAccess.ReadWrite,
                    FileShare.Read | FileShare.Delete, 65536, FileOptions.DeleteOnClose);
            } catch {
                Dispose();
                throw;
            }
        }

        public void Dispose()
        {
            var stream = Interlocked.Exchange(ref output, null);
            if (stream != null) try { stream.Dispose(); } catch (IOException) { }
            try { Directory.Delete(Path.GetDirectoryName(PathName), false); } catch (SystemException) { }
        }
    }

    internal sealed class PackageSource
    {
        private sealed class Entry
        {
            internal string FullName, Relative;
            internal DateTime Modified;
            internal long Size;
            internal bool Directory;
        }

        private readonly List<Entry> entries = new List<Entry>();
        private int scanned;
        internal int Count { get; private set; }
        internal int Skipped { get; private set; }
        internal long Bytes { get; private set; }
        internal string Name { get; private set; }
        internal string Root { get; private set; }
        internal BitmapSource Pixels { get; private set; }
        internal IEnumerable<string> Names {
            get { foreach (var entry in entries) yield return entry.Relative; }
        }

        private PackageSource() { }

        internal static PackageSource Picture(BitmapSource image)
        {
            if (image == null || image.PixelWidth < 1 || image.PixelHeight < 1 ||
                image.PixelWidth > 8192 || image.PixelHeight > 8192 ||
                (long)image.PixelWidth * image.PixelHeight > 16000000) throw new IOException();
            int width = image.PixelWidth, height = image.PixelHeight;
            var pixels = new byte[width * height * 4];
            var bgra = new FormatConvertedBitmap(image, PixelFormats.Bgra32, null, 0);
            bgra.CopyPixels(pixels, width * 4, 0);
            // Carry only raster pixels into the preview and the PNG.
            var snapshot = BitmapSource.Create(width, height, 96, 96, PixelFormats.Bgra32, null, pixels, width * 4);
            snapshot.Freeze();
            return new PackageSource { Pixels = snapshot, Name = "剪贴板图片-" + DateTime.Now.ToString("yyyyMMdd-HHmmss") + ".png" };
        }

        internal static PackageSource Folder(string path, int limit, CancellationToken cancel)
        {
            cancel.ThrowIfCancellationRequested();
            if (!FileBatch.ValidPaste(new[] { path })) throw new IOException();
            var info = new DirectoryInfo(path);
            if (info.Parent == null) throw new IOException();
            var drive = new DriveInfo(info.Root.FullName);
            if (drive.DriveType != DriveType.Fixed && drive.DriveType != DriveType.Removable) throw new IOException();
            for (var dir = info; dir.Parent != null; dir = dir.Parent) {
                if ((dir.Attributes & FileAttributes.ReparsePoint) != 0) throw new IOException();
            }
            if (Excluded(info)) throw new IOException();
            string name = info.Name + ".zip";
            var source = new PackageSource { Root = info.FullName,
                Name = ControllerFile.ValidName(name) ? name : "文件夹.zip" };
            source.Visit(info, "", limit, 0, cancel);
            if (source.Count == 0) throw new IOException();
            return source;
        }

        private static bool Excluded(FileSystemInfo item)
        {
            return item.Name.StartsWith(".", StringComparison.Ordinal) ||
                (item.Attributes & (FileAttributes.Hidden | FileAttributes.System | FileAttributes.ReparsePoint |
                    FileAttributes.Offline | FileAttributes.Device)) != 0;
        }

        private void Visit(DirectoryInfo folder, string prefix, int limit, int depth, CancellationToken cancel)
        {
            if (depth > 24 || Excluded(folder)) throw new IOException();
            foreach (var item in folder.EnumerateFileSystemInfos()) {
                cancel.ThrowIfCancellationRequested();
                if (++scanned > 2048) throw new IOException();
                if (Excluded(item)) { Skipped++; continue; }
                var relative = prefix + item.Name;
                if (!ControllerFile.ValidName(item.Name) || relative.Length > 240) throw new IOException();
                var child = item as DirectoryInfo;
                if (child != null) {
                    entries.Add(new Entry { Directory = true, Relative = relative + "/", FullName = child.FullName });
                    Visit(child, relative + "/", limit, depth + 1, cancel);
                } else {
                    var file = (FileInfo)item;
                    if (file.Length < 0 || file.Length > limit - Bytes) throw new IOException();
                    entries.Add(new Entry { FullName = file.FullName, Relative = relative,
                        Size = file.Length, Modified = file.LastWriteTimeUtc });
                    Bytes += file.Length;
                    Count++;
                }
            }
        }

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern uint GetFinalPathNameByHandle(SafeFileHandle handle, StringBuilder path, uint length, uint flags);

        private static void Copy(Entry entry, Stream target, byte[] buffer, CancellationToken cancel)
        {
            var file = new FileInfo(entry.FullName);
            if (Excluded(file) || file.LastWriteTimeUtc != entry.Modified) throw new IOException();
            using (var input = new FileStream(file.FullName, FileMode.Open, FileAccess.Read, FileShare.Read)) {
                // A parent directory could have been replaced by a junction
                // since the user inspected the list. Check the opened handle.
                var actual = new StringBuilder(1024);
                uint length = GetFinalPathNameByHandle(input.SafeFileHandle, actual, (uint)actual.Capacity, 0);
                file.Refresh();
                if (length == 0 || length >= actual.Capacity ||
                    !String.Equals(actual.ToString(), @"\\?\" + file.FullName, StringComparison.OrdinalIgnoreCase) ||
                    input.Length != entry.Size || file.LastWriteTimeUtc != entry.Modified || Excluded(file)) throw new IOException();
                for (int n; (n = input.Read(buffer, 0, buffer.Length)) != 0;) {
                    cancel.ThrowIfCancellationRequested();
                    target.Write(buffer, 0, n);
                }
                if (input.Position != entry.Size) throw new IOException();
            }
        }

        internal SessionPackage Prepare(int limit, CancellationToken cancel)
        {
            cancel.ThrowIfCancellationRequested();
            if (Bytes > limit) throw new IOException();
            var package = new SessionPackage(Name);
            try {
                if (Pixels != null) {
                    var png = new PngBitmapEncoder();
                    png.Frames.Add(BitmapFrame.Create(Pixels));
                    png.Save(package.Output);
                } else {
                    var buffer = new byte[128 * 1024];
                    using (var zip = new ZipArchive(package.Output, ZipArchiveMode.Create, true, Encoding.UTF8)) {
                        foreach (var entry in entries) {
                            cancel.ThrowIfCancellationRequested();
                            var item = zip.CreateEntry(entry.Relative, CompressionLevel.Fastest);
                            if (!entry.Directory) using (var output = item.Open()) Copy(entry, output, buffer, cancel);
                            if (package.Output.Length > limit) throw new IOException();
                        }
                    }
                }
                package.Output.Flush();
                if (package.Output.Length > limit) throw new IOException();
                cancel.ThrowIfCancellationRequested();
                return package;
            } catch {
                package.Dispose();
                throw;
            }
        }
    }

    internal static class PackageDialog
    {
        private static readonly HashSet<Window> Active = new HashSet<Window>();

        private sealed class Handle : Forms.IWin32Window
        {
            private readonly Window parent;
            internal Handle(Window owner) { parent = owner; }
            IntPtr Forms.IWin32Window.Handle { get { return new WindowInteropHelper(parent).Handle; } }
        }

        internal static bool FolderDrop(string[] selection)
        {
            return selection != null && selection.Length == 1 && FileBatch.ValidPaste(selection) &&
                Directory.Exists(selection[0]);
        }

        internal static void Show(Window owner, string folder, bool picture, int limit,
            Func<bool> available, Action<FileBatch> send)
        {
            if (!available() || !Active.Add(owner)) return;
            bool visible = false;
            try {
                if (!picture && folder == null) {
                    using (var chooser = new Forms.FolderBrowserDialog {
                        Description = "选择本地文件夹，核对内容后发送 ZIP", ShowNewFolderButton = false }) {
                        if (chooser.ShowDialog(new Handle(owner)) != Forms.DialogResult.OK || !available()) return;
                        folder = chooser.SelectedPath;
                    }
                }
                visible = Preview(owner, folder, picture, limit, available, send);
            } catch (SystemException) {
                if (owner.IsVisible && available()) MessageBox.Show(owner, "无法打开预览。请重新选择。", "文件传输");
            } finally {
                if (!visible) Active.Remove(owner);
            }
        }

        private static bool Preview(Window owner, string folder, bool picture, int limit,
            Func<bool> available, Action<FileBatch> send)
        {
            var dialog = new Window {
                Title = picture ? "粘贴图片" : "发送文件夹", Owner = owner, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                Width = Math.Min(535, SystemParameters.WorkArea.Width), Height = Math.Min(448, SystemParameters.WorkArea.Height),
                Background = Brushes.White, FontFamily = owner.FontFamily, FontSize = 14, ShowInTaskbar = false
            };
            var body = new DockPanel { Margin = new Thickness(20) };
            var title = new TextBlock { Text = picture ? "核对剪贴板图片" : "核对文件夹内容", FontSize = 19,
                FontWeight = FontWeights.SemiBold, Margin = new Thickness(0, 0, 0, 7) };
            var detail = new TextBlock { Text = picture ? "正在读取图片…" : "正在检查所选文件夹…",
                TextWrapping = TextWrapping.Wrap, Foreground = Brushes.DarkSlateGray, Margin = new Thickness(0, 4, 0, 10) };
            var options = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                Margin = new Thickness(0, 14, 0, 0) };
            var cancel = new Button { Content = "取消", Padding = new Thickness(18, 6, 18, 6) };
            var confirm = new Button { Content = picture ? "发送 PNG 图片" : "打包并发送 ZIP", IsEnabled = false,
                Margin = new Thickness(12, 0, 0, 0), Padding = cancel.Padding };
            var area = new Border { Background = Brushes.AliceBlue, Padding = new Thickness(8) };
            DockPanel.SetDock(title, Dock.Top); body.Children.Add(title);
            DockPanel.SetDock(detail, Dock.Top); body.Children.Add(detail);
            DockPanel.SetDock(options, Dock.Bottom); body.Children.Add(options);
            options.Children.Add(cancel); options.Children.Add(confirm);
            body.Children.Add(area);
            dialog.Content = body;
            var watch = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(300) };
            var stop = new CancellationTokenSource();
            var token = stop.Token;
            PackageSource source = null;
            cancel.Click += delegate { dialog.Close(); };
            watch.Tick += delegate { if (!owner.IsVisible || !available()) dialog.Close(); };
            dialog.Closed += delegate {
                watch.Stop();
                stop.Cancel();
                stop.Dispose();
                Active.Remove(owner);
            };
            dialog.Loaded += async delegate {
                if (token.IsCancellationRequested || !available()) return;
                try {
                    if (picture) {
                        source = PackageSource.Picture(Clipboard.GetImage());
                        area.Child = new Image { Source = source.Pixels, Stretch = Stretch.Uniform };
                        detail.Text = source.Pixels.PixelWidth + " × " + source.Pixels.PixelHeight + " 像素 · 作为文件发送，等待对方接收。";
                    } else {
                        source = await Task.Run(() => PackageSource.Folder(folder, limit, token));
                        if (token.IsCancellationRequested || !available()) return;
                        area.Child = new ListBox { ItemsSource = source.Names, BorderThickness = new Thickness(0) };
                        detail.Text = source.Root + "\n" + source.Count + " 个文件，共 " +
                            (source.Bytes / 1048576.0).ToString("0.##") + " MiB。跳过隐藏项、链接等 " +
                            source.Skipped + " 项。接收方需确认保存压缩包。";
                    }
                    confirm.IsEnabled = true;
                } catch (SystemException) {
                    detail.Text = picture ? "请先复制一张不超过 1600 万像素的图片。" :
                        "请选择可读的本地普通文件夹。最多检查 2048 项，内容不能超过单个文件大小限制。";
                }
            };
            confirm.Click += async delegate {
                if (token.IsCancellationRequested || !confirm.IsEnabled || !available() || source == null) return;
                confirm.IsEnabled = false;
                detail.Text = "正在准备 " + source.Name + "…";
                SessionPackage package = null;
                try {
                    package = await Task.Run(() => source.Prepare(limit, token));
                    if (token.IsCancellationRequested || !available()) return;
                    var batch = FileBatch.Snapshot(package);
                    dialog.Close();
                    if (!available()) return;
                    send(batch);
                    package = null;
                } catch (SystemException) {
                    detail.Text = "文件已改变、无法访问或超出大小限制，请重新选择。";
                } finally {
                    if (package != null) package.Dispose();
                }
            };
            dialog.Show();
            if (token.IsCancellationRequested) return false;
            watch.Start();
            return true;
        }
    }
}
