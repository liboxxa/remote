using System;
using System.IO;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;

namespace Remote.Desktop
{
    internal static class InstallChoices
    {
        internal static bool Run(string[] arguments, string application)
        {
            if (arguments.Length == 0 ||
                (arguments[0] != "--finish-install" && arguments[0] != "--remove-install-shortcuts")) return true;
            if (arguments.Length < 2 ||
                !Regex.IsMatch(arguments[1], @"\ARemote(?: Installer Test [0-9a-f]{8})?\z"))
                throw new ArgumentException("无法识别安装参数。");

            string name = arguments[1];
            if (arguments.Length == 2 && arguments[0] == "--remove-install-shortcuts")
            {
                SetShortcut(Environment.SpecialFolder.DesktopDirectory, name, application, false);
                SetShortcut(Environment.SpecialFolder.Startup, name, application, false);
                return false;
            }
            if (arguments.Length != 5 || arguments[0] != "--finish-install")
                throw new ArgumentException("无法识别安装参数。");

            bool desktop = ReadChoice(arguments[2], "desktop");
            bool startup = ReadChoice(arguments[3], "startup");
            bool launch = ReadChoice(arguments[4], "launch");
            SetShortcut(Environment.SpecialFolder.DesktopDirectory, name, application, desktop);
            SetShortcut(Environment.SpecialFolder.Startup, name, application, startup);
            return launch;
        }

        private static bool ReadChoice(string argument, string name)
        {
            if (argument == name + "=1") return true;
            if (argument == name + "=") return false;
            throw new ArgumentException("无法识别安装选项。");
        }

        internal static void MigrateShortcuts(string previousName, string previousApp, string name, string application)
        {
            foreach (var folder in new[] { Environment.SpecialFolder.DesktopDirectory, Environment.SpecialFolder.Startup })
            {
                try
                {
                    if (!SetShortcut(folder, previousName, previousApp, null)) continue;
                    SetShortcut(folder, name, application, true);
                    if (SetShortcut(folder, name, application, null))
                        SetShortcut(folder, previousName, previousApp, false);
                }
                // A redirected desktop, broken link or name collision must not
                // remove the user's link or prevent migration of the other one.
                catch (IOException) { }
                catch (UnauthorizedAccessException) { }
                catch (COMException) { }
                catch (TargetInvocationException) { }
            }
        }

        // A null choice only checks whether this exact shortcut belongs to us.
        private static bool SetShortcut(Environment.SpecialFolder folder, string name, string application, bool? create)
        {
            string directory = Environment.GetFolderPath(folder);
            if (string.IsNullOrEmpty(directory))
            {
                if (create == true) throw new IOException("无法找到 Windows 快捷方式目录。");
                return false;
            }
            string path = Path.Combine(directory, name + ".lnk");
            bool exists = File.Exists(path);
            if (create != true && !exists) return false;
            if (create == true) Directory.CreateDirectory(directory);
            if (exists && (File.GetAttributes(path) & FileAttributes.ReparsePoint) != 0)
                throw new IOException("无法修改重定向的快捷方式。");

            object shell = Activator.CreateInstance(Type.GetTypeFromProgID("WScript.Shell", true));
            object shortcut = null;
            try
            {
                shortcut = shell.GetType().InvokeMember("CreateShortcut", BindingFlags.InvokeMethod, null, shell,
                    new object[] { path });
                var type = shortcut.GetType();
                if (exists)
                {
                    string target = (string)type.InvokeMember("TargetPath", BindingFlags.GetProperty, null, shortcut, null);
                    if (!string.Equals(target, application, StringComparison.OrdinalIgnoreCase))
                    {
                        if (create == true) throw new IOException("已存在指向其他位置的同名快捷方式。\n" + path);
                        return false;
                    }
                }
                if (create == true)
                {
                    type.InvokeMember("TargetPath", BindingFlags.SetProperty, null, shortcut, new object[] { application });
                    type.InvokeMember("WorkingDirectory", BindingFlags.SetProperty, null, shortcut,
                        new object[] { Path.GetDirectoryName(application) });
                    type.InvokeMember("Description", BindingFlags.SetProperty, null, shortcut, new object[] { "Remote" });
                    type.InvokeMember("Save", BindingFlags.InvokeMethod, null, shortcut, null);
                }
            }
            finally
            {
                if (shortcut != null) Marshal.FinalReleaseComObject(shortcut);
                Marshal.FinalReleaseComObject(shell);
            }
            if (create == false) File.Delete(path);
            return true;
        }
    }
}
