# 交接

## 0.1.56 的交接事项

产品提交 `9d0ca1e` 已发布，双端安装包和清单已从公网回读，本机 Windows 已升级并恢复在线。另一台电脑、实体手机未操作。Android 模拟器隔离副本通过正式包覆盖安装，旧版应用内更新入口未在等待期内显示标记。按用户要求停止验证，不主动发起系统授权。[发布记录](PERFORMANCE.md#2026-12-31--0156-发布记录)

画质保护和管理员窗口协助均由被控 Windows 执行，Android 默认键鼠由手机端执行。建议两端都升级后新建连接。怕模糊时先设「全部自动」，再分开对照分辨率和画质。使用相同滚动负载记录请求值、实际尺寸、预算、缓冲、重传、解码和输入回报。有足够的宽带标称速率也可能出现实时包丢失、画面等待和保护降档。[复测及边界](LINK_TRIALS.md#0156-持续吞吐与画面积压)

只在用户本人位于被控电脑前、准备授权时使用「申请连接」和「本次允许操作管理员窗口」。本地先核对码并批准键鼠，再通过 Windows 权限提示并核对单次确认窗口。只在所需的这一次授权，关闭顶部窗口即可断开。安全桌面、锁屏和其他软件启用后的拦截不在控制范围内。此次不弹出实际权限提示。现场验收前先测拒绝，再测非敏感的同用户管理员窗口，最后验证恢复普通权限。[安全设计](SECURITY_DESIGN.md#单次管理员窗口协助)

提交树只保留合成回归入口和统计摘要。测试主机、标记 APK 和专用模拟器都与正式包隔离。切勿用合成主机替换安装版。发布材料在 `out/rehearsal-0.1.56`，保留旧版清单与正式包。下一次真实对照不要记录用户桌面内容、密码、输入文字或完整设备编号。

排查首次连接时分开量批准至就绪、应答至首帧、主机首帧至控制端回调。图形设备准备会占用应答前的时间。读取被控端本机诊断的准备耗时，确认有无改用兼容采集。模拟器回归需跑 `slowstart` 与 `startgap`，不能把主动注入的单次暂停与额外暂停合并。[本轮验收场景](TEST_PLAN.md#0156-弱网控制默认值与本机授权)

## 0.1.55 的交接事项

北京时间 2026-12-30 20:16 发布 **0.1.55 / Android 57**，产品提交 `a38f5f9`。公网回读清单和双端包均通过。Windows 本机完成覆盖安装并上线。专用 API 35 模拟器从正式版 0.1.54 应用内升级，冷启动后核验版本和安装包。现场 Android 使用者确认同一台设备已出画，未采集其协商明细。离线包和免安装包在 `out/release`，演练目录为 `out/rehearsal-0.1.55`。[发布核验](PERFORMANCE.md#2026-12-30--0155-发布核验)

控制端先升级可获得本地视频协商兼容处理。要获得主机实测线路、保护原因及完整回直连能力，两端均应升级后再新建连接。使用「全部自动」与「自动（直连优先）」。手机若在首帧前报本地视频参数错误，按[故障排查](TROUBLESHOOTING.md)区分本地协商、主机授权、ICE 和首帧解码。兼容模式仅影响这次会话。

诊断时先核对时间和终端，再看会话中是否用过中继、当前路径和直连试探结果。中继计量为零不能排除视频排队。一条收到有效的 ICE 映射也不能说明两端一定可以互通。记录保护触发和解除时的实际尺寸、带宽、解码帧率和缓冲。不要公开设备编号、候选地址、原始日志、邀请码和密钥。[场景与测试边界](LINK_TRIALS.md#0155-视频兼容与选路复测)

## 0.1.54 的交接事项

2026-12-30 北京时间 12:49 已发布 **0.1.54 / Android 56**，产品提交 `5fc7c0e`。公网回读三件均通过。Windows 本机已升级并在线，专用 API 35 模拟器已从 0.1.53 应用内覆盖升级并在冷启动后核验。用户暂不做真机复测。0.1.50 至 0.1.53 可从「设置 → 版本与更新」升级。旧入口不可用时用 `out/release/Romate-0.1.54-离线升级.zip` 保留数据覆盖安装。另有 `out/release/Romate-0.1.54-Windows-免安装.zip`，完整解压后使用，与安装版共用用户资料和单实例。关闭主窗口仍驻留托盘，彻底退出请从托盘菜单操作。[版本、摘要、验签和兼容性](PERFORMANCE.md#2026-12-30--0154-发布核验)

控制端和被控端同时升级并新建连接。默认使用「全部自动」。若一操作就断，分别记录是否处于同步、换屏或换路，是否看到 Windows 拒绝操作的提示，核对会话报告中的线路、点击回报数、画面匹配数、网络和解码。报告只需相对时间和统计，去掉设备身份、邀请及私密内容。按[故障证据与复测](LINK_TRIALS.md)复现，勿在真实用户桌面注入测试操作。

- Windows 与 Android 共用接收脚本。更换脚本后两端都要重建。正式 APK 包含主动共享、声音和标注能力，需采用四 ABI 构建，测试用的计时和邀请入口不能进入发布包。仅使用专用模拟器做自动化升级。
- 本轮测试主目录为 `out/rehearsal-0.1.54`。压测、静态研究和合成采集均在正式包以外。测试二进制中带模拟输入和网络整形，禁止替换用户已安装的程序。原有信令、更新及中继服务无需更改配置。
- 复测优先选同一台手机，在蜂窝、Wi-Fi、切换时连续滚动和点击，再做拖动与松键。将设备端耗时、呈现回调和用户观察分别记录。先前的手机实测来自 UU，Romate 的模拟结果不代表同款真机。详见[对照](UU_STUDY.md)、[覆盖与差距](FEATURE_PARITY.md)和[网络交接](NETWORK_DESIGN.md)。

## 历史交付

2026-12-24 发布 **0.1.53**（Android versionCode 55，产品提交 `8ee5651`）。本机 Windows 已从 0.1.52 经空闲更新启动并上线，隔离 Android API 35 已从正式 0.1.52 覆盖安装并验证会话侧栏。0.1.50 至 0.1.52 可在「设置 → 版本与更新」升级。0.1.49 及更早版本的旧入口失效后，请用 `out/release/Romate-0.1.53-离线升级.zip` 或 `out/release/0.1.53` 内的相应安装包保留数据覆盖安装。公网回读文件位于 `out/rehearsal-0.1.53/readback`。[发布核验](PERFORMANCE.md#2026-12-24--0153-发布核验)

0.1.53 调整了自动码率和播放策略。复测请用 Android 控制 Windows，选「全部自动」，保持同一路径，分别观察静止、滚动和带宽恢复后的画面。对照当前 RTT、近期最低值、NACK 和缓冲，区分链路与接收端造成的延迟。高刷真机和运营商异地复测仍待进行。极窄链路首帧和突降时的大关键帧仍可能造成延迟峰值。[弱网直连实测](PERFORMANCE.md#0153-弱网直连实测)

2026-12-24 发布的 **0.1.52**（Android versionCode 54，产品提交 `ae6f845`）修复 Windows 小窗口里权限较多时「允许连接」和「拒绝」按钮被裁掉的问题。当时本机等待原会话自然结束后才更新。第三方应用特定覆盖层仍需单独复测。[公网回读](PERFORMANCE.md#2026-12-24--0152-发布核验) · [按钮命中](PERFORMANCE.md#0152-连接请求窗口)

2026-12-24 已发布 **0.1.51**（Android versionCode 53，产品提交 `c0c6546`）。新机上的签名更新渠道已通过双端公网回读核对。本机 Windows 及隔离 Android API 35 模拟器均从 0.1.50 实际覆盖升级。[签发摘要和安装记录](PERFORMANCE.md#2026-12-24--0151-发布核验)

会话隐私屏由已获键鼠权限的控制端开启，默认关闭。本机可退出或断开。[使用说明](../README.md#快速启动)

0.1.51 在本机保留 `out/rehearsal-0.1.51` 作为构建和回归目录。发布仅用 `out/release/0.1.51` 内的正式 MSI、APK 与签名清单。试验中的 Go overlay、测试信令和受控网络都不属于发布内容。两端升级后重连以启用完整打洞策略及 Android 的 2K120 协商。详见[回归步骤](TEST_PLAN.md#0151-直连拥塞与点击)、[性能数据](PERFORMANCE.md#0151-直连与交互实测)。

2026-12-23 发布的 **0.1.50**（Android versionCode 52）是迁移过渡版。公网试用信令、Coturn 和更新服务已迁至新机。0.1.49 和更早的试用版使用原公网地址。旧机计划北京时间 15:00 到期，交接时未关停旧机。保留 0.1.50 用于版本对照和升级回归，迁移用户可直接覆盖安装上文的新版。见[实测](PERFORMANCE.md#2026-12-23--试用服务器迁移)。

后续发版使用[迁移后构建参数](BUILD_GUIDE.md#迁移后构建参数)。发布机的 `Romate.ReleasePublisher/deployment.json` 指向新机，`trial-20261223` 保存信令、更新和兼容构建的公开配置。使用专用 SSH 密钥，由持有人在本机解锁。新旧服务备份在同目录下受限的 `cutover-20261223` 中，归档由 Windows 当前用户 DPAPI 保护。不要把该目录当成用户安装包发送。原信令证书开发 stash 仍保留。

新机控制台显示实例到期日为 2027-01-23，新机试用证书于北京时间 2027-12-23 14:14 到期。需由服务器所有者确认续期。信令和 TURN 共用新生成的中继密钥，注册和邀请令牌也已重新生成。手工接入的新设备需按新机配置操作。旧机的证书到期记录仅作历史参考。

2026-12-18 已发布 **0.1.49**（Android versionCode 51）。产品源码 `92e7671`，签发物在 `out/release/0.1.49`，公网回读件在 `out/rehearsal-0.1.49/public`。发布后已从公网验签并核对三件制品。Windows 0.1.48 自检验证提示和 MSI 下载，另完成实际空闲自动升级并确认主机恢复在线。隔离 Android 模拟器完成应用内升级和重启后的版本、摘要检查。参见[实测与摘要](PERFORMANCE.md#2026-12-18--0149-发布核验)。`88bfa4e` 仅修复 Windows 测试夹具日志并发读取，不进入产品包。

发布时信令健康检查返回 HTTP 204，当前客户端固定的信令证书于北京时间 2027-01-09 13:36 到期。迁移或续期需提前安排并核对旧客户端兼容性。此次仅更新分发制品，未改生产配置或重启服务。原信令证书迁移的 Git stash 保留。

按[双端直连、换路和纯 CPU 兼容性](TEST_PLAN.md#双端直连换路和纯-cpu-兼容性)复测。首个视频统计的时间包含上报时机，记录控制端点击、实际解码、主机输入和画面返回时要分开计时。4K 测试图长测保留同一连接的逐秒统计。现场卡顿应先确认是断开、主机采集停滞、网络拥塞或接收端解码跟不上，再检查当前显示器、编码后端、实际生效档位和恢复时长。

异地网络需分别记录首次路径和换路后路径。两端更新后重连才能启用可靠暂停和六字段解码反馈。后续在 Intel、AMD、基本显示驱动和实体 Android 上比较相同负载，保留原屏授权、输入同步及安全桌面边界。兼容性环境变量仅用于单进程诊断，发版目录不包含测试替身。

2026-12-12 已发布 0.1.48（Android versionCode 50）。从 `3da80d7` 重建 Windows 主机、采集程序和双端安装包。签发制品在 `out/release/0.1.48`，公网回读件在 `out/rehearsal-0.1.48/public`，签名和摘要核对通过。控制端和被控端更新后重新连接。

后续按[跨设备编码和弱网恢复](TEST_PLAN.md#跨设备编码和弱网恢复)复测。先区分源屏幕刷新率、编码器目标帧率、实际发送节拍和控制端解码帧率，再比较画质。特别跟踪大关键帧之后的重传、抖动缓冲和实际生效档位。仍需 Intel、AMD、实体 Android 和异地网络的交叉测试。

0.1.47 的手动档停帧救援需要控制端和被控端都更新。异地复测记录双方版本、路径、切档前后的实际解码帧率和 RTT；区分输入暂时挂起、视频停帧和连接确实结束。 [回归步骤](TEST_PLAN.md#公网切画质与解码恢复)

排查远端 CI 提示时，用通知里的提交号定位运行，并核对每个任务的 Annotations。旧提交的失败记录会保留；同一提交的重跑记录用 attempt 编号区分。

Windows CI 的软件编码日志分别报告同一条全高清码流在 60 和 30 FPS 档的实际帧率。复核全高清实时性能时，在固定机器上运行严格模式。 [Windows CI 回归](TEST_PLAN.md#windows-ci-回归)

0.1.46 的公网包位于本地归档目录 `out/release/0.1.46`（Android versionCode 48）。低带宽复测时记录限流规则命中计数和首帧后的解码帧数，重点区分成功配对、出现首帧和持续刷新三个阶段。

0.1.45 两端更新后重连，Windows 会话设置中可选择最高分辨率及 120 FPS。排查卡顿时同时记录两端版本、被控显示器尺寸和刷新率、编码后端、控制端实际解码帧率以及候选路径。首帧停滞和弱网复测见[测试计划](TEST_PLAN.md)。

0.1.44 的 MSI、APK 和签名清单位于 `out/release/0.1.44`，Android versionCode 为 46。两端升级并重连。复测无鼠标情形时，分别记录 Windows 是否返回形状句柄、DXGI 是否提供独立指针，以及 WebView2 中的解码像素。 [复测步骤](TEST_PLAN.md#非-nvidia-全高清与无鼠标被控端)

高码率固定「清晰」时，要分别核对手动切到最高档与自动升档。0.1.43 的 1600p 模拟器弱网回归中手动切档持续解码，撤销人工丢包后仍有频繁重传，自动档未在 65 秒内回到最高档。复测时同时记录 NACK 速率、抖动缓冲和实际解码尺寸。 [实测](PERFORMANCE.md)

0.1.43 的 MSI、APK 和签名清单位于 `out/release/0.1.43`，Android versionCode 为 45。被控 Windows 与控制端均升级后重连。弱网排障时记录路径、RTT、丢包、实际编码尺寸，以及是否仍能收到画面确认。独立码率和帧率切换、软件编码与弱网调档复测见[测试计划](TEST_PLAN.md#公网切档与软件编码)。

0.1.42 的 Windows 首页入口在顶栏「控制另一台 Windows」，复用原有的设备 ID、密码和人工批准流程。Android 的「关闭声音／开启声音」在会话侧栏顶部，Windows 控制窗口在「会话设置」中勾选或取消「播放远端声音」。制品目录为 `out/release/0.1.42`，Android versionCode 为 44。

0.1.41 的 MSI、APK 和签名清单位于 `out/release/0.1.41`，Android versionCode 为 43。双端升级并重连后，控制端按接收统计和声音开关选择视频播放延迟。Windows 在实际协商的 RTP 扩展 ID 上附加提示。复测时分别记录 Windows 光标响应和 Android 读回画面的耗时，保持画质设置相同。 [性能数据](PERFORMANCE.md) · [媒体链路](MEDIA_PIPELINE.md)

0.1.40 的制品位于 `out/release/0.1.40`，Android versionCode 为 42。更新 Windows 和控制端后重连。排查光标拖尾时可分别测量 Windows 收到移动和视频反馈到 Android 的时间，两者的起点与统计方法见[性能基线](PERFORMANCE.md)。Android 输入桥同时只提交一个悬停调用，并保留最新待提交坐标。共享接收端负责移动限速，Windows 编码器负责短暂停手时的帧率。

0.1.39 的双端包和签名清单位于 `out/release/0.1.39`。左键修复位于 Windows 主机。排查「能移动、右键正常、蓝牙鼠标左键与触屏轻点同时无效」时，可用 [外接鼠标回归](TEST_PLAN.md#外接鼠标与远端光标) 重放桌面残留按下状态。两种输入均走同一可靠通道，按钮去重由 Go 会话的已注入按键记录负责。

0.1.38 的双端包和签名清单位于 `out/release/0.1.38`，已发布到公网更新渠道。系统声音转播由双端协商。Windows 使用独立静音进程和按端点 ID 启动的 WASAPI 采集进程。静音进程的 stdin 由 Go 会话持有，退出或管道关闭后恢复原状态。Windows 已保存的声音权限在升级时保留，若此前关闭，在首页「设置」选「启用系统声音共享」。Android 和 Windows 控制端各自保存下次控制时的自动播放偏好。复测命令见 [系统声音验收](TEST_PLAN.md#windows-系统声音)。

0.1.37 的双端试用包及签名清单位于 `out/release/0.1.37`，已在现有公网渠道发布。双端通过独立 SDP 属性协商 1600p60。Android 首页画质偏好保存在 `session-view-v1`，在下次连接生成 offer 时生效。对照测试和帧率数据见 [性能基线](PERFORMANCE.md)。

0.1.36 已在公网更新渠道上线。后续每次提升产品版本，在同次交付中完成签发、发布和公网回读校验，步骤见 [已有渠道发布下一版](BUILD_GUIDE.md#已有渠道发布下一版)。本次签名清单、MSI、APK 和校验文件位于 `out/release/0.1.36`。双端更新后重连。Windows 的位置采样与输入坐标换算均在线程级每显示器 DPI 上下文中完成；可用 `TestPhysicalCursorUsesMonitorPixels` 在 150% 缩放的桌面复测鼠标切回触屏的坐标。在交互式 Windows 桌面运行 `scripts/Test-EncodedCursor.py --encoder <编码器> --ffmpeg <FFmpeg>`，可对照新旧编码器的实际像素。在隔离 API 35 模拟器运行 `Test-LanEmulator.py --listen <局域网地址:端口> --desktop --mouse-hover`，追加 `--control` 验证授权控制。

当前版本能通过经 Windows 逐次确认的局域网会话，在 Android 观看真实桌面，并在单独授权后输入键鼠。API 35 的 `RomateLanApi35` 模拟器已覆盖关键路径。

- 最新产品范围见需求文档。局域网通过设备 ID、已保存设备或邀请连接。 [产品需求](REQUIREMENTS.md#已保存设备的连接体验)
- 0.1.27 的左上角状态由 `ControllerActivity.updateVideo` 使用实际视频尺寸、编码确认和选中的 ICE 候选对渲染。`Test-LanEmulator.py` 同时核对可见文本与诊断数据。`desktop-input.js` 管理相对触屏和滚动/缩放。新剪贴板轮次在 `DesktopHost` 明确发送同步偏好，Android 短暂失焦只暂存最新文本。 [验收](TEST_PLAN.md#触控手势) · [协议](PROTOCOL.md#文本剪贴板)
- Windows 主控使用 `ControllerWindow` 和仅供本机继承管道使用的 `romate-lan-host.exe -controller-ui`。控制身份和固定密码授权使用 DPAPI，WebView2 复用 Android 的接收端资源。用 `Test-WindowsController.py` 回归无密码审批、仅观看、密码控制、真实键鼠、断开及保存授权。 [验收](TEST_PLAN.md#windows-控制-windows)
- 0.1.30 的复现用例在触屏抬手后延迟投递旧位置，并在实体鼠标切回触屏时检查起点。`cursor.go` 在已处理输入的快照上附加轮次和序号。`desktop-input.js` 保留待确认的坐标并按双指方向分派画面横移、滚动和缩放。NVENC P4 对 P5 的实测使用编解码回归工具。 [光标协议](PROTOCOL.md#会话光标位置) · [画质实测](PERFORMANCE.md#2026-12-11--p5-预设下的运动文字)
- 0.1.31 的 `desktop-input.js` 为捏合缩放与横移共用 `axisBounds`。计算中包含 `object-fit: contain` 的内缩距和左上角缩放原点。新会话默认收起虚拟键鼠，侧栏开关和编辑框双击仍可用于输入。 [验收](TEST_PLAN.md#触控手势)
- 0.1.32 在 `desktop-input.js` 分别定义拖动和右键的长按门槛。Android 在远程画面 WebView 上关闭系统触觉反馈，模拟器回归从 `vibrator_manager` 核对长按记录。 [验收](TEST_PLAN.md#触控手势)
- 0.1.33 的控制端由 `ReceiverTraffic` 从 WebRTC 取数据，Windows 被控端通过 Go 的 `traffic` 本机事件上报。查历史时 Android 读取 `session-traffic-v1`，Windows 读取配置目录下 `traffic-history.json`。路径身份只在内存中用于采样。 [流量口径](NETWORK_DESIGN.md#会话流量统计)
- 0.1.34 的 `ControllerActivity` 在 `onPause` 释放输入和暂停剪贴板，在 `onStop` 结束不可见会话。两个 Android 会话活动均处理外设配置变化。`cursor_shape_windows.go` 从普通 Windows 桌面提取光标，独立可靠通道按形状变化发给 WebView。 [输入与光标](TEST_PLAN.md#外接鼠标与远端光标) · [画质实测](PERFORMANCE.md#2026-12-11--高清和超清文字)
- 0.1.35 的 `desktop-input.js` 用 Windows 坐标和原生位图绘制单一指针，已处理输入的轮次和序号用来校准下一次触控起点。Windows 0.1.33 及更早版本仅提供坐标，新接收端在该组合下等候原生形状。NVENC 高清和超清保持 H.264 及独立帧率设置。 [光标协议](PROTOCOL.md#会话光标位置) · [画质实测](PERFORMANCE.md#2026-12-11--高清与超清档码率复测)
- 独立的 `romate-release` systemd 服务在 TCP 8444 读取 `/srv/romate-updates`。发布用 `romate-release publish` 验证离线签名和实际包后切换公开清单。0.1.24 起用 `config -spki-cert` 固定更新 TLS 公钥，可使用同一 TLS 私钥续签。正式签名、信令 TLS 迁移与长期系统信任证书仍待设置。 [构建](BUILD_GUIDE.md#签名更新包) · [部署](DEPLOYMENT.md#更新分发服务)
- 0.1.26 在 `receiver.js` 提前完成候选齐备的收集，`cursor.go` 发布共享显示器内的物理光标，`desktop-input.js` 映射到实际画面。外接鼠标自动切换检测位于 Android `ControllerActivity`。质量复验用 `Test-NvencTextQuality.py` 和同样包含字形夹具的调参前基线，其他分辨率与帧率用 `Test-NvencStream.py`。 [复验步骤](TEST_PLAN.md#外接鼠标与远端光标) · [画质实测](PERFORMANCE.md#2026-12-10-桌面小字清晰度)
- 0.1.25 改进原会话换路，在信令提供 TURN 时可在 ICE Restart 中尝试中继，并记录首帧与恢复阶段。测试从直连切到 TURN TCP 后持续解码并保留既有授权。信令续签的未完成改动保留在标题为「romate: 暂存信令证书续签开发」的 Git stash。 [测试](TEST_PLAN.md#turn-中继兜底)
- 0.1.23 的 WPF 更新窗口独立使用浅色背景，避免透明主窗口引起的黑底。`--version-appearance` 自检覆盖实际模态窗口和首页右下角版本号。Android 首页版本取自安装包元数据，放在设备列表滚动区下方。 [验收](TEST_PLAN.md#版本界面)
- Windows 闲时自动安装使用 `pause-for-update` 请求主机停止接收，当前目录请求结束后才会进入 MSI 安装。用 `Test-WindowsIdleUpdate.ps1` 和一致的测试 MSI 产品标识复验。 [验收](TEST_PLAN.md#windows-闲时自动安装)
- 0.1.14 的设备邀请链接采用 `romate://connect/<设备 ID>`，使用当前信令和原有认证流程。在 Android 首页粘贴，或由系统打开并填好设备 ID。Windows 两个新按钮共用私有剪贴板写入路径。 [验收](TEST_PLAN.md#临时密码和邀请链接复制)
- 0.1.13 的 WPF 首页在同一 `CardScroll` 样式下统一三个可滚动区域。滚动条常态指示宽 3 DIP，实际拖动区域宽 12 DIP。自检输出 `home-devices.png` 和 `home-compact.png`。
- 0.1.12 两端保存本机设备别名。Windows 用 DPAPI，Android 用应用私有存储。可用 `Test-SavedDeviceEmulator.py --automatic --rename` 复测。 [设备重命名](TEST_PLAN.md#设备重命名)
- 0.1.12 的 `software_h264.cpp` 使用系统 Media Foundation。在未写出流头之前，实际桌面模式可在 NVENC 启动失败后回退。用 `python scripts/Test-NvencStream.py --software` 核对 SPS、IDR、帧率档位与现有管道；实际桌面可临时设置 `ROMATE_VIDEO_SOFTWARE=1`。 [媒体设计](MEDIA_PIPELINE.md)
- 0.1.11 在 `desktop-input.js` 中区分短触、右键和双指缩放。缩放变换后的绘制矩形用于输入映射；无可见文本框的 WebView 输入接收已提交的原生输入法文字并转给 Windows。 [触控回归](TEST_PLAN.md#触控手势)
- 0.1.10 两端支持本地连接诊断。Android 的 `receiver-stats.js` 处理浏览器计数及路径，`SessionDiagnostics` 渲染并保存最近报告。Windows `HostDiagnostics.cs` 从图形版的有界状态事件生成记录。 [验收](TEST_PLAN.md#连接诊断)

- 0.1.9 已在本机覆盖升级并核对开始菜单入口，Android 内测包与校验文件位于 `out/release/0.1.9`。输入通道用 `focus/<请求号>` 告知 Android Windows 焦点可编辑，`Romate.exe --probe-editable-focus` 提供限时 UI Automation 查询。最终 APK 在模拟器验证原生键盘、文字输入与虚拟右键映射。自动剪贴板复用原授权通道。 [键鼠](TEST_PLAN.md#虚拟键鼠) · [剪贴板](TEST_PLAN.md#文本剪贴板)

- 0.1.4 试用包预置公网信令。Windows 首次打开自动登记，按窗口关闭键收进托盘，从托盘显式退出。服务端的 `ROMATE_AUTO_REGISTER=1` 开启设备号连接。`scripts/Test-SavedDeviceEmulator.py --automatic --relay-udp-port 3478` 使用预置同一信令的 APK 核对密码、申请批准、ID 持久和自动选路。 [部署](DEPLOYMENT.md#账号和设备目录) · [验收](TEST_PLAN.md#已保存设备密码连接)
- 1080p60 使用 `RMA4` 管道和接收端 Level 4.2 能力声明。复现用 `Test-NvencStream.py --full-hd60`、`TestNVENCFullHDWebRTC` 和 `Test-LanEmulator.py --full-hd60`，120 FPS 真机测量待完成。 [性能](PERFORMANCE.md#2026-12-10-高刷新率)
- Windows 桌面自动画质用 `RMA5` 传递静止期间省掉的时间。`nvenc_probe.cpp` 按 DXGI 更新和当前画质决定是否编码，`video_track.go` 保持 RTP 时间戳连续。用 `Test-NvencStream.py --idle` 重放可控的静止、变化和手动档序列。 [画质验收](TEST_PLAN.md#会话内画质)
- 0.1.5 Android 将默认网络变动交给 WebRTC 状态和心跳判断。`Test-ReceiverRecovery.js` 复现健康链路上的地址列表变动，Go 双端测试覆盖无重传心跳失效时的可靠补发和真正断线时的输入释放。用 `Test-LanEmulator.py --loss-seconds 7` 复测原会话恢复。
- 0.1.5 `RMA6` 将码率与帧率独立传给编码器，Android 会话工具栏自由设置。`Test-LanEmulator.py --full-hd60 --session-ui` 使用实际桌面和 API 35 模拟器复测两个设置、控制模式和全屏旋转。固定密码重连用 `Test-SavedDeviceEmulator.py --automatic --remembered` 检查换密码撤销。 [测试计划](TEST_PLAN.md)
- 0.1.6 Android 连接前使用 `ConnectionProgress`，首帧后打开全屏。右侧原生面板放会话操作，左上角保留无背景状态信息。固定密码授权随签名应答提前保存。Windows 首页可切换键鼠权限，保留旧配置中的禁用状态。
- 运行 `Test-NvencStream.py --uhd` 解析实际 4K H.264 SPS 并测量帧率，设置 `ROMATE_TEST_NVENC` 后运行 `TestNVENCUltraHDWebRTC` 验证该媒体路径。使用 `Test-LanEmulator.py --uhd` 测试 Android 接收端是否能按能力协商解码。
- `RMA7` 在同一 NVENC 会话中切换分辨率，保持 RTP 时钟与显示器坐标。`displays.go` 借用原呈现回执和输入同步逻辑。用 `Test-NvencStream.py --resolution` 和 `Test-LanEmulator.py --resolution` 分别验证 GPU 码流及接收端，附加 `--resolution-loss` 复测自动调整。 [测试](TEST_PLAN.md#会话内分辨率切换)

- `apps/windows-host/lan/session.go` 管理媒体和数据通道。`input.go` 校验输入、限制速率、处理指针顺序并跟踪按下状态。`input_windows.go` 使用普通交互桌面的 Win32 SendInput 和可关闭的状态窗口。
- `ControllerActivity`、`SessionAppearance` 与 `desktop-input.js` 提供 Android 连接页、磨砂会话工具、触屏和键盘输入。Android 原生层负责 TLS 固定，网页加载包内资源。
- 使用 `scripts/Test-LanEmulator.py --desktop` 验证仅观看。追加 `--control` 验证鼠标、键盘文本及模拟器应用意外结束。脚本启动专用 Windows 文本框核对输入。
- Windows 重打包或路径改变后若出现网络访问弹窗，核对 Romate 主机路径并允许专用网络，详见 [排障](TROUBLESHOOTING.md)。
- `cmd/romate-signaling` 提供 TLS 会合服务，`internal/rendezvous` 保存 Go 协议实现。Windows `wan.go` 和 Android `WanOffer` 处理跨网邀请。使用 `--signal` 复测本机 HTTPS 连接，使用根目录的 `go test ./...` 检查鉴权、加密和强制 TURN 中继。
- Windows `device.go` 和 Android `DeviceProof` 管理本地持久身份。测试脚本在 `--signal` 模式支持 `--device-dir`、`--pair-device` 和 `--expect-revoked`。完成首次绑定、两端应用重启后重连、Windows 撤销后拒绝的模拟器验证。
- `-accounts-db` 启用账号和设备目录。Windows 用 `-directory` 开启已绑定设备的列表连接，`directory.go` 管理轮询和每次连接的临时密钥。Android `DirectoryInvite` 处理签名与加密种子，`DirectorySessionActivity` 启动原有会话界面。 [构建指南](BUILD_GUIDE.md) · [部署](DEPLOYMENT.md)
- `apps/windows-host/lan/recovery.go` 与 Android `receiver.js` 管理原会话的短时恢复，键鼠重新启用依赖有序通道同步。脚本 `--loss-seconds` 在隔离模拟器验证短断恢复及长断结束。
- `apps/windows-host/lan/restart.go` 和 `server/signaling/restart.go` 负责跨网 ICE Restart 的加密协商及信令租约。`--restart-ports` 在隔离模拟器内两次屏蔽旧端口，验证原只读会话经新端口继续解码。
- `scripts/fixtures/turn-relay` 提供仅向指定测试地址转发的本机 TURN 中继。`--restart-relay tcp` 和 `--restart-relay udp` 验证已批准会话从直连切到中继，并核对连续增加的解码帧与 Android 显示的传输协议。 [实测步骤](BUILD_GUIDE.md#在模拟器验证-turn-兜底)
- `apps/windows-host/audio_capture.cpp` 环回采集默认播放设备并编码 Opus。`apps/windows-host/lan/audio.go` 根据已批准会话上的声音请求启停采集。模拟器脚本核对真实音频、停发回执和进程退出。`--withhold-audio` 验证仅批准画面的情况，`--legacy-audio` 验证新旧端点混用。 [构建和验收](BUILD_GUIDE.md#windows-系统声音)
- `apps/windows-host/desktop` 是 WPF 窗口与托盘入口。`apps/windows-host/lan/desktop.go` 实现 `-desktop-ui` 本地管道，复用原有配对与逐次审批。通过 `Build-WindowsDesktop.ps1 -Smoke` 检查界面并启动实际环回主机，`Test-LanEmulator.py --desktop-events` 走相同后端。 [图形版验收](TEST_PLAN.md#windows-图形被控端)
- `apps/windows-host/lan/clipboard.go` 实现逐次批准的文本剪贴板，用独立可靠通道传输。Android 会话栏与 Windows 分享页提供手动读写入口。`--clipboard` 用合成文本验证双向传输，可与 `--loss-seconds 7` 一起测试恢复；`--withhold-clipboard` 验证未批准的会话。 [测试步骤](TEST_PLAN.md#文本剪贴板)
- `apps/windows-host/lan/files.go`、`file-transfer.js` 和 Android `FileTransfer` 实现逐文件接收、限速、哈希校验及保存。`--files` 和 `--withhold-files` 测试本机专用模拟器。 [测试步骤](TEST_PLAN.md#文件传输)
- `directory.go` 和 `DirectoryInvite` 支持 Windows 显式启用的设备密码连接，`wan.go` 与 ICE 管理连接路径。Windows 用 DPAPI 保护密码验证器和设置。Android `AccountVault` 配合信令 `remembered.go` 用已保存的设备签名自动续期账号。局域网直连和本机 TURN 实测均可用 `Test-SavedDeviceEmulator.py` 复现。 [测试步骤](TEST_PLAN.md#已保存设备密码连接)
- `quality.go` 根据 WebView 反馈自动选择码率和帧率。Go 端从 NVENC 的 `RMA2` 管道读取实际生效的画质。复测时同时更新 Windows 主机和同目录的编码程序，再重装 Android 构建。 [画质验收](TEST_PLAN.md#会话内画质)
- 1080p120 使用 `RMA3` 管道和接收端 SDP Level 5.1 能力声明。若 Android 电量策略或屏幕模式限制刷新率，用状态栏实际解码速度和设备显示信息分别核对。 [高帧率验收](TEST_PLAN.md#最高-120-fps)
- `session.go` 将当前视频轨的 RTCP PLI 转成限频的本地编码命令。使用 `scripts/Test-NvencStream.py` 在 NVIDIA 设备上验证即时 IDR。 [画质验收](TEST_PLAN.md#会话内画质)
- SDK 离线构建缓存工作区调试密钥。重装测试包时使用 `adb install -r`，保留现有测试身份。使用 `Test-SavedDeviceEmulator.py --upgrade-apk` 复测账号及设备绑定能否随 APK 覆盖安装保留。 [Android 构建](BUILD_GUIDE.md#android-验证-apk)
- `Build-TrialPackages.ps1` 汇总 Windows MSI、Android APK 及校验文件。Windows 以每用户 MSI 版本升级，应用数据位于独立目录。公开发布流程仍需配置正式签名。 [试用包](BUILD_GUIDE.md#双端试用包)
- 0.1.2 默认打开简化首页。Windows 登记配置用 DPAPI 保存，九位设备 ID 由信令迁移和保存，临时密码只留在主机进程。使用 `Test-SavedDeviceEmulator.py --simplified --preconfigured --relay-udp-port 3478` 复测试用信令与安卓模拟器。
- 公网信令与 Coturn 4.18.0-r0 以独立 systemd 服务部署，分别使用独立的服务账户和密钥访问权限。试用安装包通过 `Build-TrialPackages.ps1` 的参数嵌入信令地址及公开证书。服务保留 UDP/TCP 客户端 ICE 地址，TLS 中继已用专用信任根实测。 [部署](DEPLOYMENT.md)
- `nvenc_probe.cpp` 枚举活动显示器，`displays.go` 在同一视频轨串行切换编码器，`video_track.go` 跟踪帧的 RTP 时间戳。双端共用的 `receiver.js` 回传呈现确认，再由 `recovery.go` 同步输入。当前环境只有一块实体屏。用 `Test-LanEmulator.py --displays` 和双测试屏夹具复测。 [验收步骤](TEST_PLAN.md#会话内显示器切换)
- 真机测试按用户安排后置，包括两个独立客户端网络、Wi-Fi 和移动数据切换、真机高刷新呈现及硬解。
