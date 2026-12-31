using System;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Threading;

namespace Remote.Desktop
{
    internal static partial class WindowsUpdateInstall
    {
        private static readonly string TestIdentity = ReleaseUpdates.Resource("Remote.TestInstallerIdentity");
        private static readonly string ProductName = TestIdentity.Length == 0 ? "Remote" : "Remote Installer Test " + TestIdentity;
        private static readonly string Local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
        internal static readonly string ProfileDirectory = Path.Combine(Local, ProductName);
        internal static readonly string InstanceName = @"Local\Romate.Desktop.Instance" + TestIdentity;
        internal static readonly string ActivateName = @"Local\Romate.Desktop.Show" + TestIdentity;
        private static readonly string InstalledApp = Path.Combine(Local, "Programs", ProductName, "Remote.exe");
        private static readonly string Cache = Path.Combine(ProfileDirectory, "updates");
        private static readonly string HelperPath = Path.Combine(Cache, "RemoteUpdate.exe");
        private static readonly string PlanPath = Path.Combine(Cache, "apply.rmu");
        private static readonly string ResultPath = Path.Combine(Cache, "result.txt");
        private static readonly string OptInPath = Path.Combine(Cache, "automatic");
        private const uint PerUserUnmanaged = 2;
        private const int InstallFailed = 1603;
        internal const int RebootRequired = 3010;

        internal static string InstallerId(string property)
        {
            string family = "Romate.Windows.x64.PerUser";
            if (TestIdentity.Length != 0) family += ".Test." + TestIdentity;
            using (var sha = SHA256.Create())
            {
                var bytes = new byte[16];
                Array.Copy(sha.ComputeHash(Encoding.ASCII.GetBytes(family + "." + property)), bytes, bytes.Length);
                return new Guid(bytes).ToString("B").ToUpperInvariant();
            }
        }

        internal static bool IsInstalledApplication(string application)
        {
            return string.Equals(InstalledApp, application, StringComparison.OrdinalIgnoreCase) &&
                Registered(ReleaseUpdates.CurrentVersion);
        }

        private static bool Registered(Version version)
        {
            uint length = 32;
            var output = new StringBuilder((int)length);
            return MsiGetProductInfoEx(InstallerId("Product." + version.ToString(3)), null, PerUserUnmanaged,
                "VersionString", output, ref length) == 0 && output.ToString() == version.ToString(3);
        }

        internal static bool Enabled { get { return File.Exists(OptInPath); } }

        internal static void SaveChoice(bool enabled)
        {
            if (enabled)
            {
                Directory.CreateDirectory(Cache);
                File.WriteAllBytes(OptInPath, new byte[0]);
            }
            else if (File.Exists(OptInPath)) File.Delete(OptInPath);
        }

        internal static bool TryReadResult(out Version version, out int result)
        {
            return TryReadResult(ResultPath, out version, out result);
        }

        private static bool TryReadResult(string path, out Version version, out int result)
        {
            version = null;
            result = 0;
            try
            {
                if (!File.Exists(path) || new FileInfo(path).Length > 64) return false;
                var fields = File.ReadAllLines(path, Encoding.ASCII);
                if (fields.Length != 2 || !int.TryParse(fields[1], NumberStyles.None, CultureInfo.InvariantCulture, out result))
                    return false;
                version = ReleaseUpdates.ParseVersion(fields[0]);
                return true;
            }
            catch (SystemException) { return false; }
        }

        internal static void LaunchHelper(string runningExe, ReleaseUpdates.Release release, bool resume, bool visible)
        {
            if (!IsInstalledApplication(runningExe) || !Enabled)
                throw new InvalidOperationException("当前安装未启用自动更新。");
            Directory.CreateDirectory(Cache);
            AtomicWrite(HelperPath, candidate => File.Copy(runningExe, candidate));
            AtomicWrite(PlanPath, candidate => File.WriteAllBytes(candidate, release.Manifest));
            using (var helper = Process.Start(new ProcessStartInfo(HelperPath,
                "--apply-ready-update " + (resume ? "resume" : "pause") + " " + (visible ? "show" : "hide")) {
                WorkingDirectory = Cache, CreateNoWindow = true, UseShellExecute = false
            }))
            {
                if (helper == null) throw new InvalidOperationException("无法启动更新程序。");
            }
        }

