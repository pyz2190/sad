"""Exercise separate CLI processes in a disposable, synthetic checkout."""
import datetime as dt
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

REPO = Path(__file__).resolve().parents[2]


def replay(exe, home):
    root = home / "checkout"
    shutil.copytree(REPO / "testdata/checkout/fixture", root)
    env = dict(os.environ, DEVCONTEXT_HOME=str(home),
               DEVCONTEXT_DEMO="", DEVCONTEXT_DEMO_NOW="")

    def git(*args):
        return subprocess.check_output(["git", *args], cwd=root).decode().strip()

    def put(name, data):
        (home / name).write_text(json.dumps(data), encoding="utf-8")

    def cli(*args, request=None):
        start = time.perf_counter()
        raw = subprocess.check_output([exe, *args], cwd=root, env=env,
                                      input=json.dumps(request).encode())
        return json.loads(raw), round(1000 * (time.perf_counter() - start))

    git("init", "-q", "-b", "main")
    git("-c", "core.autocrlf=false", "add", ".")
    git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.com",
        "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
    commit = git("rev-parse", "HEAD")
    now = dt.datetime.now(dt.timezone.utc)
    cli("init")
    put("trust.json", {"v": 1, "repositories": [
        dict(repo_id="checkout", root=str(root), commit=commit,
             branch="main", synced_at=now.isoformat())]})
    cli("sync", "--repo", "checkout")
    digest, _ = cli("digest", "--repo", "checkout", "--rule", "payment.retry",
                    "--operation", "charge", "--test", "lock")
    request = json.loads((REPO / "contracts/v1/prepare.request.json").read_bytes())
    shared = dict(v=1, repo="checkout", operation="charge", test="lock",
                  observed_at=now.isoformat(),
                  expires_at=(now + dt.timedelta(hours=1)).isoformat())
    put("context.json", dict(v=1, mode="suggest", project_mode="suggest", collect=True))
    put("ci.json", dict(shared, failure_revision=commit, run="7",
                        job="integration-test", job_attempt="2", sequence=5,
                        error_code="flaky_db_lock", stack_tag="retry_transaction",
                        db_engine="postgres", failure_ref=request["failure_ref"]))
    put("proof.json", dict(shared, sequence=7, retry_safe=True,
                           dependency_digest=digest["dependency_digest"]))
    steps = [("", "prepare", ["caution"]), ("postgres", "prepare", ["apply"]),
             ("postgres", "prepare", []), ("postgres", "query", ["apply"]),
             ("mysql", "prepare", []), ("mysql", "query", [])]
    for seq, (db, command, expected) in enumerate(steps, start=1):
        put("workspace.json", dict(shared, path="service/payment/charge.go",
                                   stage="fix_ci", runtime_db_engine=db, sequence=seq))
        request.update(request=f"r{seq}", epoch=seq)
        args = [command, "--json"]
        if command == "query":
            args.extend(["--rule", "payment.retry"])
        response, ms = cli(*args, request=request)
        print(json.dumps(dict(command=command, request=request, current=db,
                              response=response, ms=ms), ensure_ascii=False))
        actual = [item["action"] for item in response["items"]]
        if actual != expected or response["request"] != request["request"]:
            raise RuntimeError(f"step {seq} expected {expected}, got {actual}")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="devcontext-replay-") as temp:
        replay(Path(sys.argv[1]).resolve(strict=True), Path(temp))
