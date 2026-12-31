using System;
using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Windows.Controls;

namespace Remote.Desktop
{
    internal sealed partial class DesktopHost
    {
        private readonly bool rememberSettings;
        private HostProfile pendingProfile;
        private static readonly string DefaultProfileDirectory = WindowsUpdateInstall.ProfileDirectory;
        private readonly string ProfileDirectory;
        private string ProfilePath { get { return Path.Combine(ProfileDirectory, "host-settings.dpapi"); } }
        private string previousTrialOrigin, migratedTrialOrigin;

        private static string CredentialHash(string value)
        {
            using (var sha = SHA256.Create())
                return BitConverter.ToString(sha.ComputeHash(Encoding.UTF8.GetBytes(value))).Replace("-", "").ToLowerInvariant();
        }

        // 登记凭证和控制端记录由 Go 按 HTTPS 地址分开保存。只复制原有密文，保留原件用于回退。
        private void CopyTrialCredential(string directory, string prefix, string suffix)
        {
            string source = Path.Combine(directory, prefix + CredentialHash(previousTrialOrigin + suffix) + ".dpapi");
            string target = Path.Combine(directory, prefix + CredentialHash(migratedTrialOrigin + suffix) + ".dpapi");
            if (File.Exists(target) || !File.Exists(source)) return;
            var info = new FileInfo(source);
            if (info.Length == 0 || info.Length > 8192 || (info.Attributes & FileAttributes.ReparsePoint) != 0)
                throw new InvalidDataException("Invalid saved device credential.");
            string temp = target + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                File.Copy(source, temp);
                try { File.Move(temp, target); }
                catch (IOException) { if (!File.Exists(target)) throw; }
            } finally { File.Delete(temp); }
        }

        private void MigrateTrialProfile(HostProfile saved)
        {
            string next = Ui<TextBox>("SignalAddress").Text;
            string certificate = Ui<TextBox>("CertificatePath").Text;
            if (next.Length == 0 || certificate.Length == 0 || String.IsNullOrEmpty(saved.Signal)) return;
            using (var resource = typeof(DesktopHost).Assembly.GetManifestResourceStream("Remote.SignalMigration"))
            {
                if (resource == null) return;
                using (var reader = new StreamReader(resource, Encoding.ASCII))
                {
                    string origin = reader.ReadLine();
                    string pemHash = reader.ReadLine();
                    if (String.IsNullOrEmpty(origin) || String.IsNullOrEmpty(pemHash)) return;
                    string previousPath = Path.Combine(ProfileDirectory, "signal-" + pemHash + ".pem");
                    bool legacy = saved.Signal == origin && String.Equals(saved.Certificate, previousPath, StringComparison.OrdinalIgnoreCase);
                    bool current = saved.Signal == next && String.Equals(saved.Certificate, certificate, StringComparison.OrdinalIgnoreCase);
                    if (!legacy && !current) return;
                    if (legacy && File.Exists(previousPath)) {
                        if (new FileInfo(previousPath).Length > 65536) return;
                        using (var sha = SHA256.Create())
                            if (BitConverter.ToString(sha.ComputeHash(File.ReadAllBytes(previousPath))).Replace("-", "") != pemHash) return;
                    }
                    previousTrialOrigin = origin;
                    migratedTrialOrigin = next;
                    if (!legacy) return;
                    if (String.IsNullOrEmpty(saved.Registration) && String.IsNullOrEmpty(DeviceTokenFromEnvironment())) {
                        string directory = String.IsNullOrWhiteSpace(saved.DeviceDirectory)
                            ? Path.Combine(ProfileDirectory, "identity") : saved.DeviceDirectory;
                        CopyTrialCredential(directory, "registration-", "");
                    }
                    saved.Signal = next;
                    saved.Certificate = certificate;
                }
            }
        }

