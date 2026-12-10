using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net;
using System.Net.Security;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;
using System.Text;
using System.Text.RegularExpressions;
using System.Web.Script.Serialization;

namespace Romate.Desktop
{
    internal sealed class ReleaseUpdates
    {
        private const int ManifestLimit = 28 * 1024;
        private const int PackageLimit = 128 * 1024 * 1024;
        private const string PublicKeyPinPrefix = "spki-sha256:";
        private const uint X509AsnEncoding = 1;
        private static readonly IntPtr X509PublicKeyInfo = new IntPtr(8);
        private static readonly int PublicKeyInfoOffset = Marshal.OffsetOf(typeof(CertificateInfo), "PublicKeyAlgorithmOid").ToInt32();
        private static readonly byte[] ReleaseExponent = { 1, 0, 1 };
        private static readonly Regex VersionPattern = new Regex(@"\A(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})\z");
        private static readonly Regex DigestPattern = new Regex(@"\A[a-f0-9]{64}\z");
        private static readonly UTF8Encoding Utf8 = new UTF8Encoding(false, true);

        internal sealed class Release
        {
            internal readonly Version Version;
            internal readonly string Notes, Digest;
            internal readonly int Size;
            internal readonly byte[] Manifest;

            internal Release(Version version, string notes, string digest, int size, byte[] manifest)
            {
                Version = version;
                Notes = notes;
                Digest = digest;
                Size = size;
                Manifest = manifest;
            }
        }

        private readonly Uri directory;
        private readonly byte[] modulus;
        private readonly string pin;
        private readonly bool pinPublicKey;
        internal readonly Version InstalledVersion;
        internal static Version CurrentVersion { get { return ParseVersion(Resource("Romate.AppVersion")); } }
        internal bool Configured { get { return directory != null; } }

        internal ReleaseUpdates()
        {
            InstalledVersion = CurrentVersion;
            string config = Resource("Romate.UpdateConfig.json");
            if (config.Length == 0) return;
            var values = Json(config);
            Uri endpoint;
            string address = StringField(values, "base");
            string certificate = StringField(values, "pin");
            pinPublicKey = certificate.StartsWith(PublicKeyPinPrefix, StringComparison.Ordinal);
            if (pinPublicKey) certificate = certificate.Substring(PublicKeyPinPrefix.Length);
            byte[] key = Convert.FromBase64String(StringField(values, "modulus"));
            if (address.Length > 512 || !Uri.TryCreate(address, UriKind.Absolute, out endpoint) ||
                endpoint.Scheme != Uri.UriSchemeHttps || endpoint.Host.Length == 0 || endpoint.Port == 0 ||
                endpoint.UserInfo.Length != 0 || endpoint.Query.Length != 0 || endpoint.Fragment.Length != 0 ||
                !endpoint.AbsolutePath.EndsWith("/", StringComparison.Ordinal) ||
                ((pinPublicKey || certificate.Length != 0) && !DigestPattern.IsMatch(certificate)) ||
                key.Length != 384 || key[0] < 128 || (key[key.Length - 1] & 1) == 0)
                throw new FormatException("更新服务配置无效。");
            directory = endpoint;
            pin = certificate;
            modulus = key;
        }

        internal static string Resource(string name)
        {
            using (var stream = typeof(ReleaseUpdates).Assembly.GetManifestResourceStream(name))
            {
                if (stream == null) return "";
                if (stream.Length > 4096) throw new InvalidDataException("更新配置过长。");
                using (var reader = new StreamReader(stream, Utf8)) return reader.ReadToEnd().Trim();
            }
        }

        internal Release Check()
        {
            using (var content = new MemoryStream())
            {
                using (var response = Request("latest.rmu"))
                using (var stream = response.GetResponseStream())
                    Transfer(stream, content, ManifestLimit, TimeSpan.FromSeconds(15));
                return VerifyManifest(content.ToArray());
            }
        }

        internal Release VerifyManifest(byte[] envelope)
        {
            if (!Configured) throw new InvalidOperationException("未配置更新服务。");
            return ParseManifest(envelope, modulus);
        }

        internal static Release ParseManifest(byte[] envelope, byte[] modulus)
        {
            int separator = Array.IndexOf(envelope, (byte)'\n');
            if (separator != 512 || envelope.Length <= separator + 1 || envelope.Length > ManifestLimit)
                throw new FormatException("版本清单格式无效。");
            byte[] signature = Convert.FromBase64String(Encoding.ASCII.GetString(envelope, 0, separator));
            byte[] payload = new byte[envelope.Length - separator - 1];
            Buffer.BlockCopy(envelope, separator + 1, payload, 0, payload.Length);
            using (var rsa = new RSACryptoServiceProvider(new CspParameters(24)) { PersistKeyInCsp = false })
            {
                rsa.ImportParameters(new RSAParameters { Modulus = modulus, Exponent = ReleaseExponent });
                if (!rsa.VerifyData(payload, CryptoConfig.MapNameToOID("SHA256"), signature))
                    throw new CryptographicException("无法验证发布签名。");
            }
            var data = Json(Utf8.GetString(payload));
            if (IntField(data, "schema") != 1) throw new FormatException("不支持此版本清单。");
            var version = ParseVersion(StringField(data, "version"));
            string notes = StringField(data, "notes");
            var package = data["windows"] as Dictionary<string, object>;
            if (package == null || Utf8.GetByteCount(notes) > 4096 || notes.IndexOf('\0') >= 0)
                throw new FormatException("版本清单字段无效。");
            string hash = StringField(package, "sha256");
            int size = IntField(package, "size");
            if (size < 1 || size > PackageLimit || !DigestPattern.IsMatch(hash))
                throw new FormatException("更新文件描述无效。");
            return new Release(version, notes, hash, size, envelope);
        }

