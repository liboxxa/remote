using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;

namespace Remote.Desktop
{
    // Local commands only. A shortcut cannot contain text, paths or an input sequence.
    internal sealed class ControllerKeys
    {
        private const string FileName = "controller-keys.txt";
        private static readonly string[][] Options = {
            new [] { "previous-screen", "上一个屏幕", "Ctrl+Alt+ArrowLeft" },
            new [] { "next-screen", "下一个屏幕", "Ctrl+Alt+ArrowRight" },
            new [] { "fullscreen", "切换全屏", "Ctrl+Alt+KeyF" },
            new [] { "mini", "进入或退出小窗", "Ctrl+Alt+KeyU" },
            new [] { "panel", "展开或收起控制中心", "" },
            new [] { "diagnostics", "查看网络状态", "" },
            new [] { "files", "打开文件传输", "" },
            new [] { "audio", "静音或播放声音", "" },
            new [] { "next-window", "下一个远控窗口", "" },
            new [] { "desktop", "被控端显示桌面", "" },
            new [] { "windows", "被控端任务视图", "" },
            new [] { "disconnect", "断开当前连接", "" }
        };
        private readonly Dictionary<string, string> codes = Options.ToDictionary(o => o[0], o => o[2]);
        private static readonly Dictionary<string, string> names = KeyNames();

        private static Dictionary<string, string> KeyNames()
        {
            var set = new Dictionary<string, string> {
                { "ArrowLeft", "←" }, { "ArrowRight", "→" }, { "ArrowUp", "↑" }, { "ArrowDown", "↓" },
                { "Enter", "Enter" }, { "Home", "Home" }, { "End", "End" },
                { "PageDown", "PageDown" }, { "PageUp", "PageUp" }
            };
            for (int i = 0; i < 26; i++) set["Key" + (char)('A'+i)] = ((char)('A'+i)).ToString();
            for (int i = 0; i < 10; i++) set["Digit" + i] = i.ToString();
            for (int i = 1; i <= 12; i++) set["F" + i] = "F" + i;
            return set;
        }

        internal static string Chord(Key key, ModifierKeys modifiers)
        {
            if ((modifiers & ModifierKeys.Windows) != 0 || key == Key.F4 && (modifiers & ModifierKeys.Alt) != 0) return "";
            string code;
            if (key >= Key.A && key <= Key.Z) code = "Key" + key;
            else if (key >= Key.D0 && key <= Key.D9) code = "Digit" + (key - Key.D0);
            else if (key >= Key.Left && key <= Key.Down) code = "Arrow" + key;
            else if (key == Key.Enter) code = "Enter";
            else if (key == Key.PageUp || key == Key.PageDown) code = key == Key.PageUp ? "PageUp" : "PageDown";
            else code = key.ToString();
            if (!names.ContainsKey(code) || modifiers == ModifierKeys.None && !code.StartsWith("F")) return "";
            return ((modifiers & ModifierKeys.Control) != 0 ? "Ctrl+" : "") +
                ((modifiers & ModifierKeys.Alt) != 0 ? "Alt+" : "") +
                ((modifiers & ModifierKeys.Shift) != 0 ? "Shift+" : "") + code;
        }

        internal string Label(string action)
        {
            string value = codes[action];
            if (value == "") return "未设置";
            int i = value.LastIndexOf('+') + 1;
            return value.Substring(0, i) + names[value.Substring(i)];
        }

        internal Dictionary<string, string> Bindings()
        {
            return codes.Where(k => k.Value != "").ToDictionary(k => k.Value, k => k.Key);
        }

        internal bool Assign(string action, string chord)
        {
            if (!codes.ContainsKey(action)) return false;
            if (chord != "") {
                if (codes.Any(p => p.Key != action && p.Value == chord)) return false;
                var suffix = chord;
                foreach (var prefix in new [] { "Ctrl+", "Alt+", "Shift+" })
                    if (suffix.StartsWith(prefix, StringComparison.Ordinal)) suffix = suffix.Substring(prefix.Length);
                if (!names.ContainsKey(suffix) || suffix == chord && !suffix.StartsWith("F") ||
                    suffix == "F4" && chord.Contains("Alt+")) return false;
            }
            codes[action] = chord;
            return true;
        }

