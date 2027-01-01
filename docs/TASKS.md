# 任务

状态包括 `TODO`、`IN_PROGRESS`、`IMPLEMENTED`、`VERIFIED`、`BLOCKED` 和 `DEFERRED`。

当前范围以更新后的产品需求为准。 [产品需求](REQUIREMENTS.md)

| 优先级 | 任务 | 状态 | 验收或依赖 |
| --- | --- | --- | --- |
| P0 | 0.1.58 双端发布和跨版本兼容 | VERIFIED | [公网回读与升级](PERFORMANCE.md#2027-01-01--0158-发布记录)。Windows 历史更新器与独立安装身份、Android 模拟器应用内升级及双向混合版本直连通过 |
| P0 | 0.1.58 映射请求丢失、多网卡及 Android 离线启动 | VERIFIED | [双地址、长往返时间与回直连](LINK_TRIALS.md#两个本地地址只有一个能直连)、[恢复网络、取消和超时](LINK_TRIALS.md#android-离线启动后恢复网络)。虚拟网络不代表公网总体成功率 |
| P0 | 0.1.58 同屏切档时保持操作与静止画面响应 | VERIFIED | [按松、持续按键与最终选择](LINK_TRIALS.md#同屏切档时连续操作)、[采集唤醒](LINK_TRIALS.md#静止桌面选档)。换屏、断开和撤权仍需释放输入 |
| P0 | 0.1.58 高频鼠标、停手与视频末包纠错 | VERIFIED | [移动节拍与双向丢失](LINK_TRIALS.md#高频鼠标移动的发送节拍)、[短帧尾对照](LINK_TRIALS.md#短帧尾的单包丢失)。随机丢包的触摸延迟未稳定改善 |
| P1 | 0.1.58 H.264 编码与高刷负载 | VERIFIED | [滚动文字逐帧对照、码率与帧率](LINK_TRIALS.md#h264-滚动文字与切档)。保留驱动不支持时的回退 |
| P1 | 0.1.58 跨运营商与实体 Android 复测 | TODO | 分开统计首连、回直连、切档停顿、实际呈现和输入回报。覆盖第二地址失效的额外等待、带宽骤降及随机丢包 |
| P0 | 0.1.57 更名与旧版兼容 | VERIFIED | [安装身份与升级](adr/0003-signed-release-feed.md#0157-安装身份)。已测试旧版助手、手动安装和双名称下载 |
| P0 | 0.1.57 正式发布和升级验证 | VERIFIED | [公网回读和双端升级](PERFORMANCE.md#2026-12-31--0157-发布记录)。Windows 空闲更新和 Android 模拟器系统确认升级通过，已核对安装身份及跨版本直连 |
| P0 | 0.1.56 手动最高分辨率后持续积压、停帧后恢复 | VERIFIED | [合成限流、短包突发、持续补包与自动恢复](LINK_TRIALS.md#0156-持续吞吐与画面积压)。仍需跨网实机对照，未定位真实丢包跳点 |
| P0 | 显卡冷启动与首次输入安全 | VERIFIED | [合成图形设备准备、慢启动和三轮心跳缺失](LINK_TRIALS.md#启动时单独排查输入暂停)。核对批准、就绪、放行和首帧顺序，真实冷启动耗时仍受硬件与驱动影响 |
| P0 | 无序心跳丢失且回包接近判断边界时误暂停 | VERIFIED | [固定时序先失败后通过，六轮连接与输入恢复](LINK_TRIALS.md#心跳缺失时误暂停)。双路中断仍须释放 |
| P0 | Android 控制 Windows 默认键鼠 | VERIFIED | API 35 首次模式、手动切换、仅观看、旋转和退出，使用模拟输入端 |
| P0 | 本机批准的管理员窗口协助 | IMPLEMENTED | [普通双进程、拒绝、清理和权限界面验证](TEST_PLAN.md#0156-弱网控制默认值与本机授权)。真实 UAC 及管理员焦点窗口操作待现场验证，不改其他程序 |
| P0 | 0.1.56 双端发布和覆盖安装 | VERIFIED | [发布记录](PERFORMANCE.md#2026-12-31--0156-发布记录)。清单、MSI、APK 公网回读通过。本机 Windows 恢复在线，Android 隔离副本覆盖安装及回拉摘要一致 |
| P1 | 0.1.55 Android 应用内升级至 0.1.56 后冷启动 | DEFERRED | 此次未等到更新提示，未进入下载。已在 [0.1.56 升至 0.1.57](PERFORMANCE.md#2026-12-31--0157-发布记录) 时验证应用内升级和冷启动 |
| P0 | 0.1.55 初次本地视频参数失败 | VERIFIED | 在模拟器注入拒绝后按 H.264、系统默认顺序回退。同一实机已确认出画，未知实际协商路径和被拒参数 |
| P0 | 0.1.55 首次打洞、恢复直连及中继归因 | VERIFIED | [虚拟 NAT、真实 WebView2、受控 TURN 和手动锁定](LINK_TRIALS.md#0155-视频兼容与选路复测)，跨运营商仍以两端实测为准 |
| P0 | 0.1.55 自动与高画质弱网积压、保护缩放与回执 | VERIFIED | [相同文字负载下的双端记录](LINK_TRIALS.md#0155-视频兼容与选路复测)。已核对按松、计时覆盖率、带宽恢复与持续解码，强丢包仍有冻结 |
| P0 | 0.1.55 双端发布和升级 | VERIFIED | [公网回读、旧版兼容、Windows 覆盖安装和 Android 模拟器升级](PERFORMANCE.md#2026-12-30--0155-发布核验) |
| P0 | 0.1.54 已授权会话操作后断开、轻点延迟及换路 | VERIFIED | 旧版可复现的合法输入积压、输入与画面状态隔离、同屏缩放、断网恢复、同次授权切路和旧端兼容，见[连接回归](LINK_TRIALS.md) |
| P0 | 0.1.54 弱网码控、画面和交互 | VERIFIED | 真实 WebRTC、模拟网络、NVENC、Windows WebView2 与 Android 模拟器，见[性能和边界](LINK_TRIALS.md)。延迟尖峰仍需跟踪 |
| P0 | 0.1.54 发布并核验本机升级 | VERIFIED | [公网回读、旧版更新兼容、本机 Windows 上线、API 35 模拟器应用内覆盖升级与冷启动](PERFORMANCE.md#2026-12-30--0154-发布核验) |
| P1 | 双端设备页、控制中心、批量文件、屏幕墙、手机共享和代理 | IMPLEMENTED | [功能覆盖与验证边界](FEATURES.md)，真实手机硬件编码、隐私屏和实际唤醒由获准设备复测 |
| P1 | Android 真机蜂窝网络与 Wi-Fi 切换 | TODO | 固定测试设备、画面和操作序列，测量真机换网期间的首帧、按键释放和恢复时间。模拟器结果单独记录 |
| P2 | 虚拟屏、虚拟声卡、硬件编码和平台支持 | TODO | 参见[功能与限制](FEATURES.md)。需验证硬件支持、驱动签名、安装与卸载 |
| P0 | 0.1.53 直连延迟与自动画质 | VERIFIED | [弱网直连实测](PERFORMANCE.md#0153-弱网直连实测)、[回归步骤](TEST_PLAN.md#0153-弱网直连) |
| P0 | 0.1.53 双端签发、回读和覆盖安装 | VERIFIED | [签名和摘要、旧版更新兼容、本机空闲升级、Android 模拟器覆盖安装及诊断](PERFORMANCE.md#2026-12-24--0153-发布核验) |
| P0 | 0.1.52 Windows 连接申请与双端发布 | VERIFIED | [窗口操作与滚动](PERFORMANCE.md#0152-连接请求窗口)、[公网验签及覆盖安装](PERFORMANCE.md#2026-12-24--0152-发布核验) |
| P0 | 0.1.51 双端发布与升级 | VERIFIED | [公网验签、空闲自动更新、Android 系统升级、跨版本和公网信令](PERFORMANCE.md#2026-12-24--0151-发布核验) |
| P0 | 0.1.51 双端打洞、弱网、Android 三种模式、最高档及 Windows 点击 | VERIFIED | 双 NAT、受控丢包、混合 DPI、普通窗口关闭及 NVENC 码流实测见[性能记录](PERFORMANCE.md#0151-直连与交互实测) |
| P0 | 已授权会话的隐私屏 | VERIFIED | [双屏遮挡与采集排除、双端开关、恢复状态及本机退出](PERFORMANCE.md#会话隐私屏) |
| P1 | 异地设备与高刷真机复测 | TODO | 记录跨运营商直连与中继样本、真机高刷解码和长时温度。对出现点击问题的覆盖层做权限、层级和输入焦点对照 |
| P0 | 0.1.50 试用服务器迁移及双渠道发布 | VERIFIED | 旧机和新机数据库比对、双站公网验签、旧版双端升级、直连与强制中继测试通过。[结果](PERFORMANCE.md#2026-12-23--试用服务器迁移) |
| P1 | 迁移后的试用用户覆盖升级与出口带宽 | TODO | 收集未及时更新的用户反馈。用实体设备测量共享出口受限时的高动态画面及并发下载。跟踪证书有效期 |
| P0 | 0.1.49 双端公网试用版和旧版升级 | VERIFIED | 公网回读三件文件并验签，确认版本、长度、SHA-256 和旧版兼容身份。Windows 0.1.48 空闲升级后自动恢复在线，隔离 Android 模拟器经系统确认升级、重启并回读 APK。[发布核验](PERFORMANCE.md#2026-12-18--0149-发布核验) |
| P0 | Windows、Android 同会话换路与可靠暂停 | VERIFIED | 隔离信令下验证直连、手动阻断后的 TURN UDP/TCP、控制授权与断开。跨运营商线路待单独复测 |
| P0 | 首帧时延、高频滚动、持续解码和硬编中断 | IMPLEMENTED | 同机双端与模拟故障测试已完成，留意长时间过载和真机解码差异，见[性能记录](PERFORMANCE.md#2026-12-17--双端首帧持续播放及恢复) |
| P0 | 无独显、基本显示驱动与硬件编码交叉验证 | IMPLEMENTED | 已测 NVENC、系统软件、纯 CPU、两级硬编失败恢复。实体 Intel、AMD 和无可用 GPU 机器仍需按[测试计划](TEST_PLAN.md#双端直连换路和纯-cpu-兼容性)复测 |
| P0 | 跨硬件高帧率、弱网恢复和协商重试 | IMPLEMENTED | NVENC、系统软件编码、Windows 控制端和 Android 模拟器已测。清晰档持续解码、Intel/AMD 实机、移动网络与端到端延迟待验收，见[测试步骤](TEST_PLAN.md#跨设备编码和弱网恢复) |
| P0 | 跨网手动切画质和停帧救援 | IMPLEMENTED | 回放手动锁档、短时断流和稳定高 RTT；跨地区的实际双向线路仍待复测 |
| P1 | Windows CI 安装依赖与共享 CPU 编码回归 | VERIFIED | 本机完成隔离 MSI 测试和两种软件编码检查，复测命令见[测试计划](TEST_PLAN.md#windows-ci-回归) |
| P0 | 极低带宽直连起播和持续解码 | VERIFIED | 每秒 65 个主机 UDP 包、突发 16 个，六轮解码从第 29 帧增加到第 1074 帧。首次升档过载时回落并延后探测，详见[复测数据](PERFORMANCE.md#2026-12-18--极窄带和换路复测) |
| P0 | 4K120、弱网起播与首帧停滞恢复 | IMPLEMENTED | Windows 双端与软件编码对照、Android 注入丢包和限速已验证。Intel/AMD 实体硬件和跨运营商链路待测 |
| P0 | 非 NVIDIA 主机的 Full HD 60 FPS、无鼠标主机光标 | IMPLEMENTED | 软件编码、模拟缺失鼠标设备和 Windows 控制窗口验证，Intel/AMD 实体无鼠标主机仍待实测 |
| P0 | 公网切档时处理控制通道积压与持续重传 | VERIFIED | 确认按呈现时间戳恢复输入、码率和帧率切换首帧、重传统计回放；见[弱网回归](TEST_PLAN.md#公网切档与软件编码) |
| P1 | 首页 Windows 远控入口与会话侧栏声音开关 | VERIFIED | 首页点击打开连接窗口；Windows 与 Android 会话验证关闭播放，Android 验证重新开启和未授权禁用 |
| P1 | 降低 Windows 原生光标的视频回传延迟并保留编码清晰度 | VERIFIED | 2560×1600 直连复测；双端包、RTP 负载、1080p 和 4K 运动文字对照，见[性能基线](PERFORMANCE.md) |
| P0 | 减少连续移动与停手时的光标反馈延迟 | VERIFIED | API 35 局域网模拟器与 Windows 原生光标对照，见[性能基线](PERFORMANCE.md)；实体平板待测 |
| P0 | 源码分发与使用说明 | VERIFIED | 已核对本地模块导入、文档链接和源码归档内容。Windows 主机、Linux 服务和四种 ABI 的 Android 共享模块构建通过 |
| P0 | Windows DXGI 桌面帧采集 | VERIFIED | Windows 11 交互桌面实际采集 |
| P0 | Windows 软件 H.264 编解码 | VERIFIED | 实测 90 帧，校验尺寸、时间戳和错误路径 |
| P0 | Windows GPU H.264 编码 | VERIFIED | NVIDIA NVENC 实测 D3D11 图案和 DXGI 桌面帧 |
| P0 | Windows 实时 H.264 软件回退 | IMPLEMENTED | 模拟 NVENC 初始化失败后，实际 Windows 桌面经 WebRTC 到 API 35 模拟器解码 1152×720，完成调档和断开。Intel 与 AMD 实体设备待兼容性验收 |
| P0 | Android 验证 APK | VERIFIED | 离线构建、签名、manifest 检查及模拟器安装与启动 |
| P1 | Android 验证包覆盖更新 | VERIFIED | 并发构建签名一致，API 35 模拟器覆盖安装后保留账号及 Windows 绑定 |
| P1 | Windows 当前用户 MSI | VERIFIED | 隔离安装、升级、拒绝降级、开始菜单、配置保留、已安装主机启动和卸载 |
| P0 | Android 模拟器本地 MediaCodec 解码 | VERIFIED | API 35 的 `c2.goldfish.h264.decoder` 向 Surface 提交 90 帧 |
| P0 | Android 真机 H.264 硬件解码 | DEFERRED | 已完成模拟器验证，仍需真机测试 |
| P0 | 已保存设备输入密码并自动连接 | VERIFIED | Windows 与 Android API 35 隔离模拟器通过新入口验证直连、TURN UDP、错误密码拒绝和关闭密码授权 |
| P1 | 设备列表重命名 | VERIFIED | WPF 验证刷新、重启及恢复，API 35 模拟器验证改名后重启、连接原设备并恢复默认 |
| P1 | 临时密码和设备邀请链接复制 | VERIFIED | WPF 实测两种数据写入剪贴板与密码轮换，API 35 模拟器验证调用、粘贴和密码连接 |
| P1 | 首页版本号与 Windows 更新窗口 | VERIFIED | WPF 复现透明主窗口引起的黑底并通过渲染回归，两端检查实际安装版本在首页右下角 |
| P1 | 左上角显示画质与实际连接方式 | VERIFIED | API 35 模拟器检查可见分辨率、画质档和 WebRTC 路径 |
| P1 | Windows 控制 Windows | VERIFIED | 隔离信令和两个 Windows 端点验证实际出画、单独授权、窗口内键鼠、保存密码授权和可见断开 |
| P1 | 触屏光标、滚动、缩放和横移 | VERIFIED | 回归覆盖晚到坐标、鼠标切换、抬手落点和缩放前后的两指横向平移 |
| P1 | 会话纯文本自动同步 | VERIFIED | WPF 和 API 35 模拟器核对默认开启、双向写入、同轮次去重和关闭行为 |
| P1 | 减少画面变化时的瞬时模糊 | VERIFIED | 相同码率对照动态合成字形与常用 NVENC 档位，模拟 8% UDP 丢包的降档和恢复通过 |
| P0 | 简化首页与数字设备 ID | VERIFIED | WPF 使用公网信令两次自动上线，模拟器验证数字 ID、首次绑定、临时密码轮换及错误密码拒绝 |
| P0 | 浏览器内 WebRTC 媒体与数据通道 | VERIFIED | Edge H.264 与 VP8 回环 |
| P0 | Windows 到 Android 局域网桌面观看 | VERIFIED | DXGI、NVENC、Pion 与 API 35 模拟器，实际 H.264 解码 |
| P0 | 局域网一次性邀请和主机确认 | VERIFIED | 拒绝错误证书，核对码一致，实时会话可由 Android 退出 |
| P0 | 局域网键鼠与断线释放 | VERIFIED | 模拟器发送实际点击和文字，强制终止后 Windows 释放鼠标。Go 测试覆盖键盘释放及仅观看拒绝输入 |
| P1 | 两端本地连接诊断 | VERIFIED | Windows WPF 核对实际弹窗与脱敏存取。API 35 模拟器核对实际码流与断网恢复、保留最近报告、复制和清除 |
| P1 | 基础 CI | VERIFIED | Windows 与 Android 作业均有通过记录 |
| P1 | HTTPS 信令与加密 SDP 邀请 | VERIFIED | 本机信令与 Android API 35 模拟器完成授权、视频解码和主动断开 |
| P1 | 公网信令与短期 TURN 凭证 | VERIFIED | 独立 HTTPS 204，公网 Coturn UDP、TCP、TLS 中继通过 H.264 RTP 及数据测试，模拟器验证实际 TURN UDP 画面 |
| P1 | Android 显示直连 UDP、中继 UDP/TCP 与 RTT | VERIFIED | 模拟器在实际视频会话中显示路径、协议和 RTT，TLS 显示随生产端点验收 |
| P1 | 跨网持久设备身份与本地绑定 | VERIFIED | 模拟器首次绑定、两端重启后的重新认证、Windows 撤销后的拒绝均通过 |
| P1 | 账号注册登录与在线设备 | VERIFIED | Android 模拟器看到实际 Windows 上线和退出，Go 覆盖账号隔离和租约过期 |
| P1 | 从已绑定设备目录发起连接 | VERIFIED | 模拟器经 Windows 批准播放桌面，原进程接收并拒绝下一次请求 |
| P1 | 原路径短时恢复与输入保护 | VERIFIED | 模拟器 7 秒丢包后恢复，26 秒丢包时结束，两端 Pion 验证输入释放和重新同步 |
| P1 | ICE Restart 更换已批准会话的直连路径 | VERIFIED | 本机 HTTPS 信令和 Android API 35 隔离模拟器连续两次更换 UDP 端口，保留仅观看授权 |
| P1 | 反复断流后的中继换路与诊断 | IMPLEMENTED | API 35 模拟器屏蔽直连 UDP 后恢复为 TURN TCP，持续解码并保留观看授权。实体手机在无线网络中断时的恢复待复测 |
| P1 | 从直连切换到 TURN UDP 或 TCP | VERIFIED | 隔离模拟器分别屏蔽直连 UDP，原已批准会话经本机测试中继持续解码 |
| P1 | 独立公网端点和真实网络切换 | TODO | 分开记录 NAT、直连、TURN UDP、TURN TCP/TLS 和 Wi-Fi/移动数据交接 |
| P1 | 受控时默认将系统声音转到控制端 | VERIFIED | Android 和 Windows 控制端的播放偏好、实际静音端点的 Opus 解码、停止及主机异常退出后的静音恢复通过回归 |
| P1 | Windows 系统音频与 Android 播放 | VERIFIED | 模拟器使用实际 WASAPI → Opus 链路验证独立审批、播放、静音和只批准画面的回归 |
| P1 | 按需启动和停止系统音频发送 | VERIFIED | 隔离模拟器核实默认停发、两次开关、真实 Opus 解码及静音后回收进程 |
| P1 | Windows 图形窗口与本机审批 | VERIFIED | WPF 自检覆盖界面状态及真实环回启动和停止。Android 模拟器验证图形后端的同码批准、拒绝及断开 |
| P1 | Windows 视觉及托盘兼容 | IMPLEMENTED | 浅色主界面及审批页已渲染检查。系统 Acrylic 视觉、托盘操作及 Windows 10 DPI 待实际桌面复验 |
| P1 | 逐次授权的双向文本剪贴板 | VERIFIED | WPF 实测系统剪贴板自动收发及抑制回传，API 35 模拟器实测自动发送和写入 Android 剪贴板 |
| P1 | 双向文件传输 | DEFERRED | 产品验收待完成，已有逐文件授权、进度和取消的实验实现 |
| P1 | 会话内码率和帧率调节 | VERIFIED | Windows NVENC 与 API 35 模拟器实测三档切换及 22% 随机丢包下自动降档和回升 |
| P1 | 会话内动态分辨率 | VERIFIED | Windows NVENC 与 API 35 模拟器实测 1080p、1440p、4K 切换，实际桌面在模拟丢包下自动降档和恢复，双端 Pion 验证输入释放及呈现回执 |
| P1 | 会话内选择显示器 | IMPLEMENTED | 单块实体屏枚举与采集，以及 Windows + API 35 模拟器对同分辨率双测试屏的切换及切回通过。实体副屏、竖屏和跨 GPU 待验收 |
| P1 | 接收端关键帧请求 | VERIFIED | 双端 Pion 实发 RTCP PLI，NVENC 管道实测按请求生成 IDR，模拟器通过短断恢复回归 |
| P1 | 最高 1080p、120 FPS | IMPLEMENTED | NVIDIA 1080p 编码及 Windows 桌面 WebRTC 环回达标，60 Hz 模拟器通过常规档回归，120 Hz 安卓真机待验收 |
| P1 | 4K 30 FPS 画面 | IMPLEMENTED | Windows NVENC 输出 3840×2160，Pion 双端收到 29.9 FPS，Android API 35 模拟器直连解码 3840×2160。实体 4K 桌面和 Android 真机解码待验收 |
| P1 | 原生 1600p60 与高刷平板分辨率偏好 | VERIFIED | 同码率桌面小字对照、API 35 模拟器直连 60/30 FPS、旧 1440p 能力边界 |
| P1 | 1440p60 与 4K60 | IMPLEMENTED | 两种尺寸的 NVENC 和双端 WebRTC 均接近 60 FPS。实际 2560×1600 桌面在 API 35 模拟器以 2304×1440 解码 59.9 FPS。4K60 安卓真机待验收 |
| P1 | 虚拟键鼠及编辑框双击 | VERIFIED | Node 和 API 35 模拟器核对新会话默认收起虚拟键鼠和输入法。真实 Windows 测试窗口验证双击唤起键盘、文字输入及手动开启后的虚拟右键映射 |
| P1 | Android 右键手势与画面缩放 | VERIFIED | Node 验证留黑画面和输入保护。API 35 模拟器实测两倍放大后横移到画面两侧、缩放后的 Windows 坐标及两种模式的长按 |
| P1 | Android 长按拖动时间与触觉反馈 | VERIFIED | 299/300 毫秒边界用例通过，API 35 模拟器用 Android 触摸事件拖动 Windows 测试窗口，并核对长按右键未触发系统振动 |
| P1 | 会话流量及本机历史 | VERIFIED | Node 和 Go 核对候选路径记账。Android 与 Windows 被控端从直连切到 TURN TCP 后继续累计。Android 重启后记录保留，Windows 控制端回归核对直连及历史 |
| P1 | Windows 残留左键状态下恢复远程点击 | VERIFIED | 真实 Windows 窗口核对蓝牙鼠标和触屏轻点。覆盖正常点击、已有左键按下与控制端退出时的释放 |
| P1 | 外接鼠标与远端光标 | VERIFIED | API 35 模拟器以鼠标来源事件切换键鼠模式，Go 与 Node 自检核对多屏坐标、仅观看显示及乱序处理 |
| P1 | 外接键鼠接入与临时活动窗口 | VERIFIED | API 35 模拟器注册蓝牙总线输入设备，旧版遇配对式弹窗退出会话，新版关闭弹窗后继续解码和操作 Windows |
| P1 | 光标随桌面视频传输及平板鼠标悬停 | VERIFIED | NVENC 与软件编码像素、API 35 截图、蓝牙总线鼠标悬停、仅观看和 150% 缩放下的触屏接续通过；实体平板待验收 |
| P1 | Windows 原生光标形状与位置 | VERIFIED | Win32 实际读取箭头和文本指针的像素及热点。Node 核对原生形状、反色掩码、触屏和实体鼠标共用的 Windows 实际位置，以及缺少形状时隐藏 |
| P1 | 高清和超清运动文字 | VERIFIED | NVENC 对照 1080p 高清、超清及 4K 高清的动态字形，另验证 1080p120、1440p60 和 4K60 实际编码节拍 |
| P1 | 桌面小字画质与候选收集 | VERIFIED | 1080p30 和 4K30 合成字形编码对照，Node 核对保留直连和所需 TURN 候选并提前结束收集 |
| P1 | Windows 本机卡片滚动及键鼠默认值 | VERIFIED | WPF 紧凑布局验证细滚动条、可拖动区域和滚轮露出键鼠按钮，验证新配置、缺少键鼠字段的旧配置及显式关闭 |
| P1 | 客户端版本检查与签名更新 | VERIFIED | Windows 旧版本号自检验证公网 0.1.48 清单和 MSI。API 35 模拟器从 0.1.47 覆盖升级至 0.1.48，重新启动后版本与公网一致。[复现](TEST_PLAN.md#签名更新验收) |
| P1 | HTTPS 更新分发服务 | VERIFIED | 公网 systemd 服务和签名发布通过验证，清单切换、版本回退拒绝及静态文件范围均有检查 |
| P1 | Windows 闲时自动安装 | VERIFIED | 独立产品与真实 MSI 两次验收。待批准请求结束后自动升级并恢复在线，从暂停接收升级后保持离线 |
| P1 | 公网试用更新渠道 | VERIFIED | 已发布 0.1.42，并已从公网回读核对签名及双端安装包。0.1.14 及更早版本可通过原位覆盖加入更新渠道 |
| P1 | 正式签名与长期更新证书 | TODO | 配置 Windows Authenticode、Android 正式签名和可自动续期的受信任 TLS 证书 |
| P1 | 试用更新证书续签兼容 | VERIFIED | 两端使用同一个安装包通过原证书与同公钥新证书，并拒绝不同公钥、错误主机名与过期证书 |
| P1 | DXGI 暂时不可用后的捕获恢复 | IMPLEMENTED | Go 测试验证原显示器重开和拒绝变更后的输入坐标，真实锁屏和显示设备变更场景待验收 |
| P1 | 1080p60 和画质自动调节 | VERIFIED | Windows 桌面环回实收 60.0 FPS，API 35 模拟器在 1728×1080 下解码 54.3 FPS，原会话切回 30 FPS 档通过 |
| P1 | 静止桌面降帧 | VERIFIED | NVENC 验证静止、变化与手动档节拍，Go 用例验证额外的静止时间计入 RTP 时钟 |
| P1 | 健康链路避免因地址刷新误判 | VERIFIED | WebView 脚本复现误判并通过回归，双端 Pion 检查可靠补发，API 35 模拟器验证真断网后恢复 |
| P1 | 独立调节画质与帧率 | VERIFIED | API 35 模拟器在同一 1728×1080 会话切换两个帧率，画质档独立保留 |
| P1 | 固定密码续用和换密码撤销 | VERIFIED | 公网信令及 API 35 模拟器完成双端重启免输、换密码后重新输入和再次免输，Go 验证设备身份隔离 |
| P1 | Android 输入模式和全屏 | VERIFIED | 在原已授权会话切换触屏和键鼠，验证全屏、实际旋转及退出全屏后继续解码 |
| P1 | 首次启动自动登记和按 ID 连接 | VERIFIED | 公网 Windows 图形版和 API 35 模拟器验证稳定 ID、临时密码、无密码申请、直连和 TURN UDP |
| P1 | 关窗后托盘驻留 | VERIFIED | WPF 自检核对关闭隐藏、在线状态保持、还原窗口和主动退出 |
| P1 | 弱网、产品功能与发布 | TODO | 见 [路线](ROADMAP.md) |
