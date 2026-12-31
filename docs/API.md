# 服务端 API 设计

跨网邀请使用短期会合 API。服务要求 TLS 1.3。客户端对受保护请求发送对应的 `Authorization: Bearer <凭证>`，会合读取接口使用最多十秒的长轮询。

| 路径 | 方法 | 凭证 | 结果 |
| --- | --- | --- | --- |
| `/healthz` | GET | 无 | `204` |
| `/v1/rendezvous/{id}` | PUT | 已注册的 Windows 设备凭证或传统主机注册令牌 | 接受 JSON `{"host":"…","guest":"…"}`，返回 `201` |
| `/v1/rendezvous/{id}/ice` | GET | 主机或访客 | 返回 `iceServers` 与该角色的短期 TURN 凭证 |
| `/v1/rendezvous/{id}/offer` | PUT / GET | 访客发布，主机读取 | 加密 SDP offer |
| `/v1/rendezvous/{id}/answer` | PUT / GET | 主机发布，访客读取 | 加密 SDP answer 或拒绝 |
| `/v1/rendezvous/{id}/lease` | PUT / DELETE | 主机 | 初始应答已发布后续期或关闭会合，成功返回 `204` |
| `/v1/rendezvous/{id}/restart/{round}/offer` | PUT / GET | 访客发布，主机读取 | 加密 ICE Restart offer |
| `/v1/rendezvous/{id}/restart/{round}/answer` | PUT / GET | 主机发布，访客读取 | 加密 ICE Restart answer |

会合 ID 是 16 个随机字节的无填充 Base64url，角色凭证为同样格式的 32 字节值。初始会合有效三分钟。每个方向接受一次发布，完全相同的重试返回 `204`，覆盖返回 `409`。读取成功返回 `200`，单次等待超时返回 `204`，会合过期或不存在返回 `404`。服务限制为 256 个有效会合、128 个初始等待请求和 256 个恢复等待请求。发布正文为 `application/octet-stream`。 [部署](DEPLOYMENT.md)

邀请格式为 `remote2 <HTTPS origin> <id> <seed> <SHA-256 证书指纹或 ->`。种子为 32 个随机字节。双方用 HKDF-SHA256 生成 32 字节密钥，salt 是 ID 的 ASCII 字节，info 分别是 `romate2/guest`、`romate2/offer`、`romate2/answer`。访客密钥编码为访客凭证。每个方向使用 AES-256-GCM，附加数据为 `romate2/<id>/<offer 或 answer>`，正文按 12 字节随机 nonce、密文和 16 字节标签排列。SDP 明文上限 48 KiB，拒绝消息使用一个单独的保留值。

