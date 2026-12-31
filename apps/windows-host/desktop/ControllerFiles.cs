using System;
using System.Collections.Generic;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using Microsoft.Win32;

namespace Remote.Desktop
{
    // Handles are scoped to the user's picker selection. A remote offer only
    // supplies the suggested base name. It can never select a local path.
    internal sealed class ControllerFile : IDisposable
    {
        internal const int Limit = 128 * 1024 * 1024;
        internal const int ExtendedLimit = Int32.MaxValue;
        private const int WindowBytes = 16000;
        private FileStream stream;
        private SHA256 hash;
        private string partial, target;
        internal readonly string Id, Name;
        internal readonly bool Incoming;
        internal int Size { get; private set; }
        internal string Digest { get; private set; }
        internal bool Pending, Offered;
        internal volatile bool Canceled;
        internal bool Published { get; private set; }

        internal ControllerFile(string id, string name, int size, bool incoming)
        {
            Id = id;
            Name = name;
            Size = size;
            Incoming = incoming;
        }

        internal static bool ValidName(string name)
        {
            return name != null && name.Length > 0 && name.Length <= 128 && name == name.Trim()
                && Encoding.UTF8.GetByteCount(name) <= 128 && !name.EndsWith(".", StringComparison.Ordinal)
                && name.IndexOfAny(Path.GetInvalidFileNameChars()) < 0
                && !Regex.IsMatch(name, @"[\p{Cc}\p{Cf}]")
                && !Regex.IsMatch(name, @"\A(?:CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|(?:COM|LPT)[0-9¹²³]) *(?:\.|\z)",
                    RegexOptions.IgnoreCase | RegexOptions.CultureInvariant);
        }

        private static string Hex(byte[] data)
        {
            return BitConverter.ToString(data).Replace("-", "").ToLowerInvariant();
        }

        internal void Prepare(string path, int limit = Limit, bool snapshot = false)
        {
            if (stream != null || !ValidName(Path.GetFileName(path)) || !Path.IsPathRooted(path))
                throw new IOException();
            hash = SHA256.Create();
            if (Incoming) {
                if (File.Exists(path) || Directory.Exists(path)) throw new IOException();
                target = path;
                string scratch = Path.Combine(Path.GetDirectoryName(path), ".remote-" + Guid.NewGuid().ToString("N") + ".part");
                stream = new FileStream(scratch, FileMode.CreateNew, FileAccess.Write, FileShare.None);
                partial = scratch;
            } else {
                stream = new FileStream(path, FileMode.Open, FileAccess.Read,
                    snapshot ? FileShare.ReadWrite | FileShare.Delete : FileShare.Read);
                if (stream.Length > limit) throw new IOException();
                Size = (int)stream.Length;
                var chunk = new byte[262144];
                for (int n; (n = stream.Read(chunk, 0, chunk.Length)) > 0;) {
                    if (Canceled) throw new OperationCanceledException();
                    hash.TransformBlock(chunk, 0, n, null, 0);
                }
                hash.TransformFinalBlock(new byte[0], 0, 0);
                Digest = Hex(hash.Hash);
                stream.Position = 0;
            }
        }

        internal object Block(string operation, object payload)
        {
            if (stream == null || !Offered) return false;
            int length = (int)Math.Min(WindowBytes, Size - stream.Position);
            if (operation == "read" && !Incoming && length > 0 && payload is int && (int)payload == length) {
                var bytes = new byte[length];
                for (int offset = 0; offset < length;) {
                    int read = stream.Read(bytes, offset, length - offset);
                    if (read <= 0) return false;
                    offset += read;
                }
                return Convert.ToBase64String(bytes);
            }
            string value = payload as string;
            if (!Incoming || value == null) return false;
            if (operation == "write" && length > 0 && value.Length == 4 * ((length + 2) / 3)) {
                var bytes = Convert.FromBase64String(value);
                if (bytes.Length != length) return false;
                stream.Write(bytes, 0, length);
                hash.TransformBlock(bytes, 0, length, null, 0);
                return true;
            }
            if (operation != "verify" || length != 0 || value.Length != 64) return false;
            hash.TransformFinalBlock(new byte[0], 0, 0);
            if (Hex(hash.Hash) != value) return false;
            stream.Flush(true);
            stream.Close();
            stream = null;
            return true;
        }

