using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Web.Script.Serialization;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;

namespace Romate.Desktop
{
    internal sealed partial class DesktopHost
    {
        private const int MaxDeviceAliases = 128;
        private static readonly Regex AliasDeviceCode = new Regex(@"\A[1-9][0-9]{8}\z");
        private readonly JavaScriptSerializer aliasJson = new JavaScriptSerializer { MaxJsonLength = 131072 };
        private Dictionary<string, string> deviceAliases = new Dictionary<string, string>();
        private string AliasPath { get { return Path.Combine(ProfileDirectory, "device-aliases.dpapi"); } }
        private string ControllerDevicesPath { get { return Path.Combine(ProfileDirectory, "controller-devices.dpapi"); } }
        private List<string> controllerDevices = new List<string>();

        private static string ControllerOrigin(string value)
        {
            Uri origin;
            return Uri.TryCreate(value, UriKind.Absolute, out origin) ? origin.GetLeftPart(UriPartial.Authority) : value;
        }

        private List<string> favorites = new List<string>();
        private string FavoritePath { get { return Path.Combine(ProfileDirectory, "controller-favorites.dpapi"); } }

        private List<string> LoadDeviceKeys(string path)
        {
            var empty = new List<string>();
            try {
                if (!File.Exists(path) || new FileInfo(path).Length > 65536) return empty;
                var clear = ProtectedData.Unprotect(File.ReadAllBytes(path), null, DataProtectionScope.CurrentUser);
                try {
                    var entries = aliasJson.Deserialize<List<string>>(Encoding.UTF8.GetString(clear));
                    if (entries == null) return empty;
                    return entries.Where(entry => entry != null && entry.Length <= 522 &&
                        entry.Split('\n').Length == 2 && AliasDeviceCode.IsMatch(entry.Split('\n')[1])).Distinct().Take(64).ToList();
                } finally { Array.Clear(clear, 0, clear.Length); }
            } catch (Exception error) { if (!ProfileError(error)) throw; return empty; }
        }

        private void RestoreControllerDevices()
        {
            controllerDevices = LoadDeviceKeys(ControllerDevicesPath);
            favorites = LoadDeviceKeys(FavoritePath);
            try {
                if (previousTrialOrigin != null && previousTrialOrigin != migratedTrialOrigin)
                {
                    string prefix = previousTrialOrigin + "\n";
                    var migrated = new List<string>();
                    foreach (string entry in controllerDevices)
                    {
                        if (!entry.StartsWith(prefix, StringComparison.Ordinal) ||
                            !AliasDeviceCode.IsMatch(entry.Substring(prefix.Length))) { migrated.Add(entry); continue; }
                        string suffix = entry.Substring(previousTrialOrigin.Length);
                        CopyTrialCredential(ProfileDirectory, "controller-access-", suffix);
                        migrated.Add(migratedTrialOrigin + suffix);
                    }
                    if (!migrated.SequenceEqual(controllerDevices)) SaveControllerDevices(migrated.Distinct().ToList());
                }
            } catch (Exception error) { if (!ProfileError(error)) throw; }
        }

        private void RememberControllerDevice(string origin, string code)
        {
            if (!AliasDeviceCode.IsMatch(code)) return;
            string key = ControllerOrigin(origin) + "\n" + code;
            if (controllerDevices.Count != 0 && controllerDevices[0] == key) return;
            var updated = (new[] { key }).Concat(controllerDevices.Where(entry => entry != key)).Take(64).ToList();
            SaveControllerDevices(updated);
        }

        private void SaveControllerDevices(List<string> updated)
        {
            if (SaveDeviceKeys(ControllerDevicesPath, updated)) {
                controllerDevices = updated;
                RenderDeviceRows();
            }
        }