支持 ICE Restart 的主机约每 15 秒续期，租约有效期 60 秒，最长持续 24 小时。轮次从 `1` 开始，以规范的十进制无符号 32 位整数表示。服务保留当前轮的提议和应答，接受下一轮提议时替换。恢复消息使用独立的 32 字节会话种子。HKDF info 和 AES-GCM 附加数据里的消息用途为 `restart/<轮次>/<offer 或 answer>`，其余封装与初始消息相同。两端在换路前刷新 ICE 配置和 TURN 凭证。 [恢复协议](PROTOCOL.md#原会话恢复)

## 绑定设备的邀请

`remote3 <HTTPS origin> <id> <seed> <证书指纹或 -> <Windows设备ID> <pair或bound>` 复用同一会合 API 和加密格式。设备 ID 是 P-256 SPKI DER 的 SHA-256 小写十六进制。加密前的正文由三部分组成，用两个 LF 分隔。依次是无填充 Base64url 的 SPKI DER、同样编码的 ASN.1 DER ECDSA 签名，以及原始 SDP。签名为 ECDSA-SHA256。

签名输入按 UTF-8 编码，字段间以 LF 分隔且结尾无 LF。字段顺序为 `romate-device/1`、消息用途、`pair` 或 `bound`、会合 ID、发送方设备 ID、接收方设备 ID、当前 SDP 的 SHA-256 小写十六进制。提议的用途为 `offer`，应答的用途为 `answer/<提议原始 SDP 的 SHA-256 小写十六进制>`。双方核对码取提议签名输入的 SHA-256 前四字节，以小写十六进制展示。整个签名正文受 48 KiB 限制。

## 操作员账号和注册设备

下列接口在信令服务配置 `-accounts-db` 后启用。账号名使用 3–32 个小写 ASCII 字母、数字、点、下划线或连字符，首位为字母或数字。密码使用 12–128 字节 UTF-8。账号登录令牌八小时有效，退出登录或信令服务重启时失效。

| 路径 | 方法 | 凭证 | 请求与结果 |
| --- | --- | --- | --- |
| `/v1/accounts/signup` | POST | 部署方签发的注册令牌 | `{"user":"…","password":"…"}`，成功返回 `200` 和 `{"token":"…"}` |
| `/v1/accounts/login` | POST | 请求体含账号和密码 | 同注册请求体和返回格式 |
| `/v1/accounts/session` | DELETE | 操作员令牌 | 退出登录，返回 `204` |
| `/v1/accounts/refresh/challenge` | POST | 记住设备的续期凭证 | 返回 `{"challenge":"…"}` |
| `/v1/accounts/refresh` | POST | 记住设备的续期凭证 | `{"proof":"…"}`，成功返回新操作员 `token` |
| `/v1/devices` | GET | 操作员令牌 | 返回本账号设备的 `id`、`name`、`online` |
| `/v1/devices` | POST | 操作员令牌 | `{"name":"…"}`，返回 `201` 和新设备，附一次性显示的 `token` 字段 |
| `/v1/devices/{id}` | DELETE | 操作员令牌 | 移除本账号设备，凭证失效，返回 `204` |
| `/v1/host/presence/{lease}` | PUT / DELETE | Windows 设备凭证 | 刷新或结束本次在线租约，返回 `204` |

设备凭证由 16 字节设备 ID、点、32 字节随机密钥组成，两段均使用无填充 Base64url。租约使用独立的 16 字节随机值，Windows 每 15 秒更新。信令以最近一次续期后 45 秒为有效期，旧租约的结束请求无法清除新租约。移除设备会关闭它在信令上的未过期会合，后续心跳和会合注册随即失效。已建立的媒体连接可使用 Windows 主机的断开控制结束。

登录或注册时可在 `X-Romate-Remember-Device` 发送 Android 持久身份 ID。成功时额外返回 `remembered`，该值与签名私钥配合使用。客户端以 `account-refresh`、`remembered`、一次性挑战、签名者身份和续期凭证 SHA-256 十六进制摘要签名，签名正文为 `login`。挑战一分钟内有效，成功后只能使用一次。续期凭证在 30 天未续期后失效，退出登录立即撤销。

## 从目录发起连接

Windows 的目录模式在租约 `PUT` 时附带 `{"proof":"…"}`。该签名证明使用 `directory-key`、`bound`、租约 ID、Windows 身份 ID 和登记设备 ID，签名正文是 Base64url 的临时 P-256 SPKI DER。启用设备密码时，签名正文还附带 LF 和 `password/1`。可接收连接的目录项包含 `lease` 与 `proof`。

设备目录项的 `code` 是服务分配的长期九位数字设备 ID。同账号可在设备列表中用它选择设备，连接接口继续接收内部设备标识。Windows 用本机设备凭证向 `GET /v1/host/dashboard` 获取自己的 `code` 及同账号其他设备的 `code`、`name`、`online`。设备撤销后原数字 ID 保留为已使用。

| 路径 | 方法 | 凭证 | 请求与结果 |
| --- | --- | --- | --- |
| `/v1/devices/{device}/connections` | POST | 所属账号的操作员会话 | `{"id":"…","lease":"…","proof":"…"}`，成功返回 `201` |
| `/v1/devices/{device}/connections/{id}` | GET / DELETE | 创建该请求的操作员会话 | 等待返回 `204`，主机反馈返回 `200` 和 `{"ready":true}` 或 `{"ready":false}`。删除返回 `204` |
| `/v1/host/connections/{lease}` | GET | 对应 Windows 设备凭证 | 最多八秒长轮询，返回请求 `id` 和 `proof`，无请求返回 `204` |
| `/v1/host/connections/{lease}/{id}` | PUT | 对应 Windows 设备凭证 | 发布 `{"ready":true}` 或 `{"ready":false}`，成功返回 `204` |

目录请求 ID 是独立的 16 字节随机 Base64url 值，同时作为会合 ID。Android 以 `directory-request` 和 `bound` 签名，接收方为 Windows 持久身份。签名正文包含 Android 临时 P-256 SPKI DER 和密文，两部分均为无填充 Base64url，以 LF 分隔。ECDH 共享秘密以 HKDF-SHA256 派生 32 字节 AES 密钥，info 为 `romate-directory-seed/1`。salt 与 AES-GCM 的附加数据均为 UTF-8 串 `romate-directory-seed/1\n<租约>\n<会合ID>\n<Windows身份ID>\n<Android身份ID>` 的 SHA-256。密文结构为 12 字节 nonce、32 字节加密种子和 16 字节认证标签。

密码模式使用固定长度的加密正文，包含 32 字节种子、1 字节密码长度及 128 字节密码区域，未使用部分补零。加密和签名绑定同一个租约、会合和双方身份。主机核验绑定关系和密码后才开始会合，并使用本机启用时选择的权限。已绑定 Android 在同一个支持密码的租约上也可发送只有种子的信封，进入逐次本机审批。服务器保留目录请求 90 秒，每个租约只处理一项请求。Windows 返回 `ready` 后，Android 使用原有 `remote3` 签名会合。

新控制端在同账号内首次连接时用 `directory-pair` 签发只有种子的信封。目录会合批准后沿用 `remote3` 的 `pair` 模式，请求还须在 Windows 本地按同一核对码批准才建立持久绑定。

## 自动登记和按设备 ID 连接

信令配置 `REMOTE_AUTO_REGISTER=1` 后提供以下入口。Windows 首次启动生成并保存随机的逐安装凭证，格式与设备凭证相同。信令分配一个九位数字 ID，配合同一凭证重试可保留该 ID。自动登记设备的面板只返回本机 ID，不列出其他设备。

| 路径 | 方法 | 凭证 | 请求与结果 |
| --- | --- | --- | --- |
| `/v1/host/enroll` | PUT | Windows 逐安装凭证 | 空请求体，首次登记和重试返回 `204`。冲突返回 `409`，限速返回 `429`，达到 4096 个登记或存储暂不可用时返回 `503` |
| `/v1/link` | POST | 无 | `{"code":"123456789"}`。在线且空闲时返回 `200` 和设备目录项，另含 `token`。未知或离线返回 `404`，繁忙返回 `409`，限速返回 `429` |
| `/v1/link/connections` | POST | 对应设备的 `token` | 请求格式和结果沿用账号目录连接接口 |
| `/v1/link/connections/{id}` | GET / DELETE | 创建该请求的 `token` | 接口行为沿用账号目录连接接口 |

连接令牌两分钟有效，只允许对同一个目标发起、查询和取消连接请求。Android 使用 `directory-pair` 提交签名请求，可在加密信封携带密码。Windows 验证正确的密码后开始会合，无密码时仍要求本地核对和批准。

Windows 在固定密码首次验证成功后，通过端到端加密会话发送 `remember/<授权>`。后续可在同一请求的加密信封中使用该授权。授权绑定 Android 持久签名身份及 Windows 当前固定密码的验证器，必须由已绑定设备签发连接请求。修改固定密码会使旧授权失效。信令接口和数据模型沿用原目录会合，服务不会读取密码或设备授权。

## Android 主动观看邀请

手机通过已配置并固定证书的 HTTPS 服务执行 `PUT /v1/host/enroll` 和 `PUT /v1/rendezvous/{id}`。使用 Android Keystore 的安装凭据，不发布设备目录或申请无人值守。双方经原有 `ice`、`offer`、`answer` 接口完成一次性会合。临时失败只在剩余时间内有限重试，同一条答复重发原密文。仍需允许设备登记的服务配置。没有新增公网接口。[协议](PROTOCOL.md#手机观看邀请)
