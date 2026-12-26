"""Keep benchmark.run's original timing boundary, payload checks and sampling."""
import copy
import json
import shutil
import sys
import tempfile
from pathlib import Path

import benchmark


def measure(exe, count, dense):
    original = benchmark.ROOT
    with tempfile.TemporaryDirectory(prefix="dc-load-") as tmp:
        home = Path(tmp)
        try:
            if dense:
                # Same number of rules as sparse. All additional candidates
                # have matching error/stack, but reject on their path.
                fixture = Path("testdata/checkout/fixture")
                for folder in (fixture, Path("contracts/v1")):
                    shutil.copytree(original / folder, home / folder)
                path = home / fixture / ".devcontext/rules.json"
                manifest = json.loads(path.read_bytes())
                rules = manifest["rules"]
                for i in range(len(rules), 100):
                    rule = copy.deepcopy(rules[0])
                    rule.update(id=f"dense.{i}", suite=f"adjacent{i}")
                    rule["include_all"][0]["values"] = [f"service/catalog{i}/"]
                    rules.append(rule)
                path.write_text(json.dumps(manifest), encoding="utf8")
                benchmark.ROOT = home
            result = benchmark.run(exe, home, count)
            import sqlite3
            db = sqlite3.connect(home / "state.sqlite")
            try:
                sizes = db.execute(
                    "SELECT count(*) FROM decision GROUP BY request_id"
                ).fetchall()
                counts = {n for n, in sizes}
                if len(sizes) != 2 * count or len(counts) != 1:
                    raise ValueError("inconsistent recall count")
                result["candidates"] = counts.pop()
                if dense and result["candidates"] < 96:
                    raise ValueError("expected at least 96 retrieved candidates")
            finally:
                db.close()
            return result
        finally:
            benchmark.ROOT = original


if __name__ == "__main__":
    binary = Path(sys.argv[1]).resolve(strict=True)
    n = int(sys.argv[3]) if len(sys.argv) > 3 else 30
    results = {label: measure(binary, n, dense)
               for label, dense in (("sparse", False), ("dense", True))}
    Path(sys.argv[2]).write_text(json.dumps(results, indent=2) + "\n", encoding="utf8")
    for name, data in results.items():
        print(name, data["candidates"], data["stats"])
