using System;
using System.IO;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;

namespace Romate.Desktop
{
    internal static class InstallChoices
    {
        internal static bool Run(string[] arguments, string application)
        {
            if (arguments.Length == 0 ||
                (arguments[0] != "--finish-install" && arguments[0] != "--remove-install-shortcuts")) return true;
            if (arguments.Length < 2 ||
                !Regex.IsMatch(arguments[1], @"\ARomate(?: Installer Test [0-9a-f]{8})?\z"))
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

        private static void SetShortcut(Environment.SpecialFolder folder, string name, string application, bool create)
        {
            string directory = Environment.GetFolderPath(folder);
            if (string.IsNullOrEmpty(directory))
            {
                if (create) throw new IOException("无法找到 Windows 快捷方式目录。");
                return;
            }
            string path = Path.Combine(directory, name + ".lnk");
            bool exists = File.Exists(path);
            if (!create && !exists) return;
            if (create) Directory.CreateDirectory(directory);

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
                        if (create) throw new IOException("已存在指向其他位置的同名快捷方式。\n" + path);
                        return;
                    }
                }
                if (create)
                {
                    type.InvokeMember("TargetPath", BindingFlags.SetProperty, null, shortcut, new object[] { application });
                    type.InvokeMember("WorkingDirectory", BindingFlags.SetProperty, null, shortcut,
                        new object[] { Path.GetDirectoryName(application) });
                    type.InvokeMember("Description", BindingFlags.SetProperty, null, shortcut, new object[] { "Romate" });
                    type.InvokeMember("Save", BindingFlags.InvokeMethod, null, shortcut, null);
                }
            }
            finally
            {
                if (shortcut != null) Marshal.FinalReleaseComObject(shortcut);
                Marshal.FinalReleaseComObject(shell);
            }
            if (!create) File.Delete(path);
        }
    }
}
