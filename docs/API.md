# 服务端 API 设计

跨网邀请使用短期会合 API。服务要求 TLS 1.3。客户端对每次请求发送对应的 `Authorization: Bearer <凭证>`，读取接口使用最多十秒的长轮询。账号、设备绑定和主动撤销 API 仍在规划中。

| 路径 | 方法 | 凭证 | 结果 |
| --- | --- | --- | --- |
| `/healthz` | GET | 无 | `204` |
| `/v1/rendezvous/{id}` | PUT | 主机注册令牌 | 接受 JSON `{"host":"…","guest":"…"}`，返回 `201` |
| `/v1/rendezvous/{id}/ice` | GET | 主机或访客 | 返回 `iceServers` 与该角色的短期 TURN 凭证 |
| `/v1/rendezvous/{id}/offer` | PUT / GET | 访客发布，主机读取 | 加密 SDP offer |
| `/v1/rendezvous/{id}/answer` | PUT / GET | 主机发布，访客读取 | 加密 SDP answer 或拒绝 |

会合 ID 是 16 个随机字节的无填充 Base64url，角色凭证为同样格式的 32 字节值。每个会合有效三分钟。每个方向接受一次发布，完全相同的重试返回 `204`，覆盖返回 `409`。读取成功返回 `200`，单次等待超时返回 `204`，会合过期或不存在返回 `404`。服务限制为 256 个有效会合、128 个等待请求。发布正文为 `application/octet-stream`。[部署](DEPLOYMENT.md)

邀请格式为 `romate2 <HTTPS origin> <id> <seed> <SHA-256 证书指纹或 ->`。种子为 32 个随机字节。双方用 HKDF-SHA256 生成 32 字节密钥，salt 是 ID 的 ASCII 字节，info 分别是 `romate2/guest`、`romate2/offer`、`romate2/answer`。访客密钥编码为访客凭证。每个方向使用 AES-256-GCM，附加数据为 `romate2/<id>/<offer 或 answer>`，正文按 12 字节随机 nonce、密文和 16 字节标签排列。SDP 明文上限 48 KiB，拒绝消息使用一个单独的保留值。