        private bool SaveDeviceKeys(string path, List<string> updated)
        {
            string candidate = path + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try {
                Directory.CreateDirectory(ProfileDirectory);
                var clear = Encoding.UTF8.GetBytes(aliasJson.Serialize(updated));
                byte[] sealedList;
                try { sealedList = ProtectedData.Protect(clear, null, DataProtectionScope.CurrentUser); }
                finally { Array.Clear(clear, 0, clear.Length); }
                File.WriteAllBytes(candidate, sealedList);
                if (File.Exists(path)) File.Replace(candidate, path, null);
                else File.Move(candidate, path);
                return true;
            } catch (Exception error) {
                if (!ProfileError(error)) throw;
                Detail("设备列表保存失败，请检查本机存储。");
                return false;
            }
            finally { try { File.Delete(candidate); } catch (Exception error) { if (!ProfileError(error)) throw; } }
        }

        private IEnumerable<Dictionary<string, object>> ControllerRows()
        {
            string prefix = ControllerOrigin(Ui<TextBox>("SignalAddress").Text.Trim()) + "\n";
            var available = dashboardDevices == null ? new List<Dictionary<string, object>>() :
                dashboardDevices.OfType<Dictionary<string, object>>().ToList();
            var codes = new HashSet<string>(available.Select(entry => Text(entry, "code")));
            foreach (string item in controllerDevices.Concat(favorites).Where(entry => entry.StartsWith(prefix, StringComparison.Ordinal))) {
                string code = item.Substring(prefix.Length);
                if (codes.Add(code)) available.Add(new Dictionary<string, object> { { "code", code }, { "name", "Windows" }, { "saved", true } });
            }
            return available;
        }

        private string DeviceAliasKey(string code)
        {
            if (deviceCode == null || !AliasDeviceCode.IsMatch(code)) return null;
            return DeviceAliasKey(ControllerOrigin(Ui<TextBox>("SignalAddress").Text.Trim()), code);
        }

        private string DeviceAliasKey(string signal, string code)
        {
            using (var sha = SHA256.Create())
                return Convert.ToBase64String(sha.ComputeHash(Encoding.UTF8.GetBytes(signal + "\n" + deviceCode + "\n" + code)));
        }

        private void MigrateTrialAliases()
        {
            if (previousTrialOrigin == null || previousTrialOrigin == migratedTrialOrigin || deviceAliases.Count == 0 ||
                Ui<TextBox>("SignalAddress").Text.Trim() != migratedTrialOrigin) return;
            var updated = new Dictionary<string, string>(deviceAliases);
            foreach (var entry in ControllerRows())
            {
                string code = Text(entry, "code");
                if (!AliasDeviceCode.IsMatch(code)) continue;
                string prior = DeviceAliasKey(previousTrialOrigin, code);
                string next = DeviceAliasKey(migratedTrialOrigin, code);
                string name;
                if (!updated.TryGetValue(prior, out name)) continue;
                if (!updated.ContainsKey(next)) updated[next] = name;
                updated.Remove(prior);
            }
            if (updated.Count != deviceAliases.Count || deviceAliases.Keys.Any(key => !updated.ContainsKey(key)))
                SaveDeviceAliases(updated);
        }

        private string DisplayDeviceName(string code, string original)
        {
            string alias;
            string key = DeviceAliasKey(code);
            return key != null && deviceAliases.TryGetValue(key, out alias) ? alias : original;
        }

        private void RestoreDeviceAliases()
        {
            if (!File.Exists(AliasPath)) return;
            try
            {
                if (new FileInfo(AliasPath).Length > 131072) throw new InvalidDataException("oversized device alias file");
                var clear = ProtectedData.Unprotect(File.ReadAllBytes(AliasPath), null, DataProtectionScope.CurrentUser);
                try
                {
                    var saved = aliasJson.Deserialize<Dictionary<string, string>>(Encoding.UTF8.GetString(clear));
                    if (saved == null || saved.Count > MaxDeviceAliases) throw new InvalidDataException("invalid device aliases");
                    foreach (var entry in saved)
                        if (entry.Key.Length == 44 && !String.IsNullOrWhiteSpace(entry.Value) &&
                            entry.Value.Length <= 80 && !entry.Value.Any(Char.IsControl))
                            deviceAliases.Add(entry.Key, entry.Value);
                }
                finally { Array.Clear(clear, 0, clear.Length); }
            }
            catch (Exception error)
            {
                if (!ProfileError(error)) throw;
                Detail("无法读取已保存的设备别名。");
            }
        }