        internal string Download(Release release, string profile)
        {
            if (release.Version <= InstalledVersion) throw new InvalidOperationException("仅可安装较新的版本。");
            string cache = Path.Combine(profile, "updates");
            Directory.CreateDirectory(cache);
            string package = Path.Combine(cache, PackageName(release.Version));
            string candidate = Path.Combine(cache, Guid.NewGuid().ToString("N") + ".part");
            try
            {
                using (var response = Request(Path.GetFileName(package)))
                using (var source = response.GetResponseStream())
                using (var output = new FileStream(candidate, FileMode.CreateNew, FileAccess.Write, FileShare.None))
                {
                    if (response.ContentLength >= 0 && response.ContentLength != release.Size)
                        throw new InvalidDataException("更新文件长度不符。");
                    Transfer(source, output, release.Size, TimeSpan.FromMinutes(5));
                }
                using (OpenVerifiedInstaller(candidate, release)) { }
                if (File.Exists(package)) File.Replace(candidate, package, null);
                else File.Move(candidate, package);
                return package;
            }
            finally
            {
                try { File.Delete(candidate); }
                catch (IOException) { }
                catch (UnauthorizedAccessException) { }
            }
        }

        internal static string PackageName(Version version) { return "Romate-" + version.ToString(3) + "-x64.msi"; }

        internal FileStream OpenVerifiedInstaller(string path, Release release)
        {
            if (release.Version <= InstalledVersion) throw new InvalidOperationException("仅可安装较新的版本。");
            var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read);
            try
            {
                using (var hash = SHA256.Create())
                    if (stream.Length != release.Size || Hex(hash.ComputeHash(stream)) != release.Digest)
                        throw new InvalidDataException("更新文件校验失败。");
                VerifyInstaller(path, release.Version);
                return stream;
            }
            catch
            {
                stream.Dispose();
                throw;
            }
        }

        private HttpWebResponse Request(string file)
        {
            ServicePointManager.SecurityProtocol = SecurityProtocolType.Tls12;
            var request = (HttpWebRequest)WebRequest.Create(new Uri(directory, file));
            request.AllowAutoRedirect = false;
            request.Proxy = null;
            request.Timeout = 8000;
            request.ReadWriteTimeout = 10000;
            request.CachePolicy = new System.Net.Cache.RequestCachePolicy(System.Net.Cache.RequestCacheLevel.NoCacheNoStore);
            if (pin.Length != 0)
            {
                request.ServerCertificateValidationCallback = delegate(object sender, X509Certificate certificate, X509Chain chain, SslPolicyErrors errors) {
                    if (certificate == null || (errors & ~SslPolicyErrors.RemoteCertificateChainErrors) != 0) return false;
                    using (var leaf = new X509Certificate2(certificate))
                    using (var hash = SHA256.Create())
                    {
                        var now = DateTime.Now;
                        if (leaf.NotBefore > now || now > leaf.NotAfter) return false;
                        var encoded = pinPublicKey ? EncodePublicKeyInfo(leaf) : leaf.RawData;
                        return encoded != null && Hex(hash.ComputeHash(encoded)) == pin;
                    }
                };
            }
            HttpWebResponse response;
            try { response = (HttpWebResponse)request.GetResponse(); }
            catch (WebException error)
            {
                if (error.Response != null) error.Response.Dispose();
                throw;
            }
            if (response.StatusCode == HttpStatusCode.OK) return response;
            response.Dispose();
            throw new IOException("更新服务没有返回可用内容。");
        }

