using System;
using System.Collections.Generic;
using System.IO;
using System.Text;
using System.Text.RegularExpressions;
using System.Windows;
using System.Windows.Controls;
using Microsoft.Win32;

namespace Romate.Desktop
{
    internal sealed partial class DesktopHost
    {
        private string fileEpoch;
        private string fileId;
        private string incomingName;

        private void WireFilePanel()
        {
            Ui<Button>("SendFile").Click += delegate { ChooseOutgoingFile(); };
            Ui<Button>("AcceptFile").Click += delegate { ChooseIncomingLocation(); };
            Ui<Button>("CancelFile").Click += delegate {
                if (fileId != null) SendCommand("file cancel " + fileId);
            };
        }

        private void ChooseOutgoingFile()
        {
            var epoch = fileEpoch;
            if (epoch == null || fileId != null) return;
            var chooser = new OpenFileDialog {
                Title = "选择发给 Android 的文件", CheckFileExists = true, Multiselect = false, RestoreDirectory = true
            };
            if (chooser.ShowDialog(window) == true && epoch == fileEpoch && fileId == null)
            {
                Ui<Button>("SendFile").IsEnabled = false;
                SendPath("send", epoch, chooser.FileName);
            }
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
                case "file-request":
                    incomingName = name;
                    fileId = id;
                    FileControls(name + " · " + FileSize(size), true, false);
                    break;
                case "file-offered":
                    fileId = id;
                    FileControls("等待 Android 接收 · " + name, false, false);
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
                    FileFinished("Android 已接收 · " + name);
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
                    FileFinished("文件传输失败。请选择可读写的位置，单个文件最多 128 MiB。");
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
            Ui<TextBlock>("FileName").Text = detail;
            Ui<Button>("SendFile").Visibility = fileId == null ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("SendFile").IsEnabled = true;
            Ui<Button>("AcceptFile").Visibility = offer ? Visibility.Visible : Visibility.Collapsed;
            Ui<Button>("AcceptFile").IsEnabled = offer;
            Ui<Button>("CancelFile").Visibility = fileId == null ? Visibility.Collapsed : Visibility.Visible;
            Ui<Button>("CancelFile").Content = offer ? "拒绝" : "取消传输";
            Ui<ProgressBar>("FileProgress").Visibility = progress ? Visibility.Visible : Visibility.Collapsed;
        }

        private void FileFinished(string detail)
        {
            fileId = incomingName = null;
            FileControls(detail, false, false);
        }

        private void ClearFiles()
        {
            fileEpoch = null;
            FileFinished("");
            Ui<StackPanel>("FilePanel").Visibility = Visibility.Collapsed;
        }
    }
}