        internal bool SaveDeviceAlias(string code, string name)
        {
            string key = DeviceAliasKey(code);
            if (key == null || name.Length > 80 || name.Any(Char.IsControl)) return false;
            var updated = new Dictionary<string, string>(deviceAliases);
            if (name.Length == 0) updated.Remove(key);
            else updated[key] = name;
            if (updated.Count > MaxDeviceAliases) return false;
            return SaveDeviceAliases(updated);
        }

        private bool SaveDeviceAliases(Dictionary<string, string> updated)
        {
            string candidate = AliasPath + "." + Guid.NewGuid().ToString("N") + ".tmp";
            try
            {
                Directory.CreateDirectory(ProfileDirectory);
                var clear = Encoding.UTF8.GetBytes(aliasJson.Serialize(updated));
                byte[] sealedAliases;
                try { sealedAliases = ProtectedData.Protect(clear, null, DataProtectionScope.CurrentUser); }
                finally { Array.Clear(clear, 0, clear.Length); }
                File.WriteAllBytes(candidate, sealedAliases);
                if (File.Exists(AliasPath)) File.Replace(candidate, AliasPath, null);
                else File.Move(candidate, AliasPath);
            }
            catch (Exception error)
            {
                if (!ProfileError(error)) throw;
                return false;
            }
            finally
            {
                try { File.Delete(candidate); }
                catch (Exception error) { if (!ProfileError(error)) throw; }
            }
            deviceAliases = updated;
            RenderDeviceRows();
            return true;
        }

        private void EditDeviceAlias(string code, string original)
        {
            string key = DeviceAliasKey(code);
            if (key == null) return;
            var dialog = new Window {
                Owner = window, Title = "重命名设备", Width = 374, SizeToContent = SizeToContent.Height,
                ResizeMode = ResizeMode.NoResize, WindowStartupLocation = WindowStartupLocation.CenterOwner,
                Background = new SolidColorBrush(Color.FromRgb(248, 250, 252)), FontFamily = window.FontFamily,
                FontSize = 14, ShowInTaskbar = false
            };
            var panel = new StackPanel { Margin = new Thickness(20) };
            var field = new TextBox { Text = DisplayDeviceName(code, original), MaxLength = 80, MinHeight = 34,
                Padding = new Thickness(7, 5, 7, 5), ToolTip = "设备名称" };
            System.Windows.Automation.AutomationProperties.SetName(field, "设备名称");
            panel.Children.Add(field);
            var notice = new TextBlock { Margin = new Thickness(0, 8, 0, 0), TextWrapping = TextWrapping.Wrap,
                Visibility = Visibility.Collapsed };
            panel.Children.Add(notice);
            var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right,
                Margin = new Thickness(0, 12, 0, 0) };
            var save = new Button { Content = "保存", IsDefault = true, MinWidth = 62, Padding = new Thickness(9, 5, 9, 5) };
            var cancel = new Button { Content = "取消", IsCancel = true, MinWidth = 62, Padding = save.Padding,
                Margin = new Thickness(8, 0, 0, 0) };
            if (deviceAliases.ContainsKey(key))
            {
                var restore = new Button { Content = "恢复默认", Padding = save.Padding, Margin = new Thickness(0, 0, 8, 0) };
                restore.Click += delegate {
                    if (SaveDeviceAlias(code, "")) dialog.DialogResult = true;
                    else { notice.Text = "无法恢复设备名称，请重试。"; notice.Visibility = Visibility.Visible; }
                };
                actions.Children.Add(restore);
            }
            save.Click += delegate {
                string name = field.Text.Trim();
                if (SaveDeviceAlias(code, name == original ? "" : name)) dialog.DialogResult = true;
                else { notice.Text = "无法保存设备名称，请检查后重试。"; notice.Visibility = Visibility.Visible; }
            };
            actions.Children.Add(save);
            actions.Children.Add(cancel);
            panel.Children.Add(actions);
            dialog.Content = panel;
            dialog.Loaded += delegate { field.Focus(); field.SelectAll(); };
            dialog.ShowDialog();
        }
    }
}
