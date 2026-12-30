"""Pool synthetic Android --feedback --weak-trace runs without averaging percentiles."""
import argparse
from collections import Counter
from pathlib import Path
import re

from weak_link import percentiles


def one(text, pattern):
    values = re.findall("^" + pattern, text, re.MULTILINE)
    if len(values) != 1:
        raise ValueError("expected one complete trace per file")
    return values[0]


def samples(text, name, fields):
    line = one(text, name + r" \([^)]+\): \[(.*)\]$")
    if not line:
        return []
    parts = line.split("), (")
    result = []
    for item in parts:
        numbers = item.strip("()").split(", ")
        if len(numbers) != fields or not all(re.fullmatch(r"[0-9]{1,9}", value) for value in numbers):
            raise ValueError("invalid " + name + " measurements")
        result.append(tuple(map(int, numbers)))
    if len({r[0] for r in result}) != len(result):
        raise ValueError("duplicate tap time")
    return result


def trial(path):
    if path.stat().st_size > 16 << 20:
        raise ValueError("unexpectedly large trace")
    text = path.read_text(encoding="utf-8-sig")
    name, count, down, up, stops = one(
        text, r"Profile (\w+): (\d+) taps, (\d+) downs, (\d+) ups, (\d+) interruptions,")
    decoded, total = one(text, r"Touch to decoded marker: (\d+)/(\d+) responses,")
    startup = int(one(text, r"Answer to first video callback: (\d+) ms\."))
    host, view = samples(text, "Input at host", 3), samples(text, "Matched taps", 2)
    if len(view) != int(decoded) or total != count or len(view) > int(count):
        raise ValueError("inconsistent marker counts")
    if len(host) > min(int(count), int(down), int(up)) or any(d > u for _, d, u in host):
        raise ValueError("inconsistent input observations")
    good = (count == down == up and len(host) == int(count) and
            int(stops) == int(name in ("blackout", "outage", "startgap")) and
            "Android disconnect ended the session." in text and "Traceback (" not in text)
    return name, int(count), int(down), int(up), int(stops), startup, host, view, good


def show(values):
    return "/".join(map(str, percentiles(values))) if values else "-"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("logs", nargs="+", type=Path, help="one UTF-8 log for each run in one build and test group")
    args = parser.parse_args()
    names, failed = Counter(), []
    paths = {p.resolve() for p in args.logs}
    if len(paths) != len(args.logs):
        parser.error("duplicate input file")
    host, view, startup, slow = [], [], [], []
    taps = downs = ups = interruptions = 0
    for path in args.logs:
        try:
            name, count, down, up, stops, first, received, displayed, good = trial(path)
        except (ValueError, OSError) as error:
            parser.error(f"{path.name}: {error}")
        if not good:
            failed.append(path.name)
        names[name] += 1
        taps += count
        downs += down
        ups += up
        interruptions += stops
        startup.append(first)
        host.extend(d for _, d, _ in received)
        view.extend(delay for _, delay in displayed)
        for at, delay in displayed:
            if 16000 <= (at % 90000 if name == "roam" else at) < 42000:
                slow.append(delay)
    print("Trials:", dict(names))
    print(f"Taps {taps}, downs {downs}, ups {ups}, interruptions {interruptions}.")
    print("Milliseconds, nearest-rank P50/P95/P99 from individual samples")
    for name, data in (("Answer to first video callback", startup), ("ADB to matched host press", host),
                       ("Touch to matched video callback", view), ("Touch to video, seconds 16–42", slow)):
        print(f"{name} (n={len(data)}): {show(data)}")
    if failed:
        raise SystemExit("Included incomplete or failed runs: " + ", ".join(failed))


if __name__ == "__main__":
    main()
