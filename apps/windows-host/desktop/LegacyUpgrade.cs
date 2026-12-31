using System;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Management;
using System.Security.Principal;
using System.Text.RegularExpressions;

namespace Remote.Desktop
{
    internal static partial class WindowsUpdateInstall
    {
        private static string PreviousName { get { return TestIdentity.Length == 0 ? "Romate" : "Romate Installer Test " + TestIdentity; } }
        internal static string PreviousProfile { get { return Path.Combine(Local, PreviousName); } }
        private static string PreviousCache { get { return Path.Combine(PreviousProfile, "updates"); } }
        private static string PreviousHelper { get { return Path.Combine(PreviousCache, "RomateUpdate.exe"); } }

        // Called under the same single-instance lock as the previous release,
        // before writing a new certificate or creating a device identity.
        internal static void MigrateProfile(string previous, string current)
        {
            if (!Directory.Exists(previous)) return;
            if ((File.GetAttributes(previous) & FileAttributes.ReparsePoint) != 0)
                throw new IOException("旧配置目录是重定向目录，请先检查其位置。");
            if (!File.Exists(Path.Combine(previous, "host-settings.dpapi")) &&
                !File.Exists(Path.Combine(previous, "controller-devices.dpapi")) &&
                !Directory.Exists(Path.Combine(previous, "identity")) &&
                !Directory.Exists(Path.Combine(previous, "controller-identity")) &&
                !File.Exists(Path.Combine(previous, "updates", "automatic")) &&
                !File.Exists(Path.Combine(previous, "updates", "result.txt"))) return;
            if (Directory.Exists(current) || File.Exists(current))
                throw new IOException("新旧配置目录同时存在。已保留两个目录，请先核对设备身份和设置。\n" + previous + "\n" + current);
            // A same-volume rename keeps ACLs, DPAPI files and device keys intact.
            Directory.Move(previous, current);
        }

        internal static void RelocateDefaults(DesktopHost.HostProfile saved, string previous, string current)
        {
            if (String.Equals(saved.DeviceDirectory, Path.Combine(previous, "identity"), StringComparison.OrdinalIgnoreCase))
                saved.DeviceDirectory = Path.Combine(current, "identity");
            if (String.IsNullOrEmpty(saved.Certificate)) return;
            string file = Path.GetFileName(saved.Certificate);
            if (Regex.IsMatch(file, @"\Asignal-[0-9A-Fa-f]{64}\.pem\z") &&
                String.Equals(saved.Certificate, Path.Combine(previous, file), StringComparison.OrdinalIgnoreCase))
                saved.Certificate = Path.Combine(current, file);
        }

        // The original helper starts the old executable after msiexec returns.
        // Capture its two choices while it is still waiting inside the upgrade.
        // Manual installs and repairs never start a session through this path.
        internal static void MigrateInstallation(string[] arguments, string application)
        {
            if (arguments.Length != 2 || arguments[1] != ProductName ||
                !String.Equals(application, InstalledApp, StringComparison.OrdinalIgnoreCase)) return;
            string previousApp = Path.Combine(Local, "Programs", PreviousName, "Romate.exe");
            InstallChoices.MigrateShortcuts(PreviousName, previousApp, ProductName, application);
            string plan = Path.Combine(PreviousCache, "apply.rmu");
            if (!File.Exists(Path.Combine(PreviousCache, "automatic")) || !File.Exists(plan) ||
                new FileInfo(plan).Length > 28 * 1024 || !File.Exists(PreviousHelper)) return;
            var updater = new ReleaseUpdates();
            if (!updater.Configured || updater.VerifyManifest(File.ReadAllBytes(plan)).Version != updater.InstalledVersion) return;
            using (var user = WindowsIdentity.GetCurrent())
                if (new WindowsPrincipal(user).IsInRole(WindowsBuiltInRole.Administrator)) return;
            foreach (var helper in Process.GetProcessesByName("RomateUpdate"))
            using (helper)
            {
                if (!IsPreviousHelper(helper)) continue;
                string command;
                // Query only the matching process in this user's session. Do
                // not infer permission to resume from an opt-in file alone.
                using (var process = new ManagementObject("Win32_Process.Handle='" +
                    helper.Id.ToString(CultureInfo.InvariantCulture) + "'"))
                {
                    if (!String.Equals((string)process["ExecutablePath"], PreviousHelper, StringComparison.OrdinalIgnoreCase)) continue;
                    command = (string)process["CommandLine"];
                }
                var match = Regex.Match(command ?? "", "\\A\"" + Regex.Escape(PreviousHelper) +
                    "\" --apply-ready-update (resume|pause) (show|hide)\\z", RegexOptions.IgnoreCase | RegexOptions.CultureInvariant);
                if (!match.Success) continue;
                string choices = match.Groups[1].Value.ToLowerInvariant() + " " + match.Groups[2].Value.ToLowerInvariant();
                using (Process.Start(new ProcessStartInfo(application, "--after-auto-update " + choices + " " +
                    helper.Id.ToString(CultureInfo.InvariantCulture)) {
                    WorkingDirectory = Path.GetDirectoryName(application), UseShellExecute = false
                })) { }
                return;
            }
        }

        private static bool IsPreviousHelper(Process helper)
        {
            try
            {
                using (var self = Process.GetCurrentProcess())
                    return helper.SessionId == self.SessionId &&
                        String.Equals(helper.MainModule.FileName, PreviousHelper, StringComparison.OrdinalIgnoreCase);
            }
            catch (System.ComponentModel.Win32Exception) { return false; }
            catch (InvalidOperationException) { return false; }
        }

        // The old update helper's working directory is inside the profile.
        // Wait outside the MSI custom action, then check its actual result.
        internal static bool WaitForPreviousUpdate(string id)
        {
            int pid;
            if (!Int32.TryParse(id, NumberStyles.None, CultureInfo.InvariantCulture, out pid) || pid <= 0) return false;
            try
            {
                using (var helper = Process.GetProcessById(pid))
                    if (IsPreviousHelper(helper) && !helper.WaitForExit(90000)) return false;
            }
            catch (ArgumentException) { } // Already exited.
            Version version;
            int result;
            return TryReadResult(Path.Combine(PreviousCache, "result.txt"), out version, out result) &&
                result == 0 && version == ReleaseUpdates.CurrentVersion && Registered(version);
        }
    }
}
