"""Check #51 against the unfiltered cold/warm CLI samples, independently of stats."""
import json
import math
from pathlib import Path
import sys


def verify(data):
    passed = True
    for label, size in (("sparse", 5), ("dense", 100)):
        run = data[label]
        if (run["rules"], run["candidates"], run["concurrency"], run["unit"]) != (100, size, 1, "ms"):
            raise ValueError(f"{label}: unexpected workload")
        rows = run["samples"]
        if [r["state"] for r in rows] != ["cold", "warm"] * 30:
            raise ValueError(f"{label}: expected 30 cold/warm pairs")
        for state in ("cold", "warm"):
            times = sorted(r["total"] for r in rows if r["state"] == state)
            if not all(math.isfinite(ms) and ms > 0 for ms in times):
                raise ValueError(f"{label} {state}: invalid total")
            p95 = times[28]  # nearest rank ceil(0.95 * 30) = 29
            late = sum(ms > 300 for ms in times)
            stats = run["stats"][state]
            if (stats["n"], stats["p95"], stats["over300"], stats["max"]) != (30, p95, late, times[-1]):
                raise ValueError(f"{label} {state}: inconsistent summary")
            ok = p95 <= 150 and late == 0
            passed &= ok
            print(f"{label} {state}: p95={p95:.3f} ms, >300 ms={late}/30", "PASS" if ok else "FAIL")
    return passed


if __name__ == "__main__":
    sys.exit(0 if verify(json.loads(Path(sys.argv[1]).read_bytes())) else 1)
