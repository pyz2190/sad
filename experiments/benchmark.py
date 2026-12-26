"""One checkout, one process per request. Cold = empty SQL rule_index only."""
import datetime as dt
import json
import math
import os
from pathlib import Path
import platform
import shutil
import sqlite3
import statistics
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]


def run(exe, home, count):
    repo = home / "repo"
    shutil.copytree(ROOT / "testdata/checkout/fixture", repo)
    path = repo / ".devcontext/rules.json"
    manifest = json.loads(path.read_bytes())
    rules = manifest["rules"]
    for i in range(len(rules), 100):
        copy = json.loads(json.dumps(rules[-1]))
        copy.update(id=f"noise.{i}", suite=f"other{i}")
        copy["include_all"][0]["values"] = [f"service/catalog{i}/"]
        rules.append(copy)
    path.write_text(json.dumps(manifest), encoding="utf8")
    env = dict(os.environ, DEVCONTEXT_HOME=str(home), DEVCONTEXT_DEMO="",
               DEVCONTEXT_DEMO_NOW="", DEVCONTEXT_TIMING="1")

    def call(*args):
        return subprocess.check_output(args, cwd=repo, env=env).decode().strip()

    def put(name, value):
        (home / name).write_text(json.dumps(value), encoding="utf8")

    call("git", "init", "-qb", "main")
    call("git", "-c", "core.autocrlf=false", "add", ".")
    call("git", "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid",
         "-c", "commit.gpgsign=false", "commit", "-qm", "100 rules")
    commit = call("git", "rev-parse", "HEAD")
    now = dt.datetime.now(dt.timezone.utc)
    call(exe, "init")
    put("trust.json", dict(v=1, repositories=[dict(
        repo_id="checkout", root=str(repo), commit=commit,
        branch="main", synced_at=now.isoformat())]))
    call(exe, "sync", "--repo", "checkout")
    digest = json.loads(call(exe, "digest", "--repo", "checkout", "--rule",
                             "payment.retry", "--operation", "charge", "--test", "lock"))
    req = json.loads((ROOT / "contracts/v1/prepare.request.json").read_bytes())
    common = dict(v=1, repo="checkout", operation="charge", test="lock",
                  observed_at=now.isoformat(),
                  expires_at=(now + dt.timedelta(hours=1)).isoformat())
    put("context.json", dict(v=1, mode="suggest", project_mode="suggest", collect=True))
    put("ci.json", dict(common, failure_revision=commit, run="7",
                        job="integration-test", job_attempt="2", sequence=5,
                        error_code="flaky_db_lock", stack_tag="retry_transaction",
                        db_engine="postgres", failure_ref=req["failure_ref"]))
    put("proof.json", dict(common, sequence=7, retry_safe=True,
                           dependency_digest=digest["dependency_digest"]))
    put("workspace.json", dict(common, path="service/payment/charge.go",
                               stage="fix_ci", runtime_db_engine="postgres", sequence=1))
    db = sqlite3.connect(home / "state.sqlite")
    samples = []
    try:
        for i in range(2 * count):
            cold = i % 2 == 0
            if cold:
                with db:
                    db.execute("DELETE FROM rule_index")
            elif db.execute("SELECT count(*) FROM rule_index").fetchone()[0] != 100:
                raise RuntimeError("index was not populated")
            payload = json.dumps(dict(req, request=f"r{i}", task=f"t{i}")).encode()
            start = time.perf_counter()
            proc = subprocess.run([exe, "prepare", "--json"], cwd=repo, env=env,
                                  input=payload, capture_output=True, timeout=10, check=True)
            ms = round(1000 * (time.perf_counter() - start), 3)
            items = json.loads(proc.stdout)["items"]
            if [(x["rule_id"], x["action"]) for x in items] != [("payment.retry", "apply")]:
                raise RuntimeError("invalid benchmark result")
            mark = json.loads(proc.stderr)
            samples.append(dict(state="cold" if cold else "warm", total=ms,
                                start=round(ms - (mark["end"] - mark["load"]) / 1000, 3),
                                read=(mark["compute"] - mark["load"]) / 1000,
                                compute=(mark["return"] - mark["compute"]) / 1000,
                                deliver=(mark["end"] - mark["return"]) / 1000))
    finally:
        db.close()
    stats = {}
    for state in ("cold", "warm"):
        rows = [x for x in samples if x["state"] == state]
        total = sorted(x["total"] for x in rows)
        stats[state] = dict(n=len(rows), p50=statistics.median(total),
                            p95=total[math.ceil(.95 * len(rows)) - 1], max=max(total),
                            over300=sum(ms > 300 for ms in total),
                            median_ms={k: statistics.median(x[k] for x in rows)
                                       for k in ("start", "read", "compute", "deliver")})
    return dict(os=platform.platform(), threads=os.cpu_count(), git=call("git", "--version"),
                go=call("go", "version"), rules=100, concurrency=1, unit="ms",
                stats=stats, samples=samples)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="dc-bench-") as tmp:
        data = run(Path(sys.argv[1]).resolve(strict=True), Path(tmp),
                   int(sys.argv[3]) if len(sys.argv) > 3 else 30)
        Path(sys.argv[2]).write_text(json.dumps(data, indent=2) + "\n", encoding="utf8")
        print(data["stats"])
