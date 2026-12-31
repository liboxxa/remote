# 构建与验证

## 导出源码

从已检查的提交导出文件树，压缩包中不会写入提交号或提交历史。归档遵循 `.gitattributes`，跳过本地协作指令。未提交的修改、构建目录和本机配置不会随归档带出。导出前仍需确认已跟踪的文件中没有个人信息和凭证。

```powershell
New-Item -ItemType Directory -Path out/source -Force | Out-Null
$previousTZ = $env:TZ
try {
    $env:TZ = 'UTC0'
    git archive --format=zip --prefix=remote/ --mtime=2000-01-01T00:00:00Z -9 -o out/source/Remote-source.zip 'HEAD^{tree}'
    if ($LASTEXITCODE -ne 0) { throw '源码归档失败' }
} finally {
    $env:TZ = $previousTZ
}
Get-FileHash -LiteralPath out/source/Remote-source.zip -Algorithm SHA256
```

需要独立历史时，在空目录解压后新建仓库。直接更改原仓库的可见性会同时公开旧提交和作者信息。分发前请核对[项目许可](../LICENSE)与[第三方组件许可](DEPENDENCIES.md)。

## Windows x64

需要 Visual Studio 2022 C++ 工具链、Windows SDK、CMake 3.23+ 和 PowerShell 7。下列命令从仓库根目录执行。

```powershell
cmake -S apps/windows-host -B out/windows -G 'Visual Studio 17 2022' -A x64
cmake --build out/windows --config Release
./scripts/Test-WindowsProbe.ps1
./out/windows/Release/remote-probe.exe encoders
./out/windows/Release/remote-probe.exe capture
```

测试脚本生成 320×180、30 FPS、90 帧的 H.264 测试片段，校验实际解码帧数、尺寸、时间戳、拒绝覆盖和缺失文件错误，并在最后输出 MP4 路径。 `capture` 需要正常的交互桌面。运行时可让桌面播放动画以产生新画面。探针只输出元数据。`encoders` 列出 Media Foundation 硬件 H.264 候选。允许选择硬件的 `fixture <new.mp4> --allow-hardware` 可能回退，输出中的 `hardware_allowed` 只表示策略。

### NVIDIA 硬件编码探针

本机需有受支持的 64 位 NVIDIA GPU 和驱动。脚本取回固定版本且校验 SHA-256 的 NVENC 头文件。

```powershell
$headers = ./scripts/Get-NvencProbeHeader.ps1
cmake -S apps/windows-host -B out/windows "-DREMOTE_NVENC_INCLUDE_DIR:PATH=$headers"
cmake --build out/windows --config Release
./out/windows/Release/remote-nvenc-probe.exe
./out/windows/Release/remote-nvenc-probe.exe --desktop
```

默认使用 90 张 D3D11 测试纹理。`--desktop` 在 Windows 交互桌面采样最多五秒或 90 帧，直接将显卡上的 DXGI 帧送入 NVENC。该模式要求 NVIDIA 适配器驱动主显示器。程序验证非空编码输出和 IDR，并输出计数及耗时。画面与码流不写盘或发送到网络。

## Windows 图形被控端

构建 `remote-nvenc-probe.exe` 后，从仓库根目录执行下列命令。`Remote.exe` 需要 Windows 自带的 .NET Framework，并从同一个目录启动主机和采集程序。系统音频需要同目录的 `remote-audio-capture.exe`。

```powershell
go build -trimpath -o out/windows/Release/remote-lan-host.exe ./apps/windows-host/lan
./scripts/Build-WindowsDesktop.ps1
./out/windows/Release/Remote.exe
```

预置了支持自动登记的试用信令时，Remote 首次联网即登记本机，以后用同一设备 ID 自动上线。首页有设备 ID、临时密码、固定密码设置和设备列表。收到无密码请求时，核对两端显示的代码，选择本次权限，再点击「允许连接」。关闭窗口会收进托盘。双击托盘图标可重新打开，从托盘菜单选择「退出 Remote」会结束程序和会话。设置和托盘菜单均可暂停接收连接。

