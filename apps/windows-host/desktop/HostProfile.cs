using System;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Windows.Controls;

namespace Romate.Desktop
{
    internal sealed partial class DesktopHost
    {
        private readonly bool rememberSettings;
        private HostProfile pendingProfile;
        private static readonly string ProfileDirectory = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Romate");
        private static readonly string ProfilePath = Path.Combine(ProfileDirectory, "host-settings.dpapi");

        public sealed class HostProfile
        {
            public int Mode { get; set; }
            public string Port { get; set; }
            public string Signal { get; set; }
            public string Certificate { get; set; }
            public string DeviceDirectory { get; set; }
            public string Registration { get; set; }
            public bool Control { get; set; }
            public bool Audio { get; set; }
            public bool Clipboard { get; set; }
            public bool Files { get; set; }
            public bool PasswordAccess { get; set; }
        }

        private HostProfile CurrentProfile()
        {
            return new HostProfile {
                Mode = Ui<ComboBox>("ConnectionMode").SelectedIndex,
                Port = Ui<TextBox>("LanPort").Text.Trim(),
                Signal = Ui<TextBox>("SignalAddress").Text.Trim(),
                Certificate = Ui<TextBox>("CertificatePath").Text.Trim(),
                DeviceDirectory = Ui<TextBox>("DeviceDirectory").Text.Trim(),
                Registration = Ui<PasswordBox>("DeviceToken").Password.Trim(),
                Control = Ui<CheckBox>("EnableControl").IsChecked == true,
                Audio = Ui<CheckBox>("EnableAudio").IsChecked == true,
                Clipboard = Ui<CheckBox>("EnableClipboard").IsChecked == true,
                Files = Ui<CheckBox>("EnableFiles").IsChecked == true,
                PasswordAccess = Ui<CheckBox>("PasswordAccess").IsChecked == true
            };
        }

        private void RestoreProfile()
        {
            if (!File.Exists(ProfilePath)) return;
            try
            {
                if (new FileInfo(ProfilePath).Length > 32768) throw new InvalidDataException();
                var clear = ProtectedData.Unprotect(File.ReadAllBytes(ProfilePath), null, DataProtectionScope.CurrentUser);
                HostProfile saved;
                try { saved = json.Deserialize<HostProfile>(Encoding.UTF8.GetString(clear)); }
                finally { Array.Clear(clear, 0, clear.Length); }
                if (saved == null || saved.Mode < 0 || saved.Mode > 2) throw new InvalidDataException();
                Ui<ComboBox>("ConnectionMode").SelectedIndex = saved.Mode;
                Ui<TextBox>("LanPort").Text = saved.Port ?? "8443";
                Ui<TextBox>("SignalAddress").Text = saved.Signal ?? "";
                Ui<TextBox>("CertificatePath").Text = saved.Certificate ?? "";
                Ui<TextBox>("DeviceDirectory").Text = saved.DeviceDirectory ?? "";
                Ui<PasswordBox>("DeviceToken").Password = saved.Registration ?? "";
                Ui<CheckBox>("EnableControl").IsChecked = saved.Control;
                Ui<CheckBox>("EnableAudio").IsChecked = saved.Audio && Ui<CheckBox>("EnableAudio").IsEnabled;
                Ui<CheckBox>("EnableClipboard").IsChecked = saved.Clipboard;
                Ui<CheckBox>("EnableFiles").IsChecked = saved.Files;
                Ui<CheckBox>("PasswordAccess").IsChecked = saved.PasswordAccess;
                Ui<Expander>("ConnectionSetup").IsExpanded = saved.Mode != 2;
            }
            catch (Exception error)
            {
                if (!ProfileError(error)) throw;
                Detail("无法恢复上次连接设置。");
            }
        }

        private void SavePendingProfile()
        {
            var profile = pendingProfile;
            pendingProfile = null;
            if (profile == null) return;
            string temporary = Path.Combine(ProfileDirectory, Guid.NewGuid().ToString("N") + ".tmp");
            try
            {
                Directory.CreateDirectory(ProfileDirectory);
                var clear = Encoding.UTF8.GetBytes(json.Serialize(profile));
                byte[] sealedProfile;
                try { sealedProfile = ProtectedData.Protect(clear, null, DataProtectionScope.CurrentUser); }
                finally { Array.Clear(clear, 0, clear.Length); }
                File.WriteAllBytes(temporary, sealedProfile);
                if (File.Exists(ProfilePath)) File.Replace(temporary, ProfilePath, null);
                else File.Move(temporary, ProfilePath);
                if (profile.Mode == 2) Ui<Expander>("ConnectionSetup").IsExpanded = false;
            }
            catch (Exception error)
            {
                if (!ProfileError(error)) throw;
                Detail("当前共享已建立，连接设置无法保存。");
            }
            finally
            {
                try { File.Delete(temporary); }
                catch (IOException) { }
                catch (UnauthorizedAccessException) { }
            }
        }

        private static bool ProfileError(Exception error)
        {
            return error is IOException || error is UnauthorizedAccessException || error is CryptographicException ||
                   error is InvalidOperationException || error is ArgumentException;
        }
    }
}
