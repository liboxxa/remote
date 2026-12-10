# 客户端更新使用离线签名和静态分发

两端需要低开销地查找、验证和下载新版本，家庭试用者通常通过 MSI 和 APK 安装。分发渠道必须能独立于信令和中继更新。

采用独立 HTTPS 目录。客户端内嵌渠道地址和 RSA 3072 位公开密钥。版本清单首行为 Base64 签名，接下来是被签名的原始 UTF-8 JSON，包含协议版本、版本号、Android versionCode、更新说明和两端安装包的长度与 SHA-256。签名使用 SHA-256 和 RSASSA-PKCS1-v1_5。发布包地址由版本号按固定规则生成。

Windows 与 Android 已具备原生验证组件。使用静态渠道可复用通用 Web 服务器，也允许隔离部署内置服务。代码签名证书与清单签名密钥分别管理。只依赖 TLS 或同站点校验文件时，分发站点失陷会让攻击者同时替换包和摘要。更新包验签、版本比较和系统安装确认共同约束客户端更新。

试用配置可填写 `spki-sha256:<十六进制摘要>`，使用证书的 DER `SubjectPublicKeyInfo` SHA-256 值。客户端仍检查主机名和有效期。试用 HTTPS 证书复用同一密钥续签时，客户端可继续更新。已有指纹配置继续固定整张证书。正式渠道沿用系统证书信任，便于 TLS 密钥和证书轮换。 [Windows 公钥编码](https://learn.microsoft.com/en-us/windows/win32/seccrypto/constants-for-cryptencodeobject-and-cryptdecodeobject)

Windows 用原 MSI 产品族升级，Android 按应用 ID、版本和签名校验 APK 后交给系统。两端先验证文件和签名，服务端只传输静态文件。切换发布签名公钥需分发包含新信任配置的安装包。团队需要自动轮换、多签或多个更新渠道时，重新评估 TUF 等成熟框架。 [Android 安装会话](https://developer.android.com/reference/android/content/pm/PackageInstaller.SessionParams) · [Windows Installer 参数](https://learn.microsoft.com/en-us/windows/desktop/msi/standard-installer-command-line-options)

Windows 的闲时自动更新由用户主动开启。托盘进程请求主机核心暂停接收，核心在接受新请求与暂停之间原子判定，有待批准请求或远程连接时推迟安装。独立更新进程取得同一个单实例锁，验证清单和安装包，运行每用户 MSI，记录结果后按更新前的接收状态重启 Romate。安装过程中禁止 Windows Installer 自动关闭其他程序或重启系统。 [Windows Installer 的 Restart Manager 选项](https://learn.microsoft.com/en-us/windows/win32/msi/msirestartmanagercontrol)
