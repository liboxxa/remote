using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private const int DiagnosticEventLimit = 12;
        private const int DiagnosticByteLimit = 4096;
        private readonly Queue<string> diagnosticEvents = new Queue<string>(DiagnosticEventLimit);
        private Stopwatch diagnosticTimer;
        private string diagnosticStart;
        private string diagnosticScope;
        private string diagnosticMode;
        private string diagnosticLast;
        private Window diagnosticDialog;
        private string DiagnosticPath { get { return Path.Combine(ProfileDirectory, "last-session.txt"); } }

        private void RecordDiagnostic(string label)
        {
            if (diagnosticTimer == null)
            {
                diagnosticTimer = Stopwatch.StartNew();
                diagnosticStart = DateTime.Now.ToString("g", CultureInfo.CurrentCulture);
                diagnosticScope = null;
                int mode = Ui<ComboBox>("ConnectionMode").SelectedIndex;
                diagnosticMode = mode == 2 ? "设备列表" : mode == 1 ? "跨网邀请" : "局域网邀请";
            }
            if (diagnosticEvents.Count == DiagnosticEventLimit) diagnosticEvents.Dequeue();
            diagnosticEvents.Enqueue("+" + (long)diagnosticTimer.Elapsed.TotalSeconds + " 秒  " + label);
        }

        private void FinishDiagnostic(string label)
        {
            FinishTraffic();
            if (diagnosticTimer == null) return;
            diagnosticTimer.Stop();
            RecordDiagnostic(label);
            diagnosticLast = ActiveDiagnostic();
            diagnosticEvents.Clear();
            diagnosticTimer = null;
            if (!rememberSettings) return;

            string candidate = DiagnosticPath + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try
            {
                Directory.CreateDirectory(ProfileDirectory);
                File.WriteAllText(candidate, diagnosticLast, Encoding.UTF8);
                if (File.Exists(DiagnosticPath)) File.Replace(candidate, DiagnosticPath, null);
                else File.Move(candidate, DiagnosticPath);
            }
            catch (Exception error)
            {
                if (!ProfileError(error)) throw;
                Detail("连接诊断已暂存在内存中，无法写入本机记录。");
            }
            finally
            {
                try { File.Delete(candidate); }
                catch (Exception error) { if (!ProfileError(error)) throw; }
            }
        }

        private string ActiveDiagnostic()
        {
            return "开始时间  " + diagnosticStart + "\n连接入口  " + diagnosticMode +
                "\n会话时长  " + (long)diagnosticTimer.Elapsed.TotalSeconds + " 秒" +
                (diagnosticScope == null ? "" : "\n已授权  " + diagnosticScope) +
                "\n\n连接事件\n" + String.Join("\n", diagnosticEvents);
        }

        internal string DiagnosticReport()
        {
            if (diagnosticTimer != null) return ActiveDiagnostic();
            if (diagnosticLast != null || !rememberSettings || !File.Exists(DiagnosticPath)) return diagnosticLast;
            try
            {
                using (var stream = File.OpenRead(DiagnosticPath))
                {
                    if (stream.Length > DiagnosticByteLimit) return null;
                    using (var reader = new StreamReader(stream, ClipboardUtf8)) return reader.ReadToEnd();
                }
            }
            catch (Exception error)
            {
                if (!ProfileError(error) && !(error is DecoderFallbackException)) throw;
                Detail("无法读取本机的连接诊断。");
                return null;
            }
        }

        internal bool ClearDiagnosticReport()
        {
            try
            {
                if (rememberSettings) File.Delete(DiagnosticPath);
                diagnosticLast = null;
                return true;
            }
            catch (Exception error)
            {
                if (!ProfileError(error)) throw;
                Detail("无法清除本机的连接诊断。");
                return false;
            }
        }

        private MenuItem DiagnosticMenuItem()
        {
            var item = new MenuItem { Header = "连接诊断" };
            item.Click += delegate { OpenDiagnostic(); };
            return item;
        }

        private void OpenDiagnostic()
        {
            if (diagnosticDialog != null)
            {
                diagnosticDialog.Activate();
                return;
            }
            var report = DiagnosticReport();
            var prompt = new Window {
                Owner = window, Title = diagnosticTimer == null ? "上次连接诊断" : "连接诊断",
                Width = 500, Height = 370, MinWidth = 380, MinHeight = 275, ShowInTaskbar = false,
                WindowStartupLocation = WindowStartupLocation.CenterOwner, FontFamily = window.FontFamily,
                FontSize = 14, Background = new SolidColorBrush(Color.FromRgb(248, 250, 252))
            };
            var panel = new DockPanel { Margin = new Thickness(16) };
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                Margin = new Thickness(0, 12, 0, 0) };
            DockPanel.SetDock(actions, Dock.Bottom);
            panel.Children.Add(actions);
            if (!String.IsNullOrEmpty(report))
            {
                var copy = new Button { Content = "复制报告", Padding = new Thickness(10, 5, 10, 5) };
                copy.Click += delegate { CopyPrivateText(report, "已复制连接报告。"); prompt.Close(); };
                actions.Children.Add(copy);
                if (diagnosticTimer == null)
                {
                    var clear = new Button { Content = "清除记录", Padding = copy.Padding, Margin = new Thickness(8, 0, 0, 0) };
                    clear.Click += delegate { if (ClearDiagnosticReport()) prompt.Close(); };
                    actions.Children.Add(clear);
                }
            }
            var close = new Button { Content = "关闭", IsCancel = true, Padding = new Thickness(10, 5, 10, 5),
                Margin = new Thickness(8, 0, 0, 0) };
            actions.Children.Add(close);
            panel.Children.Add(new TextBox { IsReadOnly = true, TextWrapping = TextWrapping.Wrap,
                VerticalScrollBarVisibility = ScrollBarVisibility.Auto, Padding = new Thickness(10),
                Text = report ?? "暂无连接报告。" });
            prompt.Content = panel;
            diagnosticDialog = prompt;
            try { prompt.ShowDialog(); }
            finally { diagnosticDialog = null; }
        }
    }
}