        // Called only after rechecking the active transfer on the dispatcher.
        internal void Publish()
        {
            if (stream != null || partial == null || !Incoming) throw new IOException();
            File.Move(partial, target);
            partial = null;
            Published = true;
        }

        public void Dispose()
        {
            if (stream != null) {
                try { stream.Dispose(); } catch (IOException) { }
                stream = null;
            }
            if (hash != null) { hash.Dispose(); hash = null; }
            if (partial != null) {
                try { File.Delete(partial); } catch (SystemException) { }
                partial = null;
            }
        }
    }

    internal sealed partial class ControllerWindow
    {
        private readonly StackPanel filePanel = new StackPanel { Visibility = Visibility.Collapsed };
        private readonly Button sendFile = new Button { Content = "发送文件" };
        private readonly Button sendFolder = new Button { Content = "发送文件夹", ToolTip = "核对目录清单后打包发送 ZIP" };
        private readonly Button pasteFiles = new Button { Content = "粘贴文件或图片", ToolTip = "预览本地文件、文件夹或剪贴板图片，确认后发送" };
        private readonly Button acceptFile = new Button { Content = "选择位置并接收" };
        private readonly Button cancelFile = new Button { Content = "取消传输" };
        private readonly TextBlock fileLabel = new TextBlock { TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(0, 0, 0, 6), FontSize = 13, Foreground = Brushes.DarkSlateGray };
        private readonly ProgressBar fileProgress = new ProgressBar { Height = 5, Maximum = 100 };
        private string fileEpoch = "";
        private ControllerFile transfer;
        private FileBatch controllerBatch;
        private int fileLimit = ControllerFile.Limit;
        private bool FileBusy { get { return transfer != null || controllerBatch != null; } }
        private bool CanOfferFile() { return fileEpoch != "" && sharing && !ended && !PreviewOnly && !FileBusy; }
        private string FileLimitText { get { return fileLimit == ControllerFile.Limit ? "最多 128 MiB" : "小于 2 GiB"; } }

        private void AddFileTools(StackPanel sidebar)
        {
            sidebar.Children.Add(filePanel);
            filePanel.Children.Add(Caption("文件传输"));
            filePanel.Children.Add(fileLabel);
            filePanel.Children.Add(fileProgress);
            foreach (var button in new[] { sendFile, sendFolder, pasteFiles, acceptFile, cancelFile }) {
                button.Margin = new Thickness(0, 5, 0, 0);
                button.Padding = new Thickness(6, 6, 6, 6);
                filePanel.Children.Add(button);
            }
            FileBatch.AcceptDrops(filePanel, CanOfferFile, paths => BeginControllerBatch(paths));
            sendFolder.Click += delegate { PrepareControllerPackage(null, false); };
            pasteFiles.Click += delegate {
                if (!CanOfferFile()) return;
                string epoch = fileEpoch;
                var paths = FileBatch.Paste(this, PrepareControllerPackage);
                if (!CanOfferFile() || epoch != fileEpoch) return;
                if (paths == null) ShowFileStatus("请先复制本地文件、单个文件夹或一张图片。");
                else if (paths.Length > 0) BeginControllerBatch(paths);
            };
            sendFile.Click += delegate {
                if (!CanOfferFile()) return;
                string active = fileEpoch;
                var dialog = FileBatch.Picker("选择发给远端的文件");
                if (dialog.ShowDialog(this) == true && active == fileEpoch && CanOfferFile())
                    BeginControllerBatch(dialog.FileNames);
            };
            acceptFile.Click += async delegate {
                var current = transfer;
                if (current == null || !current.Incoming || current.Offered) return;
                var dialog = new SaveFileDialog { Title = "选择新的文件名和保存位置", FileName = current.Name,
                    AddExtension = false, CheckPathExists = true, OverwritePrompt = false, RestoreDirectory = true };
                if (dialog.ShowDialog(this) == true && transfer == current)
                    await ChooseControllerFile(dialog.FileName, true);
            };
            cancelFile.Click += delegate { CancelControllerFile("已取消传输。"); };
            ShowFileStatus("");
        }