        private void ApplyTrialSignal()
        {
            var assembly = typeof(DesktopHost).Assembly;
            using (var origin = assembly.GetManifestResourceStream("Remote.SignalOrigin"))
            using (var certificate = assembly.GetManifestResourceStream("Remote.SignalCertificate"))
            {
                if (origin == null || certificate == null) return;
                try
                {
                    Directory.CreateDirectory(ProfileDirectory);
                    byte[] pem;
                    using (var buffer = new MemoryStream())
                    {
                        certificate.CopyTo(buffer);
                        pem = buffer.ToArray();
                    }
                    string fingerprint;
                    using (var sha = SHA256.Create()) fingerprint = BitConverter.ToString(sha.ComputeHash(pem)).Replace("-", "");
                    string path = Path.Combine(ProfileDirectory, "signal-" + fingerprint + ".pem");
                    File.WriteAllBytes(path, pem);
                    using (var reader = new StreamReader(origin, Encoding.ASCII))
                        Ui<TextBox>("SignalAddress").Text = reader.ReadToEnd().Trim();
                    Ui<TextBox>("CertificatePath").Text = path;
                    Ui<Expander>("ConnectionSetup").IsExpanded = false;
                }
                catch (Exception error)
                {
                    if (!ProfileError(error)) throw;
                    Detail("无法载入试用服务配置。");
                }
            }
        }

        public sealed class HostProfile
        {
            public int Mode { get; set; }
            public string Port { get; set; }
            public string Signal { get; set; }
            public string Certificate { get; set; }
            public string DeviceDirectory { get; set; }
            public string Registration { get; set; }
            public bool? Control { get; set; }
            public bool Audio { get; set; }
            public bool? AutoPlayRemoteAudio { get; set; }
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
                AutoPlayRemoteAudio = Ui<CheckBox>("AutoPlayRemoteAudio").IsChecked == true,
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
                if (String.Equals(ProfileDirectory, DefaultProfileDirectory, StringComparison.OrdinalIgnoreCase))
                    WindowsUpdateInstall.RelocateDefaults(saved, WindowsUpdateInstall.PreviousProfile, ProfileDirectory);
                try { MigrateTrialProfile(saved); }
                catch (Exception error) {
                    if (!ProfileError(error)) throw;
                    previousTrialOrigin = migratedTrialOrigin = null;
                    Detail("无法迁移旧服务登记，已保留原设置。");
                }
                bool restoreTrialDefaults = !String.IsNullOrWhiteSpace(Ui<TextBox>("SignalAddress").Text) &&
                    String.IsNullOrWhiteSpace(saved.Signal) && String.IsNullOrWhiteSpace(saved.Registration) &&
                    (saved.Mode == 0 || saved.Mode == 2);
                Ui<ComboBox>("ConnectionMode").SelectedIndex = restoreTrialDefaults ? 2 : saved.Mode;
                Ui<TextBox>("LanPort").Text = saved.Port ?? "8443";
                if (!restoreTrialDefaults)
                {
                    Ui<TextBox>("SignalAddress").Text = saved.Signal ?? "";
                    Ui<TextBox>("CertificatePath").Text = saved.Certificate ?? "";
                }
                Ui<TextBox>("DeviceDirectory").Text = saved.DeviceDirectory ?? "";
                Ui<PasswordBox>("DeviceToken").Password = saved.Registration ?? "";
                Ui<CheckBox>("EnableControl").IsChecked = saved.Control ?? true;
                Ui<CheckBox>("EnableAudio").IsChecked = saved.Audio && Ui<CheckBox>("EnableAudio").IsEnabled;
                Ui<CheckBox>("AutoPlayRemoteAudio").IsChecked = saved.AutoPlayRemoteAudio ?? true;
                Ui<CheckBox>("EnableClipboard").IsChecked = saved.Clipboard;
                Ui<CheckBox>("EnableFiles").IsChecked = saved.Files;
                Ui<CheckBox>("PasswordAccess").IsChecked = saved.PasswordAccess;
                Ui<Expander>("ConnectionSetup").IsExpanded = !restoreTrialDefaults &&
                    (saved.Mode != 2 || String.IsNullOrEmpty(saved.Signal));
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
