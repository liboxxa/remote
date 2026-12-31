using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using Microsoft.Win32;

namespace Remote.Desktop
{
    // The host never receives an image or a lock request from a controller.
    // This file contains only a bounded thumbnail and a local preference.
    internal sealed class PrivacyPreferences
    {
        private const int Width = 1280, Height = 720;
        private const int MaxBytes = 10 + Width * Height * 4;
        internal bool LockAfter;
        internal BitmapSource Background;

        internal static string Location(string directory)
        {
            return Path.Combine(directory, "privacy-screen.dpapi");
        }

        internal static BitmapSource Thumbnail(string path)
        {
            using (var file = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read))
            {
                if (file.Length < 8 || file.Length > 16 * 1024 * 1024)
                    throw new InvalidDataException("图片须小于 16 MiB。");
                var decoder = BitmapDecoder.Create(file, BitmapCreateOptions.DelayCreation |
                    BitmapCreateOptions.IgnoreColorProfile, BitmapCacheOption.OnDemand);
                if (!(decoder is PngBitmapDecoder || decoder is JpegBitmapDecoder) || decoder.Frames.Count != 1)
                    throw new InvalidDataException("请选择单张 PNG 或 JPEG 图片。");
                var frame = decoder.Frames[0];
                int w = frame.PixelWidth, h = frame.PixelHeight;
                if (w < 1 || h < 1 || w > 12000 || h > 12000 || (long)w * h > 32000000)
                    throw new InvalidDataException("图片尺寸过大。");
                var converted = new FormatConvertedBitmap(frame, PixelFormats.Pbgra32, null, 0);
                double scale = Math.Min(1.0, Math.Min((double)Width / w, (double)Height / h));
                int width = Math.Max(1, (int)(w * scale)), height = Math.Max(1, (int)(h * scale));
                var image = new RenderTargetBitmap(width, height, 96, 96, PixelFormats.Pbgra32);
                var drawing = new DrawingVisual();
                using (var dc = drawing.RenderOpen())
                {
                    var rect = new Rect(0, 0, width, height);
                    dc.DrawRectangle(Brushes.Black, null, rect);
                    dc.DrawImage(converted, rect);
                }
                image.Render(drawing);
                image.Freeze();
                return image;
            }
        }

        internal static PrivacyPreferences Read(string directory)
        {
            var options = new PrivacyPreferences();
            var file = new FileInfo(Location(directory));
            if (!file.Exists) return options;
            if (file.Length > MaxBytes + 4096 || (file.Attributes & FileAttributes.ReparsePoint) != 0)
                throw new InvalidDataException("隐私设置文件无效。");
            byte[] sealedBytes;
            using (var input = new FileStream(file.FullName, FileMode.Open, FileAccess.Read, FileShare.Read))
            {
                if (input.Length == 0 || input.Length > MaxBytes + 4096) throw new InvalidDataException();
                sealedBytes = new BinaryReader(input).ReadBytes((int)input.Length);
            }
            var data = ProtectedData.Unprotect(sealedBytes, null, DataProtectionScope.CurrentUser);
            try
            {
                if (data.Length < 10 || BitConverter.ToUInt32(data, 0) != 0x31505052 || data[4] > 1 || data[5] != 0)
                    throw new InvalidDataException();
                int w = BitConverter.ToUInt16(data, 6), h = BitConverter.ToUInt16(data, 8);
                if (w > Width || h > Height || (w == 0) != (h == 0) || data.Length != 10 + w * h * 4)
                    throw new InvalidDataException();
                if (w != 0)
                {
                    var image = new WriteableBitmap(w, h, 96, 96, PixelFormats.Pbgra32, null);
                    image.WritePixels(new Int32Rect(0, 0, w, h), data, w * 4, 10);
                    image.Freeze();
                    options.Background = image;
                }
                options.LockAfter = data[4] == 1;
                return options;
            }
            finally { Array.Clear(data, 0, data.Length); }
        }

