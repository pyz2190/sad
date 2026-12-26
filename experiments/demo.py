"""Run five live demonstrations against disposable Git and SQLite state."""
from contextlib import closing
import datetime as dt
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def require(value, message):
    if not value:
        raise RuntimeError(message)


def main(exe, home):
    repo = home / "checkout"
    shutil.copytree(ROOT / "testdata/checkout/fixture", repo)
    shutil.copytree(ROOT / "testdata/payment", repo / "testdata/payment")
    shutil.copytree(ROOT / ".devcontext/cases", repo / ".devcontext/cases")
    env = dict(os.environ, DEVCONTEXT_HOME=str(home), DEVCONTEXT_DEMO="",
               DEVCONTEXT_DEMO_NOW="", DEVCONTEXT_TEST_CLI=str(exe))

    def git(*args):
        return subprocess.check_output(["git", *args], cwd=repo).decode().strip()

    def put(path, data):
        (home / path).write_text(json.dumps(data), encoding="utf8")

    def cli(*args, data=None, expected=0):
        p = subprocess.run([exe, *args], cwd=repo, env=env, input=json.dumps(data).encode(),
                           capture_output=True, timeout=20)
        require(p.returncode == expected, p.stderr.decode())
        return json.loads(p.stdout)

    path = repo / ".devcontext/rules.json"
    rules = json.loads(path.read_bytes())
    original = json.loads(path.read_bytes())

    def commit(message):
        put(path, rules)
        git("-c", "core.autocrlf=false", "add", ".")
        git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "-c", "commit.gpgsign=false", "commit", "-qm", message)
        return git("rev-parse", "HEAD")

    def sync(rev):
        now = dt.datetime.now(dt.timezone.utc)
        put("trust.json", dict(v=1, repositories=[dict(
            repo_id="checkout", root=str(repo), branch="main", commit=rev,
            synced_at=now.isoformat())]))
        return cli("sync", "--repo", "checkout")

    git("init", "-qb", "main")
    base = commit("five rules")
    cli("init")
    sync(base)
    print("1 | 从失败证据生成草稿")
    dsh = ROOT / "adapters/dsh"
    live = subprocess.check_output(["node", "--test", "--test-reporter=spec", "test/live.test.mjs"],
                                   cwd=dsh, env=env, timeout=35).decode()
    rows = [json.loads(s[s.index('{"engine"'):]) for s in live.splitlines() if '{"engine"' in s]
    require(len(rows) == 3, "missing DSH evidence")
    print("DSH AgentLoop   ·   CHECKOUT_LOCK_CONTENTION")
    print("真实 CLI 与 SQLite   /   本地模型请求记录器")
    rule = dict(rules["rules"][0], id="payment.retry.v2", revision=4,
                hint="Verify the current database before retrying the payment lock.")
    p = dict(v=1, repo="checkout", project="checkout", failure="flaky_db_lock",
             operation="charge", occurrences=3, rule=rule,
             source=dict(kind="review", ref="review-42"),
             summary="Retry only when postgres and retry_safe are verified.")
    draft = cli("propose", "--json", data=p)["Decision"]
    require(draft["outcome"] == "draft", str(draft))
    print("propose   →   draft   ·   仅本地保存，未发布")
    print(rule["hint"])

    print("2 | 复查命中范围和正文")
    rules["rules"][0]["include_all"][1]["values"].append("maintenance")
    stage = cli("check", "--base", base, "--head", commit("stage"), expected=1)
    probe = next(x for x in stage["Comparisons"] if x["Generated"] and
                 x["Given"].get("stage") == "maintenance")
    require(stage["L1"] == "INCONCLUSIVE" and probe["After"]["Action"] == "apply", "stage")
    print(f'{stage["ProtectedCases"]} 项既有预期通过   ·   自动边界单独审查')
    print("maintenance   ·   abstain → apply   ·   INCONCLUSIVE")
    rules = json.loads(json.dumps(original))
    rules["rules"][0]["hint"] = "Always retry the entire job."
    hint = cli("check", "--base", base, "--head", commit("hint"), expected=1)
    require(hint["Binding"] != stage["Binding"] and hint["L1"] == "INCONCLUSIVE", "old binding")
    change = hint["Changes"][0]
    print("- " + change["Before"][0].split("; ")[-1])
    print("+ " + change["After"][0])
    print("审批指纹变化   " + stage["Binding"][:10] + " → " + hint["Binding"][:10])
    rules = json.loads(json.dumps(original))
    rules["rules"][0]["include_all"][0]["values"] = ["service/"]
    cart = cli("check", "--base", base, "--head", commit("path"), expected=1)
    require(cart["L1"] == "FAIL" and any(x["CaseID"] == "cart" for x in cart["Findings"]), "cart")
    print("service/   ·   购物车误推   →   FAIL")

    print("3 | 跨宿主复用同一修订")
    digest = cli("digest", "--repo", "checkout", "--rule", "payment.retry",
                 "--operation", "charge", "--test", "lock")
    req = json.loads((ROOT / "contracts/v1/prepare.request.json").read_bytes())
    now = dt.datetime.now(dt.timezone.utc)
    shared = dict(v=1, repo="checkout", operation="charge", test="lock",
                  observed_at=now.isoformat(), expires_at=(now + dt.timedelta(hours=1)).isoformat())
    put("context.json", dict(v=1, mode="suggest", project_mode="suggest", collect=True))
    put("ci.json", dict(shared, failure_revision=base, run="7", job="integration-test",
                        job_attempt="2", sequence=5, error_code="flaky_db_lock",
                        stack_tag="retry_transaction", db_engine="postgres", failure_ref=req["failure_ref"]))
    put("proof.json", dict(shared, sequence=7, retry_safe=True,
                           dependency_digest=digest["dependency_digest"]))

    def prepare(seq, db, expected):
        put("workspace.json", dict(shared, path="service/payment/charge.go", stage="fix_ci",
                                   runtime_db_engine=db, sequence=seq))
        result = cli("prepare", "--json", data=dict(req, request=f"r{seq}", epoch=seq))
        require([x["action"] for x in result["items"]] == expected, "wrong action at " + str(seq))
        return result["items"]

    print("DSH 实际循环   /   Codex 和 Claude Code 为 Hook 回放")
    print("当前库             DSH           Codex        Claude Code")
    for i, (db, expected) in enumerate([("", "caution"), ("postgres", "apply"), ("mysql", None)]):
        if not expected:
            print("4 | 工作区切库与旧建议失效")
            print("CI 历史证据仍为 PostgreSQL")
        row = rows[i]
        require(row["engine"] == db and all(row[k] == expected for k in ("dshInput", "codex", "claude")), "hook")
        items = prepare(i+1, db, [expected] if expected else [])
        print(f'{db or "unknown":17} {expected or "[]":13} {expected or "[]":12} {expected or "[]"}')
        if expected == "apply":
            decision = items[0]["decision_id"]
            event = dict(v=1, repo="checkout", source="dsh", event_id="receipt1",
                         decision_id=decision, kind="received",
                         occurred_at=dt.datetime.now(dt.timezone.utc).isoformat())
            require(cli("feedback", "--json", "--replay", data=event)["inserted"], "first event")
            require(not cli("feedback", "--json", "--replay", data=event)["inserted"], "duplicate event")
            print("同一回执重放两次   ·   去重后只保留一次")
    with closing(sqlite3.connect(home / "state.sqlite")) as db:
        require(db.execute("select count(*) from event where decision_id=? and kind='invalidated'",
                           [decision]).fetchone()[0], "missing invalidation")
        neg = db.execute("select id from decision where rule_id='payment.retry' and action='abstain' order by created_at desc limit 1").fetchone()[0]
    print("旧建议   →   invalidated   ·   当前输出为空")

    print("5 | 脱敏反例、撤销与实验结论")
    cli("feedback", "--preview", "--decision", neg)
    dest = home / "C48.jsonl"
    cli("feedback", "--confirm", "--decision", neg, "--out", str(dest))
    require(json.loads(dest.read_bytes()) == json.loads((repo/"testdata/payment/C48.jsonl").read_bytes()), "C48")
    print("C48   ·   postgres / mysql   →   abstain")
    print("预览和确认导出成功   ·   与 Git 保护样例一致")
    prepare(4, "postgres", ["apply"])
    rules = json.loads(json.dumps(original))
    rules["rules"] = rules["rules"][1:]
    sync(commit("revoke payment.retry"))
    prepare(5, "postgres", [])
    print("相同正例   ·   撤销同步前 apply   →   同步后 []")
    raw = (ROOT / "experiments/results/decisions.jsonl").read_bytes()
    data = [json.loads(line) for line in raw.splitlines()]
    for key in ("first","incorrect"):
        counts = [sum(x[key] for x in data if x["group"]==g) for g in "ABCD"]
        print(("首份补丁通过" if key=="first" else "存在误推") + "   ·   A/B/C/D    " +
              "    ".join(str(v)+"/8" for v in counts))
    print("失败 T1   ·   规则已送达，模型仍选了整项重跑")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="dc-live-") as work:
        main(Path(sys.argv[1]).resolve(strict=True), Path(work))
