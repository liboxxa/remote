# 服务端 API 设计

跨网邀请使用短期会合 API。服务要求 TLS 1.3。客户端对受保护请求发送对应的 `Authorization: Bearer <凭证>`，会合读取接口使用最多十秒的长轮询。

| 路径 | 方法 | 凭证 | 结果 |
| --- | --- | --- | --- |
| `/healthz` | GET | 无 | `204` |
| `/v1/rendezvous/{id}` | PUT | 已注册的 Windows 设备凭证或传统主机注册令牌 | 接受 JSON `{"host":"…","guest":"…"}`，返回 `201` |
| `/v1/rendezvous/{id}/ice` | GET | 主机或访客 | 返回 `iceServers` 与该角色的短期 TURN 凭证 |
| `/v1/rendezvous/{id}/offer` | PUT / GET | 访客发布，主机读取 | 加密 SDP offer |
| `/v1/rendezvous/{id}/answer` | PUT / GET | 主机发布，访客读取 | 加密 SDP answer 或拒绝 |

会合 ID 是 16 个随机字节的无填充 Base64url，角色凭证为同样格式的 32 字节值。每个会合有效三分钟。每个方向接受一次发布，完全相同的重试返回 `204`，覆盖返回 `409`。读取成功返回 `200`，单次等待超时返回 `204`，会合过期或不存在返回 `404`。服务限制为 256 个有效会合、128 个等待请求。发布正文为 `application/octet-stream`。[部署](DEPLOYMENT.md)

邀请格式为 `romate2 <HTTPS origin> <id> <seed> <SHA-256 证书指纹或 ->`。种子为 32 个随机字节。双方用 HKDF-SHA256 生成 32 字节密钥，salt 是 ID 的 ASCII 字节，info 分别是 `romate2/guest`、`romate2/offer`、`romate2/answer`。访客密钥编码为访客凭证。每个方向使用 AES-256-GCM，附加数据为 `romate2/<id>/<offer 或 answer>`，正文按 12 字节随机 nonce、密文和 16 字节标签排列。SDP 明文上限 48 KiB，拒绝消息使用一个单独的保留值。

## 绑定设备的邀请

`romate3 <HTTPS origin> <id> <seed> <证书指纹或 -> <Windows设备ID> <pair或bound>` 复用同一会合 API 和加密格式。设备 ID 是 P-256 SPKI DER 的 SHA-256 小写十六进制。加密前的正文由三部分组成，用两个 LF 分隔。依次是无填充 Base64url 的 SPKI DER、同样编码的 ASN.1 DER ECDSA 签名，以及原始 SDP。签名为 ECDSA-SHA256。

签名输入按 UTF-8 编码，字段间以 LF 分隔且结尾无 LF。字段顺序为 `romate-device/1`、消息用途、`pair` 或 `bound`、会合 ID、发送方设备 ID、接收方设备 ID、当前 SDP 的 SHA-256 小写十六进制。提议的用途为 `offer`，应答的用途为 `answer/<提议原始 SDP 的 SHA-256 小写十六进制>`。双方核对码取提议签名输入的 SHA-256 前四字节，以小写十六进制展示。整个签名正文受 48 KiB 限制。

## 操作员账号和注册设备

下列接口在信令服务配置 `-accounts-db` 后启用。账号名使用 3–32 个小写 ASCII 字母、数字、点、下划线或连字符，首位为字母或数字。密码使用 12–128 字节 UTF-8。账号登录令牌八小时有效，退出登录或信令服务重启时失效。

| 路径 | 方法 | 凭证 | 请求与结果 |
| --- | --- | --- | --- |
| `/v1/accounts/signup` | POST | 部署方签发的注册令牌 | `{"user":"…","password":"…"}`，成功返回 `200` 和 `{"token":"…"}` |
| `/v1/accounts/login` | POST | 请求体含账号和密码 | 同注册请求体和返回格式 |
| `/v1/accounts/session` | DELETE | 操作员令牌 | 退出登录，返回 `204` |
| `/v1/devices` | GET | 操作员令牌 | 返回本账号设备的 `id`、`name`、`online` |
| `/v1/devices` | POST | 操作员令牌 | `{"name":"…"}`，返回 `201` 和新设备，附一次性显示的 `token` 字段 |
| `/v1/devices/{id}` | DELETE | 操作员令牌 | 移除本账号设备，凭证失效，返回 `204` |
| `/v1/host/presence/{lease}` | PUT / DELETE | Windows 设备凭证 | 刷新或结束本次在线租约，返回 `204` |

设备凭证由 16 字节设备 ID、点、32 字节随机密钥组成，两段均使用无填充 Base64url。租约使用独立的 16 字节随机值，Windows 每 15 秒更新。信令以最近一次续期后 45 秒为有效期，旧租约的结束请求无法清除新租约。移除设备会关闭它在信令上的未过期会合，后续心跳和会合注册随即失效。已建立的媒体连接可使用 Windows 主机的断开控制结束。
