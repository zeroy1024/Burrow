"""Keep statement coverage scoped to the measured Go suite."""

import json


def record_coverage(artifacts, suite, unit, files):
    path = artifacts / "coverage.json"
    report = json.loads(path.read_text()) if path.exists() else {}
    hit = sum(c[0] for c in files.values())
    total = sum(c[1] for c in files.values())
    if not total:
        raise RuntimeError(f"no production {unit} measured for {suite}")
    percent = round(100 * hit / total, 2)
    report[suite] = {"unit": unit, "covered": hit, "total": total, "percent": percent,
                     "files": {name: {"covered": c[0], "total": c[1]} for name, c in sorted(files.items())}}
    path.write_text(json.dumps(report, indent=2) + "\n")
    print(f"Coverage {suite}: {hit}/{total} {unit} ({percent}%)", flush=True)


def go_coverage(profile):
    files = {}
    for item in profile.read_text().splitlines()[1:]:
        location, size, hits = item.rsplit(" ", 2)
        name = location.rsplit(":", 1)[0].partition("/Burrow/")[2]
        if not name:
            raise ValueError("unexpected source in Go coverage profile")
        if name.startswith("test/") or name.endswith(("_gen.go", "_test.go")):
            continue
        counts = files.setdefault(name, [0, 0])
        counts[1] += int(size)
        if int(hits):
            counts[0] += int(size)
    record_coverage(profile.parent, profile.stem, "statements", files)