通过设置中的「高级设置」可配置自建 HTTPS 地址、实验室证书、自定义身份目录和旧版一次性邀请。也可继续从已注入 `REMOTE_ENROLLMENT_TOKEN` 或 `REMOTE_DEVICE_TOKEN` 的终端打开图形版。成功上线后，Windows 按当前用户加密保存连接配置。 [首次设置](#已保存设备密码连接) · [图形版验收](TEST_PLAN.md#windows-图形被控端)

## 双端试用包

先完成 Windows Release 构建并安装安卓 SDK、JDK 17 和 .NET 运行时。在仓库根目录构建同版本的 Windows MSI、Android APK 和 SHA-256 校验文件。

```powershell
./scripts/Build-TrialPackages.ps1 -Version 0.1.6 -AndroidVersionCode 8
```

制品在 `out/release/0.1.6`。可添加 `-SignalOrigin` 和 `-SignalCertificate` 预置试用 HTTPS 地址与公开证书。Windows 安装完成页提供创建桌面快捷方式、登录 Windows 时启动 Remote 和立即运行三个选项。登录时启动默认关闭。开始菜单也会建立 Remote 入口，应用文件安装在当前用户的 `%LOCALAPPDATA%\Programs\Remote`。安装更高版本的 MSI 可原位升级。可从系统的「已安装的应用」卸载，应用配置和已绑定设备保存在独立的数据目录。Windows 防火墙按系统规则处理新程序的网络访问。

Android 可直接安装 APK，也可用 `adb install -r` 覆盖同一签名的内测包。后续提高 `AndroidVersionCode` 并沿用工作区调试签名。Windows MSI 可用 `Get-FileHash -Algorithm SHA256` 与 `SHA256SUMS.txt` 核对。内测 MSI 采用文件校验，APK 使用工作区调试证书。

### 签名更新包

先编译发布工具并生成一次签名密钥。把私钥放在仅发布者可访问的位置，并单独备份。构建两端只需包含公开密钥、HTTPS 地址和可选证书指纹的配置文件。

```powershell
go build -o out/remote-release.exe ./cmd/remote-release
out/remote-release.exe init -key 'C:/private/remote-release.pem'
out/remote-release.exe config -key 'C:/private/remote-release.pem' -base 'https://updates.example.com/releases/' |
    Set-Content -Encoding utf8 out/update-config.json
./scripts/Build-TrialPackages.ps1 -Version '0.2.0' -AndroidVersionCode 20 -UpdateConfig out/update-config.json
out/remote-release.exe sign -key 'C:/private/remote-release.pem' -packages out/release/0.2.0 -version 0.2.0 -android-code 20 -notes out/release-notes.txt
```

发布工具按两个安装包的实际长度和 SHA-256 生成 `latest.rmu`。发布前核对 Android 签名和 `versionCode`、Windows 的产品及版本。正式分发需另配置 Windows Authenticode 和 Android 正式应用签名。启用更新的 Android 直发包声明系统安装权限，安装时仍由系统要求用户确认。没有更新渠道的构建可查看当前版本。 [部署](DEPLOYMENT.md#更新分发服务)

用 MSI 安装且配置更新渠道的 Windows，可在「设置 → 版本与更新」手动下载，或主动开启「空闲时自动安装更新」。自动安装前保留当前待确认请求和远程连接。安装后 Remote 自动启动，并沿用此前接收或暂停接收连接的状态。

曾收到 0.1.14 或更早试用包的用户，覆盖安装 0.1.22 或更新版本后即可接入公网更新渠道。Android 试用包沿用同一签名和应用 ID，覆盖安装会保留已有应用数据。 [试用渠道状态](PROGRESS.md)

#### 已有渠道发布下一版

1. 在原发布机上确定新的三段版本号和更高的 `AndroidVersionCode`。例如从 0.1.24、26 升到 0.1.25、27。沿用现有 MSI 产品族、Android 应用签名和发布清单签名私钥。
2. 0.1.54 起正式渠道需使用 `-IncludeScreenSharing`，核对四种 ABI 的动态库及许可文件。运行 `Build-TrialPackages.ps1`，传入新的 `-Version`、`-AndroidVersionCode` 和当前渠道配置。涉及服务迁移时，按[迁移后构建参数](#迁移后构建参数)提供上一个信令地址和公开证书。
3. `Build-TrialPackages.ps1` 在生成发版目录前运行 `Test-AndroidPayload.ps1`。0.1.54 起，Windows 构建时还会核对程序文件属性中的产品版本与应用内三段版本号一致，文件版本增加末尾 `.0`，托管程序集标识不变。需通过正式 APK 的七个共享资源、单一 DEX、无测试钩子、非调试清单、共享组件与四 ABI 许可检查。用独立的反馈测试 APK 执行同一检查时应拒绝。准备 UTF-8 更新说明，用 `remote-release sign` 生成同目录的 `latest.rmu`。两端安装包和签名清单这三个文件一起上传到服务器暂存目录。发布清单私钥与 Android 应用签名私钥保留在发布机。
4. 在服务器运行 `remote-release publish`。发布工具验证签名、摘要和版本递增，先写入两个安装包，再切换公开清单。常规发版无需重启信令、中继或更新服务。0.1.57 首次切换文件名时，先部署支持[双名称下载](DEPLOYMENT.md#更新分发服务)的分发服务，确认旧包可从两个地址直接下载。
   每次提升产品版本后，从客户端配置的公网 HTTPS 地址重新下载 `latest.rmu` 和其中对应的两个版本化安装包。使用现有渠道公钥校验清单，核对版本、Android versionCode、双端包长度及 SHA-256，并确认公网文件与本次签发的制品一致。仍有旧客户端时，另从旧名称地址回读两个包，逐字节比较。
5. 用有安装旧版的 Windows 与隔离 Android 模拟器在公网检查版本，至少走一次覆盖安装和重启后版本核对。 [发布命令](DEPLOYMENT.md#更新分发服务) · [验收](TEST_PLAN.md#签名更新验收)

#### 免安装运行包

另需 Windows 免安装分发时，从已验证的同版正式 MSI 在隔离目录提取九个文件，恢复安装时文件名并逐项核对摘要。将该目录作为 `$verifiedPayload` 传入 `./scripts/Build-WindowsPortable.ps1 -BinaryDirectory $verifiedPayload -Version $version`。保留现有 `latest.rmu`、MSI 和 APK 的发布流程。ZIP 仅供本机分发，签名清单不含此 ZIP。压缩包中的校验表可检查解压错误，来源验证仍须核对可信的外部摘要或签名清单覆盖的 MSI。

核对压缩包内只有九个运行文件和两份说明与校验文件，重新解压比较全部 SHA-256，并检查版本、两份许可和 WebView2 依赖。不可从运行中的用户目录整体打包。安装版和免安装版共用当前用户的配置、设备身份及单实例锁。免安装版没有闲时自动安装入口，点击应用内下载并安装会使用 MSI。需要彻底结束运行，请从托盘选择退出。

#### 迁移后构建参数

把当前和上一渠道的公开地址、证书以及更新配置放在仓库外的独立目录中。以下示例在 Windows 主机和采集程序构建完成后运行。将 `$payload` 指向构建产物目录，填写新版本号和 Android 版本码。签名私钥留在发布机，上传前核对服务器身份。

```powershell
$channel = Read-Host '渠道配置目录的完整路径'
$settings = @{
    IncludeScreenSharing = $true
    SignalOrigin = (Get-Content -LiteralPath "$channel/signal-origin.txt" -Raw).Trim()
    SignalCertificate = "$channel/signal-cert.pem"
    PreviousSignalOrigin = (Get-Content -LiteralPath "$channel/previous-signal-origin.txt" -Raw).Trim()
    PreviousSignalCertificate = "$channel/previous-signal-cert.pem"
    UpdateConfig = "$channel/public-config.json"
}
./scripts/Build-TrialPackages.ps1 @settings -Version $version -AndroidVersionCode $androidCode -BinaryDirectory $payload
```

两个迁移参数成对使用。保留原公开 PEM 的字节及换行，Windows 用它定位旧配置，Android 用 DER 指纹校验原服务。自建服务打包时按自己的迁移关系设置。常规发版只发布至现行更新渠道。[迁移验收](TEST_PLAN.md#试用服务器迁移)

## Windows 控制端

在控制端的 Windows 首页顶栏点「控制另一台 Windows」，输入另一台 Windows 的九位设备 ID，或粘贴 `remote://connect/<设备 ID>` 邀请链接。填写设备密码后点「连接」，或点「申请连接」等待另一台电脑批准。成功连接的设备保存在本机列表。从列表再次连接时，会优先使用已保存的固定密码授权。

连接后在 Windows 控制窗口点「会话设置」，取消勾选「播放远端声音」即可关闭本次播放。平板点远程画面上的齿轮，选择「关闭声音」，再次选择「开启声音」可恢复。使用自动声音转播时，关闭会让被控 Windows 恢复到转播前的静音状态。

控制窗口使用系统 WebView2 Runtime，安装包包含所需的 SDK 加载器。对端仍启用可见共享状态，并可随时结束。使用同一信令配置的两台电脑会自动协商直连或 TURN。 [Windows 控制验收](TEST_PLAN.md#windows-控制-windows) · [运行时说明](https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/distribution)

## Android 手机共享构建

使用现有 Android SDK 安装 `ndk;28.2.13676358`。准备 Go、Android SDK、JDK 和下节的 Build Tools。在根目录执行 `./scripts/Build-AndroidProbe.ps1 -IncludeScreenSharing -SignalProperties <测试配置>`。测试配置包含 HTTPS origin 和固定的证书指纹，签发时由渠道构建脚本生成。系统最低 API 30，目标 API 36。构建脚本只在输出目录生成临时 modfile，按 arm64-v8a、armeabi-v7a、x86、x86_64 编译，检查每个 ELF 的 16 KiB 段对齐、11 个 JNI 入口和依赖声明。普通开发包省略开关时移除共享服务、发送入口和相关权限，仍可观看。

## Android 验证 APK

需要 JDK 17、SDK API 36 和 Build Tools 35.0.0。仓库根目录可执行 SDK 离线构建。

```powershell
$apk = ./scripts/Build-AndroidProbe.ps1
adb devices
adb install -r $apk
adb push <fixture.mp4> /sdcard/Download/remote-fixture.mp4
```

`<fixture.mp4>` 替换为 Windows 测试脚本输出的路径。也可通过 USB 复制文件再使用系统选择器打开。在 Android Remote 中点「设置」和「使用邀请」，再打开「本地解码测试」，选择该 MP4，观察亮条移动，并记录实际解码器名称和提交到 Surface 的帧数。验证片段预期为 90 帧。

离线构建在工作区的 `out/android/debug.keystore` 保存调试密钥。保留该文件，可用 `adb install -r` 覆盖安装同一工作区的后续验证包，并保留已保存设备和应用数据。此前使用一次性证书安装的验证包迁移时可能需要重新安装，卸载会清除本机应用数据。

可用的 Gradle 构建需 Gradle 8.13 并能访问 Google Maven。命令为 `gradle -p apps/android-controller assembleDebug`。这个入口目前等待使用有可用依赖源的环境验证。

## 浏览器 WebRTC 回环

```powershell
node benchmarks/webrtc/serve.mjs
```

访问 `http://127.0.0.1:8765/`，运行默认协商和「要求 H.264」两种验证。通过时报告实际编解码器、解码帧、路径和回显时间。服务仅绑定本机回环地址。测试结束可在启动它的终端按 Ctrl+C 停止。

## 局域网观看与键鼠

需要已构建的 `remote-nvenc-probe.exe` 和 Go 1.27.3。以下命令在仓库根目录运行。

```powershell
go test ./...
go build -trimpath -o out/windows/Release/remote-lan-host.exe ./apps/windows-host/lan
./out/windows/Release/remote-lan-host.exe -listen 192.168.1.30:8443 -encoder ./out/windows/Release/remote-nvenc-probe.exe
```

将示例地址替换为主机的局域网 IPv4。通过可信渠道把终端里的完整邀请交给 Android，在 APK 首屏粘贴并连接。核对双方屏幕上的八位码，在 Windows 终端输入 `allow <核对码>`。Android 状态栏会显示视频尺寸和已解码帧数。任一端可断开，Windows 也可输入 `stop`。若需键鼠控制，在启动行追加 `-enable-control`，再在 Windows 输入 `control <核对码>`。Android 显示「键鼠控制」后，可直接点按画面，或打开工具条上的「键盘」。Windows 的控制状态窗口可立即关闭连接。若重打包后出现防火墙询问，参照 [网络访问排障](TROUBLESHOOTING.md#windows-重打包后出现网络访问提示)。安装 APK 后，可从「本地解码测试」进入离线 MP4 诊断。默认仅选择硬件解码器，可勾选软件回退来验证兼容性。

无真机时，可创建 Android API 35 的 `RemoteLanApi35` 测试模拟器，安装调试 APK，再从工作区运行 `python scripts/Test-LanEmulator.py --listen <Windows IPv4:端口> --desktop`。脚本只操作指定测试 AVD，使用测试驱动批准连接，输出验证结果。追加 `--control` 验证鼠标、文字输入和断线释放。该模式会打开一个专用 Windows 测试窗口。省略 `--desktop` 时使用生成图案。

使用支持 `su 0` 的同一个隔离模拟器，追加 `--expect-path direct --loss-seconds 7` 可测试短时 UDP 中断后继续解码。将秒数改为 `26` 可验证会话超时退出。脚本仅为该虚拟机到指定测试主机的 UDP 安装临时规则，并在结束时移除。 [验收步骤](TEST_PLAN.md#临时断网恢复)

使用 `--signal <HTTPS地址> --signal-ca <测试证书> --desktop --expect-path direct --restart-ports` 验证换路。该用例需要同一个支持 `su 0` 的模拟器及 Windows `Get-NetUDPEndpoint`。脚本只在隔离模拟器中阻断该次 Windows 测试进程的 UDP 地址和端口，两次验证原会话改用新路径。 [验收步骤](TEST_PLAN.md#跨网会合后的-ice-restart)

## 文本剪贴板

在 `Remote.exe` 启动共享前勾选「文本剪贴板」，核对连接码时再勾选「允许交换剪贴板文字」。连接后，Windows 可点击「发送本机剪贴板」。Android 从会话栏打开「剪贴板」，可输入文字，或点击「读取本机剪贴板」预览并编辑后发送。两端可点击「复制收到的文字」。每条支持 1–1000 字节 UTF-8。 [验收步骤](TEST_PLAN.md#文本剪贴板)

## 文件传输

Windows 启动共享前勾选「文件传输」，确认连接时批准该权限。点击「发送文件」或 Android 会话栏的「文件」，选择单个文件发送。Windows 接收时直接选择保存位置，Android 在收到并校验后点击「保存到本机」。两端均可拒收或取消。单个文件最多 128 MiB，同名文件需使用新文件名。 [验收步骤](TEST_PLAN.md#文件传输)

## Windows 系统声音

在现有 CMake 配置命令中加入 `-DREMOTE_BUILD_AUDIO:BOOL=ON`，再构建 `remote-audio-capture`。首次构建下载并校验固定版本的 libopus。`remote-audio-capture.exe` 和 `libopus-COPYING.txt` 位于 Windows Release 目录。

在 Windows 主机的局域网或跨网启动命令中加上 `-audio-capture ./out/windows/Release/remote-audio-capture.exe`。核对双方屏幕上的码后，`allow-audio <核对码>` 分享画面和系统声音，`control-audio <核对码>` 同时授权键鼠。`control-audio` 需要启动时指定 `-enable-control`。原有 `allow` 和 `control` 可继续单独批准画面或键鼠。从 0.1.38 起，双端升级并批准控制和声音后，默认自动转到控制端播放。仅观看或关闭自动播放时可以手动开启。点击「静音」会关闭播放、停止采集并恢复被控端原来的静音状态。

```powershell
python scripts/Test-LanEmulator.py --listen <Windows地址和端口> --desktop --audio-capture out/windows/Release/remote-audio-capture.exe
```

追加 `--withhold-audio` 可验证用户只批准画面时整条音频链路仍关闭。 [验收步骤](TEST_PLAN.md#windows-系统声音)

## 在模拟器验证跨网邀请

替换示例 IP 为模拟器能访问的 Windows 局域网 IPv4。生成独立的一天期实验室证书，并在启动信令和主机的两个 PowerShell 会话中注入相同的 `REMOTE_ENROLLMENT_TOKEN`。重复测试时为实验室证书指定新目录。

```powershell
go build -trimpath -o out/windows/Release/remote-signaling.exe ./cmd/remote-signaling
./scripts/New-SignalingTestCertificate.ps1 -Address 192.168.1.30
./out/windows/Release/remote-signaling.exe -listen 192.168.1.30:8443 -cert out/signaling-test/server.pem -key out/signaling-test/server-key.pem
```

在另一个终端运行自动验证。Android 依次尝试错误指纹与正确邀请。主机校验访客提交的加密提议后显示核对码，测试驱动代为批准。

```powershell
python scripts/Test-LanEmulator.py --signal https://192.168.1.30:8443 --signal-ca out/signaling-test/server.pem --desktop --expect-path direct
```

手动验证时运行 Windows 主机程序并生成邀请。

```powershell
./out/windows/Release/remote-lan-host.exe -signal https://192.168.1.30:8443 -signal-ca out/signaling-test/server.pem -encoder ./out/windows/Release/remote-nvenc-probe.exe
```

粘贴终端输出的 `remote2` 邀请，并按局域网流程批准观看或启用并批准控制。Android 在取得候选对统计后，于会话栏显示「直连」或「中继」和可用的网络往返时间。需要断言中继时可使用 `--expect-path relay`。运行信令服务的窗口可用 Ctrl+C 结束。

### 在模拟器验证 TURN 兜底

使用同一台 Windows 电脑运行 HTTPS 信令、Windows 被控端和 TURN 测试进程。`scripts/fixtures/turn-relay` 只监听明确指定的私有 IPv4 地址，使用与信令服务相同的 `REMOTE_TURN_SECRET`，中继仅能发往该测试地址。在两个进程的环境中设置相同的随机密钥。下列 `<私有IPv4>` 指 Windows 主机用于模拟器测试的地址。

```powershell
go build -trimpath -o out/windows/Release/remote-test-turn.exe ./scripts/fixtures/turn-relay
./out/windows/Release/remote-test-turn.exe -listen '<私有IPv4>:8478'
```

在信令服务进程的环境中配置 `$env:REMOTE_TURN_URLS='turn:<私有IPv4>:8478?transport=tcp'`，启动同一套测试信令服务。使用 `python scripts/Test-LanEmulator.py --signal <HTTPS地址> --signal-ca <测试证书> --desktop --expect-path direct --restart-relay tcp`。UDP 用例将信令服务 URL 的 `transport` 改为 `udp`，重启测试信令，然后使用 `--restart-relay udp --turn-udp-port 8478`。 [验收步骤](TEST_PLAN.md#turn-中继兜底)

## 绑定控制设备

为当前 Windows 用户准备一个本机 NTFS 目录保存设备身份与绑定。第一次连接在跨网主机命令末尾加入 `-device-dir out/local-device -pair-device`，将输出的 `remote3` 邀请发给 Android，确认 Android 显示「绑定设备」并核对两端的八位码，然后批准。测试时可用单独的目录。

此后启动命令保留相同 `-device-dir`，省略 `-pair-device`，并分发新的邀请。每次仍在 Windows 批准观看或键鼠。Android 可从连接页「已绑定设备」查看 ID 并解除本机绑定。Windows 可在会话结束后列出或撤销控制设备。

```powershell
./out/windows/Release/remote-lan-host.exe -device-dir out/local-device -list-devices
./out/windows/Release/remote-lan-host.exe -device-dir out/local-device -forget-device <控制设备的完整ID>
```

撤销会拒绝随后发起的连接。已建立的会话可从 Windows 使用 `stop` 或关闭控制状态窗口结束。重装 Android 会重新生成设备密钥，需再次绑定。

## 使用账号查看在线设备

先按 [账号部署步骤](DEPLOYMENT.md#账号和设备目录) 启动信令服务。打开 Android 的「已保存设备」，首次填写 HTTPS 地址、账号和密码。使用实验室证书时填写 SHA-256 证书指纹。注册时点击「注册」展开注册令牌字段，填写部署方分发的令牌，再点击「注册」。已有账号直接登录。

在账号下点击「添加 Windows」，命名并生成注册凭证。安全保存凭证，然后在 Windows PowerShell 中输入它并按原流程启动主机。

```powershell
$env:REMOTE_DEVICE_TOKEN = Read-Host -MaskInput 'Windows 注册凭证'
./out/windows/Release/remote-lan-host.exe -signal https://signal.example.com:8443 -device-dir out/local-device -pair-device -encoder ./out/windows/Release/remote-nvenc-probe.exe
Remove-Item Env:REMOTE_DEVICE_TOKEN
```

测试自签证书时追加 `-signal-ca`。运行中的 Windows 主机会在列表显示「在线」，退出后标为「离线」。首次访问时，从 Android 连接页输入 Windows 终端给出的短期邀请，核对并批准以保存两端的端点身份。

### 已保存设备密码连接

1. 安装使用同一信令的两个试用包，打开 Windows Remote。联网后首页会显示九位设备 ID 及临时密码。
2. 在 Android 输入九位设备 ID，或点击已保存的设备。输入 Windows 显示的临时密码，或 Windows 用户设置的固定密码。首次成功连接也会保存设备身份。
3. 临时密码十分钟到期，验证成功一次后轮换。固定密码可在 Windows 首页设置、更换或关闭，至少需 12 个字符。

在一台 Android 上用固定密码成功连接后，可从设备列表直接重连。Windows 更换固定密码后，下次连接会打开密码输入框，用新密码验证成功后重新保存授权。

Windows 的「本机」卡片提供「复制邀请链接」和临时密码右侧的「复制」。在使用同一信令服务的 Android 设备列表内，将链接粘贴到「设备 ID 或邀请链接」再点「连接」。支持打开 Remote 链接的应用可以直接唤起 Android Remote 并填好设备 ID。连接沿用有效的已保存授权、设备密码或 Windows 本机批准。

需要远程操作时，在 Windows 首页查看「键鼠控制」状态并按需启用。无密码申请仍由主机逐次批准权限。Android 收到画面后从右上角打开设置侧栏，查看权限、选择控制模式、调节画质或帧率，也可关闭左上角状态信息。

没有密码时点「申请连接」，核对两端代码后由 Windows 批准本次权限。Android 自动选择可用的直连或中继。使用私有账号目录的部署仍可从设置登录账号或启用手动登记。 [验收用例](TEST_PLAN.md#已保存设备密码连接)