        internal static int ApplyReadyUpdate(string[] arguments, string executable)
        {
            if (arguments.Length != 3 || !(arguments[1] == "resume" || arguments[1] == "pause") ||
                !(arguments[2] == "show" || arguments[2] == "hide") ||
                !string.Equals(executable, HelperPath, StringComparison.OrdinalIgnoreCase))
                return InstallFailed;

            int result = InstallFailed;
            using (var instance = new Mutex(false, InstanceName))
            {
                bool owns;
                try { owns = instance.WaitOne(TimeSpan.FromSeconds(30)); }
                catch (AbandonedMutexException) { owns = true; }
                if (!owns) return result;
                ReleaseUpdates.Release release = null;
                try
                {
                    if (Enabled && Registered(ReleaseUpdates.CurrentVersion) && new FileInfo(PlanPath).Length <= 28 * 1024)
                    {
                        var updater = new ReleaseUpdates();
                        release = updater.VerifyManifest(File.ReadAllBytes(PlanPath));
                        result = Install(updater, release);
                    }
                }
                catch (SystemException) { result = InstallFailed; }
                finally
                {
                    if (release != null) WriteResult(release.Version, result);
                    DeleteStaged(PlanPath);
                    instance.ReleaseMutex();
                }
            }

            try
            {
                if (File.Exists(InstalledApp))
                    using (Process.Start(new ProcessStartInfo(InstalledApp,
                        "--after-auto-update " + arguments[1] + " " + arguments[2]) {
                        WorkingDirectory = Path.GetDirectoryName(InstalledApp), UseShellExecute = false
                    })) { }
            }
            catch (SystemException) { return InstallFailed; }
            return result;
        }

        private static int Install(ReleaseUpdates updater, ReleaseUpdates.Release release)
        {
            string package = Path.Combine(Cache, ReleaseUpdates.PackageName(release.Version));
            var installer = Path.Combine(Environment.SystemDirectory, "msiexec.exe");
            int result;
            using (updater.OpenVerifiedInstaller(package, release))
            using (var process = Process.Start(new ProcessStartInfo(installer,
                "/i \"" + package + "\" /qn /norestart MSIRESTARTMANAGERCONTROL=DisableShutdown") {
                WorkingDirectory = Cache, CreateNoWindow = true, UseShellExecute = false
            }))
            {
                if (process == null) return InstallFailed;
                process.WaitForExit();
                result = process.ExitCode;
            }
            if (result == 0 && !Registered(release.Version)) return InstallFailed;
            if (result == 0) DeleteStaged(package);
            return result;
        }

        private static void WriteResult(Version version, int result)
        {
            try
            {
                AtomicWrite(ResultPath, candidate => File.WriteAllLines(candidate, new[] {
                    version.ToString(3), result.ToString(CultureInfo.InvariantCulture)
                }, Encoding.ASCII));
            }
            catch (IOException) { }
            catch (UnauthorizedAccessException) { }
        }

        private static void AtomicWrite(string path, Action<string> write)
        {
            string candidate = path + "." + Guid.NewGuid().ToString("N");
            try
            {
                write(candidate);
                if (File.Exists(path)) File.Replace(candidate, path, null);
                else File.Move(candidate, path);
            }
            finally { DeleteStaged(candidate); }
        }

        private static void DeleteStaged(string path)
        {
            try { File.Delete(path); }
            catch (IOException) { }
            catch (UnauthorizedAccessException) { }
        }

        [DllImport("msi.dll", CharSet = CharSet.Unicode)]
        private static extern uint MsiGetProductInfoEx(string product, string sid, uint context,
            string property, StringBuilder value, ref uint size);
    }
}
