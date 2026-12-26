"""Verify the frozen inputs and aggregate paired raw decisions."""
import hashlib
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parent.parent


def summarize(folder):
    meta = json.loads((folder / "manifest.json").read_bytes())
    for name, expected in meta["files"].items():
        source = (ROOT if "/" in name else folder) / name
        if hashlib.sha256(source.read_bytes()).hexdigest() != expected:
            raise ValueError(f"digest mismatch for {name}")
    def read(name):
        return [json.loads(line) for line in (folder / name).read_bytes().splitlines()]
    cases = read("cases.jsonl")
    rows = read("decisions.jsonl")
    if len(cases) != 8 or len(rows) != len(cases) * 4:
        raise ValueError("incomplete experiment")
    table = {(r["id"], r["group"]): r for r in rows}
    for c in cases:
        key = c["task"]["id"]
        if sorted(c["order"]) != list("ABCD") or [x["group"] for x in rows if x["id"] == key] != c["order"]:
            raise ValueError("invalid treatment order")
        for group in "ABCD":
            r = table[key, group]
            expected = c["oracle"][1]
            applied = {n["ID"] for n in r["notes"] if n["Action"] == "apply"}
            if (r["partition"] != c["oracle"][0] or
                    r["incorrect"] != bool(applied - {expected}) or
                    r["missed"] != bool(expected and expected not in applied)):
                raise ValueError("inconsistent recommendation label")
    def rate(xs, test):
        return f"{sum(bool(test(x)) for x in xs)}/{len(xs)}" if xs else "无样本"

    lines = ["# 八题配对实验", "",
             "同一任务四次独立启动模型。每次从三条预写表达式选一条，真实执行隐藏测试，首轮失败允许再选一次。", "",
             "|组|首份通过|最终通过|误推|未知误推|漏推|较 A 退步|总 Token|较 A 多用|总耗时 s|返工 min|无效回答|超时|环境损坏|",
             "|---|" + "---:|" * 13]
    for g in "ABCD":
        group = [r for r in rows if r["group"] == g]
        ok = [r for r in group if r["status"] != "environment"]
        paired = [r for r in ok if table[r["id"],"A"]["status"] != "environment"]
        wins = [r for r in paired if table[r["id"],"A"]["first"]]
        attempts = [a for r in ok for a in r["attempts"]]
        data = [g, rate(ok, lambda r:r["first"]), rate(ok, lambda r:r["passed"]),
                rate(ok, lambda r:r["incorrect"]),
                rate([r for r in ok if r["partition"] == "unknown"], lambda r:r["incorrect"]),
                rate([r for r in ok if r["partition"] == "applicable"], lambda r:r["missed"]),
                rate(wins, lambda r:not r["first"]), sum(r["tokens"] for r in ok),
                sum(r["tokens"] - table[r["id"],"A"]["tokens"] for r in paired),
                round(sum(r["ms"] for r in ok)/1000,2), round(sum(r["rework_ms"] for r in ok)/60000,3),
                rate(attempts,lambda a:a["choice"] is None),
                rate(ok,lambda r:r["status"]=="timeout"), len(group)-len(ok)]
        lines.append("|" + "|".join(map(str,data)) + "|")
    lines += ["", "表中误推指至少交付一条不适用的正文，询问缺失事实不算。退步分母为 A 首份通过且本组有效的同题。漏推只计有目标规则的题。环境损坏剔除，超时计失败。耗时含推理和测试，不含模型装载，返工只计第二次尝试。人工审查时间无样本。",
              "", "## 逐题首份补丁", "", "单元格依次为选项、结果和该题总 Token。选项从 0 开始。", "",
              "|题|分区|执行顺序|A 原生|B 静态|C 词法|D 事实与策略|", "|---|---|---|---|---|---|---|"]
    for c in cases:
        key = c["task"]["id"]
        row = [key,c["oracle"][0]," → ".join(c["order"])]
        for group in "ABCD":
            r = table[key,group]
            choice = r["attempts"][0]["choice"] if r["attempts"] else "缺失"
            state = ("通过" if r["first"] else "失败") if r["status"]=="ok" else r["status"]
            row.append(f"{choice} {state} / {r['tokens']}")
        lines.append("|"+"|".join(row)+"|")
    return "\n".join(lines)+"\n"


if __name__ == "__main__":
    print(summarize(Path(sys.argv[1])), end="")
