# 安全设计

Phase 1 连接需要主机本地确认。配对应绑定设备公钥和本次会话协商内容。设备公钥初次绑定可使用现场可信的高熵数据交换，短码方案需独立审查并防止离线猜测。后续协商须校验远端密钥和签名的会话上下文，包含会话 ID、双方身份、短期有效期、随机挑战及 DTLS 指纹。会话凭证限单次用途，对登录和连接请求限速并保留无敏感数据的安全审计。

权限按控制、剪贴板、文件等能力授权。端点展示持续可见会话状态及立即终止操作。断连、撤销、超时或权限变化应关闭数据通道并释放输入状态。密钥由 Windows DPAPI/CNG 和 Android Keystore 保护，VPN 或 LAN 环境不能替代鉴权。

公网 TURN 使用短期凭证、会话及带宽限额、出网和目标地址限制。发布前审计依赖、升级签名和完整性，覆盖会话重放、身份替换及中继滥用。 [RFC 8827](https://www.rfc-editor.org/rfc/rfc8827.html)

更新清单以客户端内嵌的公钥验证离线签名。客户端限制下载长度和时长，拒绝重定向，并核对签名清单中的包长度与 SHA-256。Windows 核对安装包产品族及版本。闲时自动安装默认关闭，仅对已登记的每用户安装开放。主机核心在同一个状态锁中处理连接请求和更新暂停，已有请求或会话时继续接收当前会话的操作。安装进程复核签名和 MSI 内容，使用当前用户的 Windows Installer 权限。Android 核对应用 ID、版本及已安装 APK 的签名证书，并要求系统确认安装。发布者保管签名密钥，HTTPS 分发服务仅需读公开文件。 [更新设计](adr/0003-signed-release-feed.md)

## 试用渠道迁移

迁移关系编入经原渠道签发的双端安装包。Windows 匹配保存的原地址及本机按原 PEM 摘要命名的证书路径。如果原文件仍存在，同时复核其摘要。新地址有独立的本机登记文件。迁移通过临时文件和不可覆盖的移动操作复制 DPAPI 密文，保留已存在的新登记、原登记和原有控制权限。历史控制端条目按旧地址及九位 ID 匹配，连接时继续核对主机身份。

Android 在 Keystore 解密后对照旧 HTTPS 地址和证书指纹，符合迁移关系时更新并重新密封。控制设备私钥、主机密码和保存的授权留在原设备。设备别名随地址迁移，不参与授权。两端 HTTPS 校验、更新清单签名、设备签名和逐次批准流程保持生效。服务器备份包含敏感的设备记录及运行配置，需限制访问并加密保存。

## 已验证的局域网会话边界

主机开启临时自签 P-256 证书，Android 对邀请中的证书 DER SHA-256 做固定校验，继续使用系统主机名校验。HTTPS 不跟随重定向。双方先通过可信渠道交换邀请，HTTP 携带的 256 位令牌在两分钟内单次兑换。核对码关联同一个 SDP，其用途是帮助操作者确认屏幕上待处理的那次连接。证书指纹、邀请令牌与 WebRTC DTLS 指纹分别约束 TLS 服务、授权资格和媒体对端。

Windows 主机明确展示连接请求，手动批准、Pion 连接及可靠数据通道打开后，才启动桌面编码。Android 退至后台或操作断开时终止会话。Android WebView 只加载包内资源。Windows WebRTC 的远端地址限私有 IPv4，回环仅用于回环绑定。局域网持久绑定及生产安全审查待后续交付。

Android 仍可见但被临时系统窗口覆盖时保留会话，先释放已按下的键鼠并暂停剪贴板。回到会话后恢复已有授权。Windows 仅从普通桌面取得系统光标及其图像。 [外接键鼠验收](TEST_PLAN.md#外接鼠标与远端光标)

## 本地键鼠授权与释放

启动主机时通过 `-enable-control` 开放审批选项，仍需操作者在本机输入 `control <核对码>`。原有 `allow <核对码>` 只允许观看。Windows 在接受输入前确认非管理员交互进程、WinSta0 的 Default 桌面，并显示可关闭的状态窗口。每个输入批次确认桌面仍在正常状态。Win32 SendInput 保留系统 UIPI 权限检查。关闭状态窗口、停止会话或离开正常输入桌面会触发清理。

可靠通道只接受受限键码、按键状态、三种鼠标按键、滚轮、有限长度 Unicode 文字和清理命令。移动通道按独立序号丢弃陈旧数据，不能驱动按键。输入速率有上限，僵持释放在权限可用时短暂重试并记录失败。主机只跟踪本会话成功注入的按下状态。实体键鼠同时介入时共享 Windows 输入状态。远端主动按下左键时，可能结束当前来自其他输入源的左键拖动。进入会话、悬停及仅观看均不会主动重置左键。 [Microsoft SendInput](https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-sendinput)

焦点查询限于已获键鼠权限的正常交互桌面。Windows UI Automation 只核对当前焦点是否可编辑，限时返回布尔结果。协议不传递控件名称、文字或所属应用，过期的输入轮次不能唤起 Android 键盘。

## 会话隐私屏

0.1.51 的 Windows 键鼠控制授权包含隐私屏。设置、申请连接的勾选框与启用说明标明此范围。默认不遮挡。通过原有设备密码、已保存授权或本机批准获得键鼠控制后，控制端可在会话中请求开启，不再弹窗。仅观看没有对应的输入通道。主机只在键鼠设备已就绪、输入已同步、正常交互桌面有效时处理请求。切换分辨率、重启 ICE 时暂停输入并取消尚未执行的开启请求，已开启的遮挡在原授权恢复期保留。结束会话自动清理窗口、注册的快捷键和输入状态。

Win32 输入状态线程为每块显示器建立一个不获取焦点、鼠标穿透的置顶窗口。窗口明确提示正在远程控制，原有状态窗口同时显示「退出隐私屏」和「断开连接」按钮。键盘和鼠标仍可在本机使用。`Ctrl + Alt + Shift + P` 或本机退出按钮会在当前会话禁用再次开启。切勿在遮挡时盲点下方应用。没有修改显示驱动、亮度或分辨率。Windows 会话、UIPI 和安全桌面检查保持有效。

Windows 10 版本 2004 以上且 DWM 合成有效时，使用 `WDA_EXCLUDEFROMCAPTURE` 只从采集中排除遮挡窗口，保留共享提示。最多覆盖 16 块屏幕。开启时逐屏确认可见性、尺寸和采集排除状态。快捷键冲突、创建失败、显示布局改变或遮挡窗口状态失效时撤除遮挡并报告不可用。等待主机确认前、状态未知或不可用时勿展示敏感内容。其他置顶窗口、通知、独占全屏、系统和硬件界面可能仍会出现。本功能不限制旁人使用本机，也不防止录屏，不能代替锁屏或实际的访问控制。

[微软窗口采集范围](https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-setwindowdisplayaffinity) · [分层窗口与命中测试](https://learn.microsoft.com/windows/win32/winmsg/window-features#layered-windows) · [本机快捷键](https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-registerhotkey)

## 跨网邀请

Windows 通过可信渠道把高熵邀请交给预期的访客，Android 同时核对信令服务的 TLS 身份。凭借仅端点持有的邀请种子验证 SDP 及其中的 DTLS 指纹，信令服务保管角色凭证的哈希和加密内容。Windows 先验证提议，再展示本地授权及核对码。TURN 传输受 WebRTC 的 DTLS/SRTP 保护。邀请一旦泄露，取得它的人可发起待批准的访客请求。邀请应在三分钟内使用，避免写入共享日志。 [会合 API](API.md) · [RFC 8827](https://www.rfc-editor.org/rfc/rfc8827.html)

启用设备目录后，Windows 使用当前用户的 DPAPI 保护持久私钥，Android 使用 Android Keystore 签名。两端对具体会合、角色、对端身份和 SDP 签名，提议核对码也覆盖这些字段。首次绑定由 Windows 显式开启，并在两端核对后批准。普通绑定会话要求两端保存的设备 ID 与签名匹配，并继续逐次授权。撤销影响后续会话，当前会话使用现有断开操作结束。 [设备签名格式](API.md#绑定设备的邀请) · [Windows DPAPI](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) · [Android Keystore](https://developer.android.com/privacy-and-security/keystore)

## 操作员账号和在线状态

账号密码通过 Argon2id 和各自的随机盐保存。登录按账号与来源网络限速，密码哈希计算最多四个并行。注册另需部署注册令牌。操作员登录、续期与 Windows 注册使用独立凭证，服务只保存随机凭证的哈希。续期还需绑定的 Android Keystore 私钥签发一次性挑战。客户端用 Keystore 保护本机凭证，退出登录会让服务撤销续期授权。 [账号 API](API.md#操作员账号和注册设备) · [Android Keystore](https://developer.android.com/privacy-and-security/keystore)

从目录使用密码连接要求已完成端点绑定。Android 验证 Windows 持久身份为当前租约签发的临时公钥，Windows 验证请求来自指定且仍在信任列表中的 Android 持久身份。同一账号的 Android 首次连接可发起另行签名的无密码绑定请求，两端在 Windows 本机批准前显示核对码。ECDH、HKDF-SHA256 与 AES-GCM 将会合种子绑定至租约、会合和两端身份。服务只转发签名信封，SDP 继续使用现有会合加密。协商待许可时 Windows 不启动屏幕编码或键鼠输入。 [目录 API](API.md#从目录发起连接) · [HKDF 标准](https://www.rfc-editor.org/rfc/rfc5869.html)

Windows 图形版上线时生成只保存在主机进程中的十二位数字临时密码，十分钟到期，成功验证一次后即轮换。固定密码由用户在本机设置，可关闭。密码随请求签名和同一租约在端到端加密信封内交给 Windows。信令为自动登记设备按目标和来源限制访问，按设备 ID 发出的短时令牌只赋予提交连接请求的权限。Android 验证 HTTPS 证书和主机签名，连接成功后保存公钥身份供重连核对。正确的密码允许自动登记设备完成首次连接，主机仍限制猜测速度。无密码请求由 Windows 本机核验和批准。错误密码会被拒绝。连接时显示权限及状态，可从本机断开。固定密码验证器以独立随机盐和 Argon2id 派生，保存时再由本机 Windows 当前用户的 DPAPI 保护。Windows 的设备注册凭证和连接配置同样用 DPAPI 保存。 [OWASP 密码存储](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html) · [Windows DPAPI](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata)

固定密码验证成功后，Windows 在原加密会话中发回由当前密码验证器和 Android 签名身份派生的设备授权。Android 以 Keystore 密钥加密保存该授权，重连请求仍需由原设备签名。Windows 换密码时重新生成验证器与盐，使旧授权失效。Windows 解除绑定后拒绝该设备原有的授权。临时密码和逐次批准均不签发长期授权。

新版 Android 可在 offer 中声明 `a=x-romate-saved-access:1`。Windows 将设备授权加入端到端加密且签名的应答，Android 校验 Windows 身份后保存，在应用 SDP 前移除授权字段。旧版 Android 使用原可靠通道接收授权。

短时恢复仅作用于原来已批准的连接。发现网络中断后，Windows 释放远程按下的键和按钮，暂停注入。恢复时，同一有序输入通道上的新同步确认会先排空早于它的旧消息。鼠标移动使用新的轮次，旧移动包在恢复后继续丢弃。用户手动断开或恢复窗口用尽时结束当前会话。 [恢复协议](PROTOCOL.md#原会话恢复)

跨网 ICE Restart 的加密种子由 Windows 独立生成，经已经批准的 DTLS 通道发给 Android。提议与应答按轮次及方向分别认证。两端校验原 DTLS 身份和媒体描述，换路沿用该次审批的权限。信令服务只处理密文，主机会在退出时结束短期租约。 [信令 API](API.md)

系统声音需要另行批准。新版两端还需要 Android 在已认证的可靠通道上发出开启请求，Windows 才启动默认播放设备的环回采集。静音会立即关闭 Android 播放并请求主机停止发送。双端支持转播、键鼠权限与声音权限都已批准时，控制端可根据本地偏好自动发出开启请求。被控端保留关闭声音共享的设置。恢复会保留最新的声音开关状态与原有审批。音频通过 WebRTC SRTP 发送，采集进程与该次共享会话一起结束。 [声音控制协议](PROTOCOL.md#系统音频控制)

Windows 主窗口通过子进程继承的标准管道传递设置、核对码和审批。图形选项仍由 Go 主机校验每次请求的范围和时限。点击复制邀请时使用 Windows 的剪贴板历史和云同步排除格式。确认请求时清除窗口中的邀请，关闭主窗口会结束当前会话。 [Windows 剪贴板格式](https://learn.microsoft.com/en-us/windows/win32/dataxchg/clipboard-formats#cloud-clipboard-and-clipboard-history-formats)

文本剪贴板权限在 Windows 设置和本次确认中独立配置。新安装默认选中键鼠和剪贴板，升级时沿用用户已保存的权限。获准的连接需收到双端的自动同步允许，只读取此后新复制的纯文本，跳过本地敏感和排除标记。Android 只在会话界面获得焦点时读取。同步写入沿用系统敏感标记或剪贴板历史和云同步排除格式，以防回发。断网和结束时停用自动处理并清空预览，日志及审计不记录正文。 [Windows 剪贴板格式](https://learn.microsoft.com/en-us/windows/win32/dataxchg/clipboard-formats#cloud-clipboard-and-clipboard-history-formats) · [Android 剪贴板](https://developer.android.com/develop/ui/views/touch-and-input/copy-paste)

## 连接诊断

报告由已知状态、时间和有界数值生成，各端把最近结束的报告保存在应用本地，用户可清除。候选地址只在 Android WebView 内用于识别 IPv4 或 IPv6，原始地址、凭证、邀请、设备 ID、剪贴板内容和详细错误文本均不写入报告。用户主动复制时沿用系统敏感或排除同步的剪贴板标记。 [验收](TEST_PLAN.md#连接诊断)

文件传输需要 Windows 单独授权，接收每个文件时仍需在本机确认。网络消息只提供文件名和长度，目标路径由本地系统选择器提供。Windows 数据先写入临时文件，通过完整性校验后以不覆盖模式发布。Android 暂存在应用私有缓存，校验后由用户通过系统文件选择器保存。应用不请求广泛存储权限或持久化文件选择器的访问授权。断开会清理未完成传输，程序不会执行收到的文件。 [Android 存储访问框架](https://developer.android.com/training/data-storage/shared/documents-files)
