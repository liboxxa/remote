# Phase 0 构建与验证

## Windows x64

需要 Visual Studio 2022 C++ 工具链、Windows SDK、CMake 3.23+ 和 PowerShell 7。下列命令从仓库根目录执行。

```powershell
cmake -S apps/windows-host -B out/windows -G 'Visual Studio 17 2022' -A x64
cmake --build out/windows --config Release
./scripts/Test-WindowsProbe.ps1
./out/windows/Release/romate-probe.exe encoders
./out/windows/Release/romate-probe.exe capture
```

测试脚本生成 320×180、30 FPS、90 帧的 H.264 测试片段，校验实际解码帧数、尺寸、时间戳、拒绝覆盖和缺失文件错误，并在最后输出 MP4 路径。 `capture` 需要正常的交互桌面。运行时可让桌面播放动画以产生新画面。探针只输出元数据。`encoders` 列出 Media Foundation 硬件 H.264 候选。允许选择硬件的 `fixture <new.mp4> --allow-hardware` 可能回退，输出中的 `hardware_allowed` 只表示策略。

### NVIDIA 硬件编码探针

本机需有受支持的 64 位 NVIDIA GPU 和驱动。脚本取回固定版本且校验 SHA-256 的 NVENC 头文件。

```powershell
$headers = ./scripts/Get-NvencProbeHeader.ps1
cmake -S apps/windows-host -B out/windows "-DROMATE_NVENC_INCLUDE_DIR:PATH=$headers"
cmake --build out/windows --config Release
./out/windows/Release/romate-nvenc-probe.exe
./out/windows/Release/romate-nvenc-probe.exe --desktop
```

默认使用 90 张 D3D11 测试纹理。`--desktop` 在 Windows 交互桌面采样最多五秒或 90 帧，直接将显卡上的 DXGI 帧送入 NVENC。该模式要求 NVIDIA 适配器驱动主显示器。程序验证非空编码输出和 IDR，并输出计数及耗时。画面与码流不写盘或发送到网络。

## Android 验证 APK

需要 JDK 17、SDK API 36 和 Build Tools 35.0.0。仓库根目录可执行 SDK 离线构建。

```powershell
$apk = ./scripts/Build-AndroidProbe.ps1
adb devices
adb install $apk
adb push <fixture.mp4> /sdcard/Download/romate-fixture.mp4
```

`<fixture.mp4>` 替换为 Windows 测试脚本输出的路径。也可通过 USB 复制文件再使用系统选择器打开。运行 Android 应用「Romate 硬解验证」，选择该 MP4，观察亮条移动，并记录实际解码器名称和提交到 Surface 的帧数。验证片段预期为 90 帧。离线脚本每次构建使用独立调试签名，只用于测试。重新构建后再次安装时，如系统返回签名不一致，先通过系统设置卸载旧的测试应用。

可用的 Gradle 构建需 Gradle 8.13 并能访问 Google Maven。命令为 `gradle -p apps/android-controller assembleDebug`。这个入口目前等待使用有可用依赖源的环境验证。

## 浏览器 WebRTC 回环

```powershell
node benchmarks/webrtc/serve.mjs
```

访问 `http://127.0.0.1:8765/`，运行默认协商和「要求 H.264」两种验证。通过时报告实际编解码器、解码帧、路径和回显时间。服务仅绑定本机回环地址。测试结束可在启动它的终端按 Ctrl+C 停止。
