"""Run the controller's platform-independent tests without a device or SDK."""

import os
from pathlib import Path
import subprocess
import tempfile


def main():
    scripts = Path(__file__).resolve().parent
    source = scripts.parent / "apps/android-controller/src/main/java/org/remote/probe"
    cases = ("ReceiverStartup", "KeyLayout", "WakePacket")
    jdk = os.environ.get("JAVA_HOME")
    javac, java = (str(Path(jdk) / "bin" / name) if jdk else name for name in ("javac", "java"))
    with tempfile.TemporaryDirectory(prefix="remote-jvm-") as classes:
        subprocess.run([javac, "--release", "17", "-encoding", "UTF-8", "-d", classes,
                        *(source / f"{case}.java" for case in cases),
                        *(scripts / "fixtures" / f"{case}Test.java" for case in cases)],
                       check=True, timeout=60)
        for case in cases:
            subprocess.run([java, "-cp", classes, f"org.remote.probe.{case}Test"],
                           check=True, timeout=15)


if __name__ == "__main__":
    main()