        private void PrepareControllerPackage(string folder, bool picture)
        {
            string epoch = fileEpoch;
            PackageDialog.Show(this, folder, picture, fileLimit, () => epoch == fileEpoch && CanOfferFile(), BeginPreparedBatch);
        }

        private async void BeginPreparedBatch(FileBatch batch)
        {
            if (!CanOfferFile()) { batch.Dispose(); return; }
            controllerBatch = batch;
            await ChooseControllerFile(batch.Next(), false);
        }

        private async void BeginControllerBatch(string[] paths)
        {
            if (!CanOfferFile()) return;
            if (PackageDialog.FolderDrop(paths)) { PrepareControllerPackage(paths[0], false); return; }
            controllerBatch = FileBatch.Create(paths);
            if (controllerBatch == null) { ShowFileStatus("请选择最多 32 个文件，检查文件名是否有效。"); return; }
            await ChooseControllerFile(controllerBatch.Next(), false);
        }

        private void ShowFileStatus(string text, int progress = -1)
        {
            fileLabel.Text = (controllerBatch == null ? "" : controllerBatch.Position) +
                (text.Length != 0 ? text : "可多选或拖到此处 · 单个" + FileLimitText + "，接收方逐个确认。");
            fileProgress.Visibility = progress < 0 ? Visibility.Collapsed : Visibility.Visible;
            if (progress >= 0) fileProgress.Value = progress;
            sendFolder.Visibility = pasteFiles.Visibility = sendFile.Visibility = !FileBusy ? Visibility.Visible : Visibility.Collapsed;
            acceptFile.Visibility = transfer != null && transfer.Incoming && !transfer.Pending && !transfer.Offered
                ? Visibility.Visible : Visibility.Collapsed;
            cancelFile.Visibility = FileBusy && (transfer == null || !transfer.Published) ? Visibility.Visible : Visibility.Collapsed;
            cancelFile.Content = controllerBatch != null && controllerBatch.More ? "取消整批" : "取消传输";
        }

        private void ChangeFileEpoch(string value, int maximum = ControllerFile.Limit)
        {
            if (value != "" && !ClipboardEpoch.IsMatch(value)) return;
            if (value == fileEpoch) return;
            fileEpoch = value;
            fileLimit = maximum == ControllerFile.ExtendedLimit ? maximum : ControllerFile.Limit;
            FinishControllerFile("");
            filePanel.Visibility = value == "" ? Visibility.Collapsed : Visibility.Visible;
        }

        private async void FinishControllerFile(string message, bool sent = false)
        {
            settings.Content = "控制中心";
            var prior = transfer;
            transfer = null;
            var batch = controllerBatch;
            if (!sent || batch == null || !batch.More) controllerBatch = null;
            // A pending worker owns the handle until it returns to the dispatcher.
            if (prior != null) {
                prior.Canceled = true;
                if (!prior.Pending) prior.Dispose();
            }
            if (batch != null && controllerBatch == null) batch.Dispose();
            ShowFileStatus(message);
            if (controllerBatch == null) return;
            await Task.Delay(1250);
            if (controllerBatch != batch || transfer != null || fileEpoch == "" || !sharing || ended || PreviewOnly) return;
            await ChooseControllerFile(batch.Next(), false);
        }

        private void CancelControllerFile(string text)
        {
            if (transfer == null) { FinishControllerFile(text); return; }
            if (transfer.Published) return;
            if (transfer.Incoming || transfer.Offered)
                Post("file-command", new { attempt = generation, op = "cancel", id = transfer.Id, epoch = fileEpoch });
            FinishControllerFile(text);
        }