        private static byte[] EncodePublicKeyInfo(X509Certificate2 certificate)
        {
            var context = (CertificateContext)Marshal.PtrToStructure(certificate.Handle, typeof(CertificateContext));
            IntPtr info = IntPtr.Add(context.Info, PublicKeyInfoOffset);
            uint length = 0;
            if (!CryptEncodeObjectEx(X509AsnEncoding, X509PublicKeyInfo, info, 0, IntPtr.Zero, null, ref length) ||
                length == 0 || length > 64 * 1024) return null;
            var encoded = new byte[length];
            if (!CryptEncodeObjectEx(X509AsnEncoding, X509PublicKeyInfo, info, 0, IntPtr.Zero, encoded, ref length) ||
                length != encoded.Length) return null;
            return encoded;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct CertificateContext
        {
            internal uint Encoding;
            internal IntPtr Encoded;
            internal uint EncodedLength;
            internal IntPtr Info;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct CertificateBlob
        {
            internal uint Length;
            internal IntPtr Data;
        }

        // 按 CERT_INFO 的字段布局定位 SubjectPublicKeyInfo，由 CryptoAPI 完成 DER 编码。
        [StructLayout(LayoutKind.Sequential)]
        private struct CertificateInfo
        {
            internal uint Version;
            internal CertificateBlob SerialNumber;
            internal IntPtr SignatureAlgorithmOid;
            internal CertificateBlob SignatureParameters;
            internal CertificateBlob Issuer;
            internal System.Runtime.InteropServices.ComTypes.FILETIME NotBefore, NotAfter;
            internal CertificateBlob Subject;
            internal IntPtr PublicKeyAlgorithmOid;
        }

        [DllImport("crypt32.dll")]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool CryptEncodeObjectEx(uint encoding, IntPtr type, IntPtr info, uint flags,
            IntPtr parameters, [Out] byte[] encoded, ref uint length);

        private static void Transfer(Stream input, Stream output, int limit, TimeSpan timeout)
        {
            var timer = Stopwatch.StartNew();
            var buffer = new byte[32768];
            int total = 0;
            int count;
            while ((count = input.Read(buffer, 0, buffer.Length)) != 0)
            {
                if (timer.Elapsed > timeout || count > limit - total)
                    throw new IOException("更新内容过长或下载超时。");
                output.Write(buffer, 0, count);
                total += count;
            }
        }

        private static Dictionary<string, object> Json(string text)
        {
            var value = new JavaScriptSerializer { MaxJsonLength = ManifestLimit, RecursionLimit = 8 }
                .Deserialize<Dictionary<string, object>>(text);
            if (value == null) throw new FormatException("更新配置格式无效。");
            return value;
        }

        private static string StringField(Dictionary<string, object> values, string name)
        {
            object value;
            if (!values.TryGetValue(name, out value) || !(value is string)) throw new FormatException("版本清单字段无效。");
            return (string)value;
        }

        private static int IntField(Dictionary<string, object> values, string name)
        {
            object value;
            if (!values.TryGetValue(name, out value) || !(value is int)) throw new FormatException("版本清单字段无效。");
            return (int)value;
        }

        internal static Version ParseVersion(string text)
        {
            Version version;
            if (!VersionPattern.IsMatch(text) || !Version.TryParse(text, out version) ||
                version.Major > 255 || version.Minor > 255 || version.Build > 65535)
                throw new FormatException("版本号无效。");
            return version;
        }

        private static string Hex(byte[] bytes) { return BitConverter.ToString(bytes).Replace("-", "").ToLowerInvariant(); }

        private static void VerifyInstaller(string path, Version version)
        {
            uint database;
            if (MsiOpenDatabase(path, IntPtr.Zero, out database) != 0) throw new InvalidDataException("无法读取更新安装包。");
            try
            {
                if (!string.Equals(ReadInstallerProperty(database, "UpgradeCode"), WindowsUpdateInstall.InstallerId("Upgrade"),
                        StringComparison.OrdinalIgnoreCase) || ReadInstallerProperty(database, "ProductVersion") != version.ToString(3))
                    throw new InvalidDataException("更新安装包的产品或版本不符。");
            }
            finally { MsiCloseHandle(database); }
        }

        private static string ReadInstallerProperty(uint database, string property)
        {
            uint view, record;
            if (MsiDatabaseOpenView(database, "SELECT `Value` FROM `Property` WHERE `Property`='" + property + "'", out view) != 0)
                throw new InvalidDataException("无法读取安装包属性。");
            try
            {
                if (MsiViewExecute(view, 0) != 0 || MsiViewFetch(view, out record) != 0)
                    throw new InvalidDataException("安装包缺少必要属性。");
                try
                {
                    uint length = 64;
                    var value = new StringBuilder((int)length);
                    if (MsiRecordGetString(record, 1, value, ref length) != 0)
                        throw new InvalidDataException("安装包属性无效。");
                    return value.ToString();
                }
                finally { MsiCloseHandle(record); }
            }
            finally { MsiCloseHandle(view); }
        }

        [DllImport("msi.dll", CharSet = CharSet.Unicode)] private static extern uint MsiOpenDatabase(string path, IntPtr persist, out uint database);
        [DllImport("msi.dll", CharSet = CharSet.Unicode)] private static extern uint MsiDatabaseOpenView(uint database, string query, out uint view);
        [DllImport("msi.dll")] private static extern uint MsiViewExecute(uint view, uint record);
        [DllImport("msi.dll")] private static extern uint MsiViewFetch(uint view, out uint record);
        [DllImport("msi.dll", CharSet = CharSet.Unicode)] private static extern uint MsiRecordGetString(uint record, uint field, StringBuilder value, ref uint size);
        [DllImport("msi.dll")] private static extern uint MsiCloseHandle(uint handle);
    }
}