        internal static ControllerKeys Read(string profile)
        {
            var settings = new ControllerKeys();
            try {
                var file = new FileInfo(Path.Combine(profile, FileName));
                if (!file.Exists || file.Length > 4096) return settings;
                string[] rows = File.ReadAllLines(file.FullName);
                var seen = new HashSet<string>();
                foreach (var row in rows) {
                    int pos = row.IndexOf('=');
                    if (pos < 1) return new ControllerKeys();
                    string action = row.Substring(0, pos);
                    if (!seen.Add(action) || !settings.Assign(action, "")) return new ControllerKeys();
                }
                foreach (var row in rows) {
                    int pos = row.IndexOf('=');
                    if (!settings.Assign(row.Substring(0, pos), row.Substring(pos+1))) return new ControllerKeys();
                }
            } catch (IOException) { return new ControllerKeys(); }
              catch (UnauthorizedAccessException) { return new ControllerKeys(); }
            return settings;
        }

        internal void Save(string profile)
        {
            Directory.CreateDirectory(profile);
            string target = Path.Combine(profile, FileName);
            string tmp = target + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                File.WriteAllLines(tmp, codes.Select(k => k.Key + "=" + k.Value));
                if (File.Exists(target)) File.Replace(tmp, target, null);
                else File.Move(tmp, target);
            } finally {
                if (File.Exists(tmp)) File.Delete(tmp);
            }
        }