        private async Task ChooseControllerFile(string path, bool receive)
        {
            if (!sharing || fileEpoch == "" || ended || PreviewOnly) return;
            if (receive) {
                if (transfer == null || !transfer.Incoming || transfer.Pending || transfer.Offered) return;
            } else {
                if (transfer != null) return;
                string name = Path.GetFileName(path);
                if (!ControllerFile.ValidName(name)) {
                    FinishControllerFile("请使用有效的文件名，最长 128 个 UTF-8 字节。");
                    return;
                }
                transfer = new ControllerFile(Guid.NewGuid().ToString("N").Substring(0, 16), name, 0, false);
            }
            var current = transfer;
            int limit = fileLimit;
            current.Pending = true;
            ShowFileStatus("正在准备 · " + current.Name);
            bool snapshot = !receive && controllerBatch != null && controllerBatch.Generated;
            try {
                await Task.Run(() => current.Prepare(path, limit, snapshot));
                if (current != transfer) return;
                current.Offered = true;
                if (receive) {
                    Post("file-command", new { attempt = generation, epoch = fileEpoch, op = "accept", id = current.Id });
                } else {
                    Post("file-command", new { attempt = generation, epoch = fileEpoch, op = "send", id = current.Id,
                        name = current.Name, size = current.Size, digest = current.Digest });
                }
            } catch (SystemException) {
                if (current == transfer)
                    CancelControllerFile(receive ? "无法新建文件。请确认目标目录可写且文件名不重复。" :
                        "无法读取文件。请确认文件可读，单个文件" + FileLimitText + "。");
            } finally {
                current.Pending = false;
                if (current != transfer) current.Dispose();
            }
        }

        private async void HandleFileBlock(string operation, Dictionary<string, object> message)
        {
            var current = transfer;
            object number, payload;
            if (current == null || current.Id != Text(message, "file") || current.Pending || !current.Offered ||
                fileEpoch == "" || fileEpoch != Text(message, "epoch") || !message.TryGetValue("sequence", out number) ||
                !(number is int) || (int)number < 1 || !message.TryGetValue("payload", out payload)) return;
            current.Pending = true;
            object result;
            try {
                result = await Task.Run(() => current.Block(operation, payload));
                if (current == transfer && operation == "verify" && true.Equals(result)) current.Publish();
            } catch (SystemException) {
                result = false;
            } finally {
                current.Pending = false;
                if (current != transfer) current.Dispose();
            }
            if (current == transfer) {
                Post("file-result", new { attempt = generation, epoch = fileEpoch, file = current.Id,
                    sequence = (int)number, result });
            }
        }

        private void HandleTransferEvent(string kind, Dictionary<string, object> message)
        {
            var id = Text(message, "file");
            if (!ClipboardEpoch.IsMatch(id) || fileEpoch == "" || fileEpoch != Text(message, "epoch")) return;
            if (kind == "request") {
                string name = Text(message, "name");
                object size;
                if (PreviewOnly || FileBusy || !ControllerFile.ValidName(name) || !message.TryGetValue("size", out size) ||
                    !(size is int) || (int)size < 0 || (int)size > fileLimit) {
                    Post("file-command", new { attempt = generation, epoch = fileEpoch, op = "cancel", id });
                    return;
                }
                transfer = new ControllerFile(id, name, (int)size, true);
                ShowFileStatus("远端希望发送  " + name + "（" + FileLength(transfer.Size) + "）");
                settings.Content = "控制中心 · 待收文件";
                return;
            }
            if (transfer == null || transfer.Id != id) return;
            switch (kind) {
                case "offered": ShowFileStatus("等待对方接收 · " + transfer.Name); break;
                case "progress":
                    settings.Content = "控制中心";
                    object offset;
                    if (message.TryGetValue("offset", out offset) && offset is int &&
                        (int)offset >= 0 && (int)offset <= transfer.Size) {
                        ShowFileStatus(transfer.Name + "   " + FileLength((int)offset) + " / " + FileLength(transfer.Size),
                            transfer.Size == 0 ? 100 : (int)(100L * (int)offset / transfer.Size));
                    }
                    break;
                case "saved":
                    FinishControllerFile(transfer.Published ? "已保存 · " + transfer.Name : "文件未保存。");
                    break;
                case "sent": FinishControllerFile("对方已接收 · " + transfer.Name, true); break;
                case "canceled": FinishControllerFile("已取消传输。"); break;
                case "timeout": FinishControllerFile("传输超时，请重试。"); break;
                case "error": FinishControllerFile("传输失败，请检查文件和保存位置。"); break;
            }
        }

        private static string FileLength(int bytes)
        {
            return bytes < 1024 ? bytes + " B" : bytes < 1048576 ? (bytes / 1024.0).ToString("0.#") + " KB" :
                (bytes / 1048576.0).ToString("0.##") + " MB";
        }
    }
}
