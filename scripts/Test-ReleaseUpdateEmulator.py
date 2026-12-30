import argparse
from pathlib import Path
import re
import runpy
import time


Emulator = runpy.run_path(str(Path(__file__).with_name("Test-SavedDeviceEmulator.py")))["Emulator"]
PACKAGE = "org.romate.probe"


def main():
    parser = argparse.ArgumentParser(description="Verify the signed update of an isolated Romate APK")
    parser.add_argument("--current", required=True, help="version already installed in the isolated emulator")
    parser.add_argument("--latest", required=True, help="version available on the configured feed")
    parser.add_argument("--adb", default="adb")
    parser.add_argument("--serial", default="emulator-5586")
    parser.add_argument("--check-only", action="store_true", help="verify the newer signed release without installing")
    parser.add_argument("--reject-tls", action="store_true", help="expect the isolated feed's certificate to be rejected")
    args = parser.parse_args()
    android = Emulator(args.adb, args.serial)
    android.restart_app()
    if args.reject_tls:
        android.button("设置")
        android.button("版本与更新")
        android.find(lambda node: node.get("text") == "无法验证最新版本，请稍后重试。",
                     "an error checking the rejected certificate")
        android.find(lambda node: f"当前版本  {args.current}" in node.get("text", "") and
                     "最新版本  —" in node.get("text", ""), "no trusted version after TLS failure")
        print("Android rejected the HTTPS test certificate.", flush=True)
        return
    android.button("设置 · 有更新")
    android.button("版本与更新 · 有更新")
    android.find(lambda node: f"当前版本  {args.current}" in node.get("text", "") and
                 f"最新版本  {args.latest}" in node.get("text", ""), "both versions on the update screen")
    if args.check_only:
        print("Android verified the signed release without installing.", flush=True)
        return
    android.button("下载并安装")
    # The four-ABI mobile sender can take longer than the ordinary UI
    # timeout to download. ReleaseUpdates bounds the transfer at 300 s.
    response = android.find(lambda node: node.get("text") in ("Allow from this source", "允许来自此来源的应用",
                                                              "Update", "更新") and
                            node.get("package", "") != PACKAGE, "system installation settings or confirmation", timeout=330)
    if response["text"] not in ("Update", "更新"):
        android.tap(response)
        android.run("shell", "input", "keyevent", "KEYCODE_BACK")
        android.button("下载并安装")
        response = android.find(lambda node: node.get("text") in ("Update", "更新")
                                and node.get("package", "") != PACKAGE and node.get("enabled") == "true",
                                "Android's installation confirmation", timeout=330)
    android.tap(response)
    until = time.monotonic() + 40
    while time.monotonic() < until:
        package = android.run("shell", "dumpsys", "package", PACKAGE)
        if re.search(r"versionName=" + re.escape(args.latest) + r"\s", package):
            break
        time.sleep(0.5)
    else:
        raise RuntimeError("Android did not install the verified release")
    android.restart_app()
    android.button("设置")
    android.button("版本与更新")
    android.button("检查更新")
    android.find(lambda node: f"当前版本  {args.latest}" in node.get("text", "") and
                 f"最新版本  {args.latest}" in node.get("text", ""), "matching versions after the Android update")
    print("Android detected the update, handed off to the system, and kept the installed package identity.", flush=True)


if __name__ == "__main__":
    main()
