# 部署设计

## HTTPS 信令服务

可独立运行的 Go 服务在内存中保存短期会合。部署时使用域名和受系统信任的完整 TLS 证书链。TLS 在信令服务终止，也可经 TCP 代理转发。主机和信令服务各自从环境读取同一个 `REMOTE_ENROLLMENT_TOKEN`，对应 32 个随机字节的无填充 Base64url。邀请分发给 Android，注册令牌只分发给受信任的 Windows 主机。

```sh
CGO_ENABLED=0 go build -trimpath -o out/remote-signaling ./cmd/remote-signaling
./out/remote-signaling -listen 0.0.0.0:8443 -cert /etc/remote/tls/fullchain.pem -key /etc/remote/tls/privkey.pem
```

运行命令前由服务管理器注入注册令牌。由非特权账户运行，用 TLS 探测 `GET /healthz` 并期待 `204`。受信任证书工作时，Windows 主机用 `-signal https://signal.example.com:8443`。实验室自签证书操作见 [构建指南](BUILD_GUIDE.md#在模拟器验证跨网邀请)。

### 账号和设备目录

向服务追加 `-accounts-db /var/lib/remote/accounts.db`，用服务账户独占本地数据库目录并限制文件读取权限。账号、设备登记和已记住设备的续期凭证哈希保存在 bbolt。登录令牌和在线状态在服务重启后更新。已记住的 Android 可以用设备签名重新取得登录令牌。服务只允许一个实例打开该数据库文件。需要账号注册时，由服务管理器注入 `REMOTE_SIGNUP_TOKEN`。该令牌使用独立的 32 字节随机数，以无填充 Base64url 编码。登记完毕后可移除注册令牌并重启，已注册账号仍可登录。

仅使用逐设备注册时，服务无需配置全局 `REMOTE_ENROLLMENT_TOKEN`。Windows 主机改用操作员创建的 `REMOTE_DEVICE_TOKEN`，并启用本地 `-device-dir`。每个凭证独立撤销。 [账号和设备操作](BUILD_GUIDE.md#使用账号查看在线设备) · [接口](API.md#操作员账号和注册设备)

提供免账号设备连接时，保留 `-accounts-db` 并设置 `REMOTE_AUTO_REGISTER=1`。在 systemd 部署中把它写入 `/etc/remote/signaling.env` 后重启信令服务。Compose 从部署环境读取同名变量，默认为关闭。用同一个 HTTPS 信令地址及相应证书构建两端试用包。Windows 在首次启动时生成机器用户范围内的安装凭证，用 DPAPI 保存。信令只保存凭证摘要及登记记录。 [接口](API.md#自动登记和按设备-id-连接) · [试用包](BUILD_GUIDE.md#双端试用包)

## STUN 和 TURN

`REMOTE_STUN_URLS` 和 `REMOTE_TURN_URLS` 支持空格分隔的地址列表，总数最多八个。启用 TURN 时，`REMOTE_TURN_SECRET` 需包含另一组 32 个随机字节的无填充 Base64url，并与 Coturn 的 `static-auth-secret` 一致。信令签发的角色凭证在邀请到期后十五分钟到期。

```sh
export REMOTE_STUN_URLS='stun:turn.example.com:3478'
export REMOTE_TURN_URLS='turn:turn.example.com:3478?transport=udp turns:turn.example.com:5349?transport=tcp'
turnserver -c /etc/turnserver.conf
```

示例命令中的 ICE 地址由信令进程读取，Coturn 自身读取其配置文件。以 [Coturn 配置示例](../infra/coturn/turnserver.conf.example) 为起点，替换域名、证书路径和密钥，按部署环境配置公网地址及出网限制。示例使用 3478/UDP、5349/TCP 和 49160–49359/UDP，分别用于 STUN 或 TURN、TLS TURN、媒体中继。限额按实际带宽预算调整。 [Coturn 配置参考](https://github.com/coturn/coturn/blob/master/examples/etc/turnserver.conf)

当前服务适合单实例测试。自动证书续期、集中审计、连续监控及公开部署验收仍待完成。启用云资源或修改生产配置前取得授权。

### 单机公网试用部署

`infra/deploy` 提供独立 systemd 服务和 Compose 配置。没有容器运行环境时，`install-signaling.sh` 安装 Linux 信令二进制，`install-turn.sh` 启动独立用户和只读根目录中的 Coturn。Coturn 4.18.0-r0 的 OCI 发布清单摘要固定于 `compose.yml`。首次安装信令时生成的注册和 TURN 密钥只在服务器受限目录保存。按公网和服务器私网地址配置 Coturn，放行 TCP 8443、TCP/UDP 3478、TCP 5349 和 UDP 49160–49359。

试用构建可用 `Build-TrialPackages.ps1 -SignalOrigin <HTTPS地址> -SignalCertificate <公开PEM>` 将信令和证书预置在两端。试用证书有有效期，续签部署前需同步客户端信任。客户端 ICE 列表可以先启用 TURN UDP 和 TCP，终端系统信任中继服务器证书后再公布 TLS 端点。生产环境使用受系统信任的 TLS 证书，并记录续期和监控验证。

部署现状见 [进度](PROGRESS.md)。

## 试用服务器迁移

迁移时分别配置中继的公网地址和网卡私有地址，确认信令、更新和 Coturn 的端口可用。systemd 255 使用符号链接作为 `RootDirectory` 时出现 `226/NAMESPACE`。安装脚本现将已校验归档的实际目录写入单元，保留只读根、独立用户和受限挂载。

1. 备份设备目录和服务配置。bbolt 应使用一致性快照或停写后复制。迁移期间核对复制前后摘要、页完整性、账号、设备记录、九位 ID 索引和已保存登录。检查旧机是否产生新增登记，避免直接覆盖已使用的新库。
2. 在新机用独立密钥配置各服务，信令和 Coturn 共用新 TURN 凭证密钥。保留 `REMOTE_AUTO_REGISTER=1` 和原设备库。用公开证书校验 `/healthz` 返回 204，测试直连及强制 TURN UDP、TCP。
3. 构建含新地址、证书和旧渠道匹配信息的兼容包。使用原签名身份。先发布至新站并回读验签，再在旧站发布相同的包和清单。两站共用发布公钥，HTTPS 身份各自独立。确认旧客户端可取得新版，重启后使用新站。
4. 两台服务器的在线状态彼此独立。被控端和控制端应同时升级。旧站下线后，旧版本无法通过原地址检查或下载新版。用户可保留本机数据，用同签名 APK 和同产品族 MSI 覆盖安装。无需在用户系统中安装试用根证书。

直连视频由端点发送。估算服务器出口带宽时，需要同时考虑多路中继和安装包下载。参见[成本模型](SERVER_COST.md)和[迁移后构建参数](BUILD_GUIDE.md#迁移后构建参数)。

## 更新分发服务

更新目录可部署到 HTTPS 静态站点，也可用发布工具内置的独立服务。Linux 单机用 `install-updates.sh` 安装独立的 systemd 服务。服务以 `remote-release` 账号运行，只读公开制品和 TLS 配置，绑定 TCP 8444。部署前应确认端口空闲和防火墙范围。

```sh
CGO_ENABLED=0 go build -trimpath -o out/remote-release ./cmd/remote-release
sudo bash infra/deploy/install-updates.sh out/remote-release /path/to/fullchain.pem /path/to/privkey.pem
sudo /usr/local/bin/remote-release publish -config /path/to/update-config.json \
  -packages /path/to/staged-release -dir /srv/remote-updates
```

将该服务的 `/releases/` 路径通过 HTTPS 开放，客户端构建时使用相同基地址。上面的发布命令读取客户端公开配置，验证清单签名、两端包长度及 SHA-256，要求产品版本和 Android versionCode 同时递增。先写不可覆盖的版本化 MSI 与 APK，最后原子替换 `latest.rmu`。相同清单可以安全重试。清单禁用缓存，安装包可长期缓存，服务同时传输最多八个安装包。试用构建可用 `config -spki-cert <单张公开 PEM 证书>` 固定 TLS 公钥，或以 `config -pin <证书的 SHA-256>` 构建兼容旧配置的包。两种配置均检查主机名和证书有效期。正式渠道使用系统信任证书。

0.1.57 起安装包使用 `Remote-<版本>-x64.msi` 和 `Remote-<版本>-Android.apk`。旧客户端会自行拼接 `Romate-` 前缀，并拒绝跳转。内置服务允许两种前缀直接读取同一份文件，优先读取新名称，文件不存在时查找旧名称。静态站点需为两个名称提供相同内容。切换前核对新旧地址的状态码、长度和摘要，再发布新清单。发布工具会拒绝与旧地址已有内容冲突的文件。

发布服务只开放清单和匹配版本命名的安装包。发布签名私钥保留在离线签发机上。服务器只接收客户端公开配置和已签名制品。用 `HEAD /releases/latest.rmu` 核对路由和缓存策略，同时用真实客户端验证发布签名。

更新与信令使用独立证书，需分别监控有效期。对固定了更新服务公钥的客户端，续签时复用更新服务自己的 TLS 私钥，保留地址 SAN 并核对公钥摘要。信令证书变化或更新 TLS 换密钥需要提前更新客户端信任。长期渠道宜配置域名和可自动续期的系统信任证书。[签名构建](BUILD_GUIDE.md#签名更新包)
