"""Black-box acceptance: isolated Git checkout, trusted inbox and real SQLite."""
import datetime as dt
from itertools import cycle
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def run(exe, home, alternate=None):
    # Optional second build exercises both drivers against the same state.
    builds = cycle((exe, alternate or exe))
    repo = home / "checkout"
    shutil.copytree(ROOT / "testdata/checkout/fixture", repo)
    env = dict(os.environ, DEVCONTEXT_HOME=str(home), DEVCONTEXT_DEMO="",
               DEVCONTEXT_DEMO_NOW="", DEVCONTEXT_TIMING="")

    def call(args, data=None, fail=False, invalid=None):
        p = subprocess.run([next(builds), *args.split()], cwd=repo, env=env,
                           input=json.dumps(data).encode(), capture_output=True, timeout=10)
        if bool(p.returncode) != fail:
            raise AssertionError((args, p.returncode, p.stderr[:250]))
        if invalid is not None:
            assert json.loads(p.stderr) == dict(request=data["request"],
                                               epoch=data["epoch"], invalidated=invalid)
        if not fail:
            return json.loads(p.stdout)

    def put(name, value):
        (home / name).write_text(json.dumps(value), encoding="utf8")

    def git(*args):
        return subprocess.check_output(["git", *args], cwd=repo, env=env).decode().strip()

    git("init", "-qb", "main")
    git("-c", "core.autocrlf=false", "add", ".")
    git("-c", "user.name=Fixture", "-c", "user.email=test@example.invalid",
        "-c", "commit.gpgsign=false", "commit", "-qm", "review fixture")
    commit = git("rev-parse", "HEAD")
    now = dt.datetime.now(dt.timezone.utc)
    call("init")
    put("trust.json", dict(v=1, repositories=[dict(repo_id="checkout", root=str(repo),
        commit=commit, branch="main", synced_at=now.isoformat())]))
    call("sync --repo checkout")
    req = json.loads((ROOT / "contracts/v1/prepare.request.json").read_bytes())
    put("context.json", dict(v=1, mode="suggest", project_mode="suggest", collect=True))
    common = dict(v=1, repo="checkout", operation="charge", test="lock",
                  observed_at=now.isoformat(), expires_at=(now + dt.timedelta(hours=1)).isoformat())
    (home / "inbox").mkdir()
    ci = dict(common, failure_revision=commit, run="7", job="integration-test",
              job_attempt="2", sequence=5, error_code="flaky_db_lock",
              stack_tag="retry_transaction", db_engine="postgres", failure_ref=req["failure_ref"])
    put("inbox/ci.json", dict(ci, failure_revision="0" * 40))
    call("collect ci --repo checkout", fail=True)
    put("inbox/ci.json", ci)
    assert call("collect ci --repo checkout")["sequence"] == 5
    call("collect ci --repo checkout", fail=True)
    watch = "service/payment/charge.go"
    workspace = "collect workspace --repo checkout --stage fix_ci --path "
    call(workspace + "../outside", fail=True)
    call(workspace + "untracked", fail=True)
    assert call(workspace + watch)["sequence"] == 1
    digest = call("digest --repo checkout --rule payment.retry --operation charge --test lock")
    proof = dict(common, sequence=7, retry_safe=True, **digest)
    collect = "collect proof --repo checkout --rule payment.retry"
    put("inbox/proof.json", dict(proof, dependency_digest="0" * 64))
    call(collect, fail=True)
    put("inbox/proof.json", proof)
    assert call(collect)["sequence"] == 7
    call(collect, fail=True)

    def prepare(action, history=None, invalid=None, **overrides):
        args = "prepare --json"
        if history:
            args += " --history " + history
        items = call(args, dict(req, **overrides), invalid=invalid)["items"]
        assert [(x["rule_id"], x["action"]) for x in items] == (
            [("payment.retry", action)] if action else [])
        return items[0]["decision_id"] if items else None

    caution = prepare("caution")
    assert call(workspace + watch + " --engine postgres")["sequence"] == 2
    first = prepare("apply", caution, [caution])
    prepare(None, first, [])  # dedupe
    prepare(None, first, [], task="foreign", mode="observe", request="observe")
    db = sqlite3.connect(home / "state.sqlite")
    try:
        kinds = lambda query, key: sorted(row[0] for row in db.execute(
            "SELECT kind FROM event JOIN decision d ON d.id=decision_id WHERE " + query, (key,)))
        assert kinds("d.id=?", first) == ["delivered", "eligible", "retrieved"]
        observed = kinds("request_id=?", "observe")
        assert "retrieved" in observed and "delivered" not in observed
    finally:
        db.close()
    audit = "audit trace --repo checkout --decision " + first
    trace = call(audit)
    assert trace["adoption"] == "unknown"
    assert trace["trace"]["Request"] == req["request"] and trace["trace"]["CodeSHA"] == commit
    assert trace["trace"]["Task"] == "dsh/" + req["task"] and trace["trace"]["Policy"]
    event = dict(v=1, repo="checkout", source="dsh", decision_id=first,
                 occurred_at=dt.datetime.now(dt.timezone.utc).isoformat())
    for kind in ("received", "exposed"):
        receipt = dict(event, event_id=kind, kind=kind)
        assert call("feedback --json", receipt)["inserted"]
        assert not call("feedback --json", receipt)["inserted"]
    call("feedback --json --replay", dict(event, event_id="sim", kind="received"))
    summary = call("audit summary --repo checkout")
    assert summary["Real"]["received"] == summary["Replay"]["received"] == 1
    assert call(audit)["adoption"] == "unknown"
    record = "audit record --repo checkout --decision "
    call(record + first + " --verdict adopted --evidence ../fake", fail=True)
    call(record + first + " --verdict adopted --evidence rules-evidence.md")
    assert call(audit)["adoption"] == "adopted"
    second = prepare("apply", task="separate")
    for decision in (first, first, second):
        call(record + decision + " --verdict negative --evidence rules-evidence.md")
    queue = call("audit queue --repo checkout")
    item, = queue.values()
    assert item["Repeated"] and sorted(item["Negative"]) == sorted([first, second])
    original = (repo / watch).read_bytes()
    (repo / watch).write_bytes(original + b"\n")
    call(collect, fail=True)
    prepare("caution", first, [])
    (repo / watch).write_bytes(original)
    # A conflicting sequence must stay unknown even after reverting the file.
    put("inbox/proof.json", dict(proof, sequence=8))
    assert call(collect)["sequence"] == 8
    call(workspace + watch + " --engine mysql")
    prepare(None, first, [first])
    prepare(None, first, [first])
    prepare(None, first, [], task="other")
    call(workspace + watch + " --engine postgres")
    active = prepare("apply")
    call("pause --repo checkout")
    call("sync --repo checkout")
    prepare(None, active, [active])
    call("resume --repo checkout")
    current = prepare("apply")

    manifest = repo / ".devcontext/rules.json"
    rule = json.loads(manifest.read_bytes())["rules"][0]
    rule.update(id="review.candidate", revision=1, suite="review_candidate")
    proposal = dict(v=1, repo="checkout", project="checkout", failure="db_lock", operation="charge",
                    rule=rule, occurrences=2, summary="Verify transaction retry",
                    source=dict(kind="review", ref="rules-evidence.md"))
    draft = call("propose --json", proposal)["Decision"]["draft_id"]
    def review(action, digest="", **kwargs):
        args = f"draft {action} --repo checkout --id {draft}"
        return call(args + (" --digest " + digest if digest else ""), **kwargs)
    shown = review("show")
    assert review("diff")["before"] is None
    old = shown["digest"]
    assert shown["status"] == "pending_review"
    review("export", old, fail=True)
    review("reject", old)
    review("approve", old, fail=True)
    rule["hint"] = "Check the transaction boundary first."
    rule["include_all"][1]["values"] = ["fix_ci"]
    edited = review("edit", old, data=rule)
    assert edited["status"] == "pending_review" and edited["digest"] != old
    review("approve", old, fail=True)
    review("approve", edited["digest"])
    assert review("export", edited["digest"])["hint"] == rule["hint"]
    rule["hint"] = "Verify the lock scope before retrying."
    changed = review("edit", edited["digest"], data=rule)
    review("export", changed["digest"], fail=True)
    assert [x["Action"] for x in call("draft log --repo checkout")] == [
        "reject", "edit", "approve", "export", "edit"]
    assert git("status", "--porcelain", "--", ".devcontext/rules.json") == ""
    assert all(r["RuleID"] != rule["id"] for r in call("draft active --repo checkout"))
    call("draft revoke --repo checkout --id payment.retry --digest " + item["Digest"])
    prepare(None, current, [current])
    call("sync --repo checkout", fail=True)
    assert call("audit queue --repo checkout")[item["Digest"]]["Revoked"]
    print("PASS collect / observation / dedup / review / feedback / invalidation / revoke")


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("assertions must be enabled")
    with tempfile.TemporaryDirectory(prefix="dc-review-") as tmp:
        other = Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) > 2 else None
        run(Path(sys.argv[1]).resolve(strict=True), Path(tmp), other)