        internal void Save(string directory)
        {
            int width = Background == null ? 0 : Background.PixelWidth;
            int height = Background == null ? 0 : Background.PixelHeight;
            if (width > Width || height > Height || (Background != null && Background.Format != PixelFormats.Pbgra32))
                throw new InvalidDataException();
            var data = new byte[10 + width * height * 4];
            string path = Location(directory), temp = path + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try
            {
                Directory.CreateDirectory(directory);
                BitConverter.GetBytes(0x31505052).CopyTo(data, 0);
                data[4] = LockAfter ? (byte)1 : (byte)0;
                BitConverter.GetBytes((ushort)width).CopyTo(data, 6);
                BitConverter.GetBytes((ushort)height).CopyTo(data, 8);
                if (Background != null) Background.CopyPixels(data, width * 4, 10);
                File.WriteAllBytes(temp, ProtectedData.Protect(data, null, DataProtectionScope.CurrentUser));
                if (File.Exists(path)) File.Replace(temp, path, null);
                else File.Move(temp, path);
            }
            finally
            {
                Array.Clear(data, 0, data.Length);
                try { File.Delete(temp); } catch (IOException) { } catch (UnauthorizedAccessException) { }
            }
        }
    }

    internal sealed partial class DesktopHost
    {
        [DllImport("user32.dll")]
        private static extern bool LockWorkStation();

        internal Func<bool> RequestLocalLock = LockWorkStation;
        private bool lockAfterControl, lockArmed;
        private int sessionGeneration;

        private bool CanChangePrivacy
        {
            get { return rememberSettings && !exitRequested && pendingInstall == null &&
                (!running || (!stopping && Ui<TextBlock>("StateLabel").Text == "在线")); }
        }

        private void LoadPrivacyPreferences()
        {
            try { lockAfterControl = PrivacyPreferences.Read(ProfileDirectory).LockAfter; }
            catch (Exception error) { if (!PrivacyError(error)) throw; }
        }

        private static bool PrivacyError(Exception error)
        {
            return ProfileError(error) || error is InvalidDataException || error is NotSupportedException ||
                error is FormatException || error is ExternalException;
        }

        private void FinishControl()
        {
            if (!lockArmed) return;
            lockArmed = false;
            if (!RequestLocalLock()) Detail("Windows 未接受会话结束后的锁屏请求，请在本机检查。");
        }

        private MenuItem PrivacyMenuItem()
        {
            var item = new MenuItem { Header = "隐私屏与结束锁屏", IsEnabled = CanChangePrivacy };
            item.Click += delegate { EditPrivacy(); };
            return item;
        }

        private void EditPrivacy()
        {
            if (!CanChangePrivacy) return;
            int generation = sessionGeneration;
            PrivacyPreferences options;
            try { options = PrivacyPreferences.Read(ProfileDirectory); }
            catch (Exception error)
            {
                if (!PrivacyError(error)) throw;
                options = new PrivacyPreferences();
            }
            var dialog = new Window { Owner = window, Title = "隐私屏与结束锁屏", FontFamily = window.FontFamily,
                Width = 480, SizeToContent = SizeToContent.Height, ResizeMode = ResizeMode.NoResize,
                WindowStartupLocation = WindowStartupLocation.CenterOwner, ShowInTaskbar = false,
                Background = Brushes.White, FontSize = 14 };
            var body = new StackPanel { Margin = new Thickness(24, 20, 24, 22) };
            body.Children.Add(new TextBlock { Text = "隐私屏背景", FontWeight = FontWeights.SemiBold, FontSize = 19 });
            var image = new Image { Source = options.Background, Opacity = 0.32, Stretch = Stretch.UniformToFill };
            var preview = new Grid { Background = Brushes.Black, Height = 146, Margin = new Thickness(0, 12, 0, 12), ClipToBounds = true };
            preview.Children.Add(image);
            preview.Children.Add(new TextBlock { Text = "此电脑正在被远程控制\n\n按 Ctrl + Alt + Shift + P 退出隐私屏",
                TextAlignment = TextAlignment.Center, Foreground = Brushes.White, VerticalAlignment = VerticalAlignment.Center });
            body.Children.Add(preview);
            var actions = new StackPanel { Orientation = Orientation.Horizontal };
            var choose = new Button { Content = "选择本机图片", Padding = new Thickness(13, 5, 13, 5) };
            var clear = new Button { Content = "恢复黑色", Padding = choose.Padding, Margin = new Thickness(10, 0, 0, 0) };
            actions.Children.Add(choose); actions.Children.Add(clear); body.Children.Add(actions);
            var note = new TextBlock { Text = "选择 PNG 或 JPEG。只在本机保存缩小后的图片。退出和断开提示始终可见。", TextWrapping = TextWrapping.Wrap,
                Foreground = Brushes.DimGray, Margin = new Thickness(0, 12, 0, 18) };
            body.Children.Add(note);
            clear.Click += delegate { image.Source = null; options.Background = null; };
            choose.Click += delegate {
                var file = new OpenFileDialog { Title = "选择隐私屏背景", Filter = "图片|*.jpg;*.jpeg;*.png", Multiselect = false };
                if (file.ShowDialog(dialog) != true || !CanChangePrivacy || sessionGeneration != generation) return;
                try { options.Background = PrivacyPreferences.Thumbnail(file.FileName); image.Source = options.Background; }
                catch (Exception error) {
                    if (!PrivacyError(error)) throw;
                    note.Text = "无法载入图片。请选择 16 MiB 以内、最多 3200 万像素的 PNG 或 JPEG。";
                }
            };
            var check = new CheckBox { Content = "本机被控结束后自动锁定 Windows", IsChecked = options.LockAfter };
            body.Children.Add(check);
            body.Children.Add(new TextBlock { Text = "仅对允许键鼠控制的会话生效。仅观看、短暂掉线和切换线路不会锁屏。", TextWrapping = TextWrapping.Wrap,
                Foreground = Brushes.DimGray, Margin = new Thickness(0, 6, 0, 18) });
            var footer = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };
            var cancel = new Button { Content = "取消", IsCancel = true, Width = 82, Height = 34 };
            var confirm = new Button { Content = "保存", Style = window.TryFindResource("Primary") as Style,
                Margin = new Thickness(12, 0, 0, 0), Width = 82, Height = 34 };
            confirm.Click += delegate {
                if (!CanChangePrivacy || sessionGeneration != generation) { dialog.Close(); return; }
                options.LockAfter = check.IsChecked == true;
                try { options.Save(ProfileDirectory); lockAfterControl = options.LockAfter; dialog.Close(); }
                catch (Exception error) {
                    if (!PrivacyError(error)) throw;
                    note.Text = "无法保存本机隐私设置，请检查磁盘空间和目录权限。";
                }
            };
            footer.Children.Add(cancel); footer.Children.Add(confirm); body.Children.Add(footer);
            dialog.Content = body;
            dialog.ShowDialog();
        }
    }
}
