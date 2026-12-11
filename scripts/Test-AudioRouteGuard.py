"""Exercise Windows speaker mute restoration on an interactive test desktop."""
import subprocess
import sys
import time
from pathlib import Path

from fixtures.endpoint_mute import default_endpoint_muted


def run_host(executable):
    guard = subprocess.Popen([executable, "--guard-output"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    if not guard.stdout.readline().strip():
        raise RuntimeError("The guard did not report a muted endpoint")
    print("ready", flush=True)
    sys.stdin.buffer.read(1)
    guard.stdin.close()
    if guard.wait(timeout=5):
        raise RuntimeError("The guard failed during cleanup")


def check_guard(executable):
    original = default_endpoint_muted()
    try:
        for initial in (False, True):
            for crash in (False, True):
                default_endpoint_muted(set_to=initial)
                with subprocess.Popen([sys.executable, __file__, "--host", executable],
                                      stdin=subprocess.PIPE, stdout=subprocess.PIPE) as host:
                    try:
                        if host.stdout.readline().strip() != b"ready" or not default_endpoint_muted():
                            raise RuntimeError("Remote playback did not mute Windows")
                    finally:
                        if crash:
                            host.kill()
                        else:
                            host.stdin.close()
                        host.wait(timeout=5)
                deadline = time.monotonic() + 5
                while default_endpoint_muted() != initial:
                    if time.monotonic() >= deadline:
                        raise RuntimeError("The original Windows mute state was not restored")
                    time.sleep(0.05)
        print("Both original mute states survived normal shutdown and forced host termination.")
    finally:
        default_endpoint_muted(set_to=original)


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--host":
        run_host(sys.argv[2])
    elif len(sys.argv) == 2 and Path(sys.argv[1]).is_file():
        check_guard(sys.argv[1])
    else:
        sys.exit("Use Test-AudioRouteGuard.py <audio capture executable> on a test desktop.")