        internal static void Edit(Window owner, string profile)
        {
            var current = Read(profile);
            var dialog = new Window {
                Owner = owner, Title = "键盘 · 功能快捷键", Width = 492, Height = Math.Min(730, SystemParameters.WorkArea.Height),
                MinWidth = 414, MinHeight = 350, ShowInTaskbar = false, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                FontFamily = owner.FontFamily, FontSize = 14, Background = Brushes.White
            };
            var panel = new DockPanel { Margin = new Thickness(24, 20, 24, 20) };
            dialog.Content = panel;
            var top = new StackPanel();
            DockPanel.SetDock(top, Dock.Top);
            panel.Children.Add(top);
            top.Children.Add(new TextBlock { Text = "功能快捷键", FontWeight = FontWeights.SemiBold, FontSize = 22 });
            top.Children.Add(new TextBlock { Text = "仅在远控窗口内生效。可用 Ctrl、Alt、Shift 组合，也可单独使用 F1 至 F12。",
                TextWrapping = TextWrapping.Wrap, Foreground = Brushes.SlateGray, Margin = new Thickness(0, 8, 0, 8) });
            var note = new TextBlock { Text = "点击快捷键后，按下要使用的组合。", Foreground = Brushes.RoyalBlue,
                Margin = new Thickness(0, 6, 0, 10), TextWrapping = TextWrapping.Wrap };
            top.Children.Add(note);
            var bottom = new DockPanel { LastChildFill = false, Margin = new Thickness(0, 15, 0, 0) };
            DockPanel.SetDock(bottom, Dock.Bottom);
            panel.Children.Add(bottom);
            var reset = new Button { Content = "还原默认", Padding = new Thickness(12,7,12,7) };
            var save = new Button { Content = "保存", Background = Brushes.RoyalBlue, Foreground = Brushes.White,
                Padding = new Thickness(25,7,25,7), BorderThickness = new Thickness(0) };
            var cancel = new Button { Content = "取消", IsCancel = true, Padding = new Thickness(14,7,14,7), Margin = new Thickness(0,0,8,0) };
            bottom.Children.Add(reset);
            DockPanel.SetDock(save, Dock.Right); bottom.Children.Add(save);
            DockPanel.SetDock(cancel, Dock.Right); bottom.Children.Add(cancel);
            var rows = new StackPanel();
            panel.Children.Add(new ScrollViewer { Content = rows, VerticalScrollBarVisibility = ScrollBarVisibility.Auto });
            var buttons = new Dictionary<string, Button>();
            string editing = null;
            Action refresh = delegate {
                foreach (var pair in buttons) pair.Value.Content = pair.Key == editing ? "请按键…" : current.Label(pair.Key);
            };
            foreach (var option in Options) {
                string key = option[0];
                var row = new DockPanel { Margin = new Thickness(0, 4, 4, 4) };
                var clear = new Button { Content = "清空", Padding = new Thickness(9, 5, 9, 5),
                    Background = Brushes.Transparent, BorderThickness = new Thickness(0), Foreground = Brushes.SlateGray };
                clear.Click += delegate { current.Assign(key, ""); editing = null; refresh(); note.Text = "保存后生效。"; };
                DockPanel.SetDock(clear, Dock.Right); row.Children.Add(clear);
                var edit = new Button { Width = 156, Padding = new Thickness(4, 7, 4, 7), Background = Brushes.AliceBlue,
                    BorderBrush = Brushes.LightSteelBlue };
                System.Windows.Automation.AutomationProperties.SetName(edit, option[1]);
                buttons.Add(key, edit);
                edit.Click += delegate { editing = key; refresh(); note.Text = "正在录入“" + option[1] + "”，按 Esc 取消录入。"; };
                DockPanel.SetDock(edit, Dock.Right); row.Children.Add(edit);
                row.Children.Add(new TextBlock { Text = option[1], VerticalAlignment = VerticalAlignment.Center });
                rows.Children.Add(row);
            }
            refresh();
            dialog.PreviewKeyDown += delegate(object sender, KeyEventArgs e) {
                if (editing == null) return;
                Key key = e.Key == Key.System ? e.SystemKey : e.Key;
                if (key == Key.F4 && Keyboard.Modifiers == ModifierKeys.Alt) return;
                e.Handled = true;
                if (e.IsRepeat || key == Key.LeftCtrl || key == Key.RightCtrl || key == Key.LeftAlt ||
                    key == Key.RightAlt || key == Key.LeftShift || key == Key.RightShift) return;
                if (key == Key.Escape) note.Text = "已取消录入。";
                else {
                    string chord = Chord(key, Keyboard.Modifiers);
                    if (chord == "") { note.Text = "请使用组合键或 F1 至 F12。"; return; }
                    if (!current.Assign(editing, chord)) { note.Text = "已用于其他功能，请清空原快捷键或换一个组合。"; return; }
                    note.Text = current.Label(editing) + " 已录入，保存后生效。";
                }
                editing = null;
                refresh();
            };
            reset.Click += delegate { current = new ControllerKeys(); editing = null; refresh(); note.Text = "已还原默认值，保存后生效。"; };
            save.Click += delegate {
                try { current.Save(profile); }
                catch (IOException) { note.Text = "保存失败，请检查设置目录是否可用。"; return; }
                catch (UnauthorizedAccessException) { note.Text = "无法写入本机设置目录。"; return; }
                foreach (var view in Application.Current.Windows.OfType<ControllerWindow>())
                    view.UpdateControllerKeys(profile, current);
                dialog.DialogResult = true;
            };
            dialog.ShowDialog();
        }
    }

    internal sealed partial class DesktopHost
    {
        private MenuItem ControllerKeyMenuItem()
        {
            var item = new MenuItem { Header = "键盘 · 功能快捷键" };
            item.Click += delegate { ControllerKeys.Edit(window, ProfileDirectory); };
            return item;
        }
    }

    internal sealed partial class ControllerWindow
    {
        private Dictionary<string, string> keyBindings;

        internal void UpdateControllerKeys(string directory, ControllerKeys keys)
        {
            if (profile != directory || ended) return;
            keyBindings = keys.Bindings();
            Post("controller-keys", keyBindings);
            fullScreen.ToolTip = "切换全屏  " + keys.Label("fullscreen");
            mini.ToolTip = "小窗仅观看  " + keys.Label("mini");
            restore.ToolTip = "退出小窗  " + keys.Label("mini");
            settings.ToolTip = "控制中心  " + keys.Label("panel");
        }

        private void LocalKeyDown(object sender, KeyEventArgs e)
        {
            if (!sharing || browser.IsKeyboardFocusWithin || Keyboard.FocusedElement is TextBoxBase) return;
            var chord = ControllerKeys.Chord(e.Key == Key.System ? e.SystemKey : e.Key, Keyboard.Modifiers);
            if (!keyBindings.ContainsKey(chord)) return;
            e.Handled = true;
            if (!e.IsRepeat) RunLocalKey(chord);
        }

        private void RunLocalKey(string chord)
        {
            string action;
            if (!sharing || ended || closingBrowser || !keyBindings.TryGetValue(chord, out action)) return;
            Post("release", null);
            if (action == "mini") { ToggleMini(); return; }
            if (action == "next-window") {
                var windows = Application.Current.Windows.OfType<ControllerWindow>().Where(w => w.sharing && !w.ended && w.wall == null).ToList();
                if (windows.Count > 1) windows[(windows.IndexOf(this) + 1) % windows.Count].ShowController();
                return;
            }
            if (action == "disconnect") { Finish("已断开。", true); return; }
            if (PreviewOnly) return;
            switch (action) {
                case "fullscreen": ToggleFullScreen(); break;
                case "previous-screen": SelectScreen(AdjacentScreen(-1)); break;
                case "next-screen": SelectScreen(AdjacentScreen(1)); break;
                case "panel": settings.IsChecked = settings.IsChecked != true; break;
                case "diagnostics": settings.IsChecked = true; details.BringIntoView(); break;
                case "files":
                    settings.IsChecked = true;
                    if (filePanel.Visibility == Visibility.Visible) filePanel.BringIntoView();
                    else status.Text = "本次连接未授权文件传输。";
                    break;
                case "audio":
                    if (sound.IsEnabled) sound.IsChecked = sound.IsChecked != true;
                    break;
                case "desktop": case "windows": SendDesktopAction(action); break;
            }
        }
    }
}
