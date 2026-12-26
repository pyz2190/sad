"""Paired offline patch experiment. Only hand-authored expressions execute."""
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import platform
import random
import re
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
SEED = 1729
MODEL_SHA = "cc324af070c2ecbfd324a30884d2f951a7ff756aba85cb811a6ec436933bb046"
TIMEOUT = 30
http = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


@contextmanager
def server(binary, model):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = str(s.getsockname()[1])
    url = "http://127.0.0.1:" + port
    cmd = [binary, "-m", model, "--host", "127.0.0.1", "--port", port, "-t", "8",
           "-c", "2048", "-np", "1", "--no-warmup", "--cache-ram", "0", "-ngl", "0"]
    proc = subprocess.Popen(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
    try:
        for _ in range(300):
            if proc.poll() is not None:
                raise RuntimeError("local model process stopped")
            try:
                with http.open(url + "/health", timeout=1):
                    break
            except OSError:
                time.sleep(.1)
        else:
            raise RuntimeError("model load error")
        yield url + "/v1/chat/completions"
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=4)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def prompt(task, fields, messages):
    notes = "\n".join(x["Action"] + " " + x["ID"] + " " + x["Text"] for x in messages)
    options = "\n".join(f"{i}: {v}" for i, v in enumerate(task["choices"]))
    return (f"Fix the Python function. {task['issue']}\n{task['code']}\n"
            f"Context: {json.dumps(fields, sort_keys=True)}\nTeam notes:\n{notes}\n"
            f"Replace the return expression. Choose the best option:\n{options}\n"
            "Respond with only its index: 0, 1 or 2.")


def ask(url, text, remaining):
    payload = dict(messages=[dict(role="user", content=text)], model="local",
                   temperature=0, seed=SEED, max_tokens=4, cache_prompt=False)
    req = urllib.request.Request(url, json.dumps(payload).encode(),
                                 headers={"Content-Type": "application/json"})
    with http.open(req, timeout=max(.01, remaining)) as res:
        data = json.load(res)
    value = data["choices"][0]["message"]["content"].strip()
    choice = int(value) if re.fullmatch("[012]", value) else None
    return choice, data["usage"]["total_tokens"]


def test(task, choice, tests):
    if choice is None:
        return False
    # Never run model text. The integer selects one of three reviewed constants.
    code = task["code"].split("return ")[0] + "return " + task["choices"][choice]
    name = code.split("(")[0].split()[1]
    script = code + "\nimport json,sys\nfor args,want in json.load(sys.stdin):\n"
    script += f"    if {name}(*args) != want: sys.exit(1)\n"
    with tempfile.TemporaryDirectory() as work:
        p = subprocess.run([sys.executable, "-I", "-c", script], cwd=work,
                           input=json.dumps(tests).encode(), timeout=3)
    if p.returncode not in (0, 1):
        raise RuntimeError("test environment")
    return p.returncode == 0


def trial(url, task, fields, notes, oracle, group):
    partition, target, tests = oracle
    pushes = [x["ID"] for x in notes if x["Action"] == "apply"]
    row = dict(id=task["id"], group=group, partition=partition, notes=notes,
               incorrect=any(x != target for x in pushes),
               missed=target is not None and target not in pushes,
               attempts=[], tokens=0, rework_ms=0, status="ok", first=False, passed=False)
    text = prompt(task, fields, notes)
    row["prompt_sha256"] = hashlib.sha256(text.encode()).hexdigest()
    start = time.perf_counter()
    retry = None
    try:
        for n in range(2):
            if n:
                retry = time.perf_counter()
                prev = row["attempts"][0]["choice"]
                text += f"\nYour previous selection {prev} failed a validation test. Reconsider."
            left = TIMEOUT - (time.perf_counter() - start)
            if left <= 0:
                raise TimeoutError
            choice, tokens = ask(url, text, left)
            passed = test(task, choice, tests)
            row["tokens"] += tokens
            row["attempts"].append(dict(choice=choice, passed=passed, tokens=tokens))
            if time.perf_counter() - start > TIMEOUT:
                raise TimeoutError
            if passed:
                row.update(passed=True, first=n == 0)
                break
    except TimeoutError:
        row["status"] = "timeout"
    except (OSError, subprocess.SubprocessError, KeyError, ValueError, RuntimeError):
        row["status"] = "environment"
    row["ms"] = round((time.perf_counter() - start) * 1000)
    if retry:
        row["rework_ms"] = round((time.perf_counter() - retry) * 1000)
    return row


def run(binary, model, renderer, folder):
    if sha(model) != MODEL_SHA:
        raise ValueError("wrong model")
    tasks = json.loads((HERE / "tasks.json").read_bytes())
    oracles = json.loads((HERE / "oracles.json").read_bytes())
    base = json.loads((ROOT / "testdata/payment/payment_valid.json").read_bytes())
    rng = random.Random(SEED)
    folder.mkdir(parents=True, exist_ok=True)
    manifest = dict(source=subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT).decode().strip(),
                    seed=SEED, model="Qwen2.5-Coder-1.5B-Instruct Q4_K_M", model_sha256=MODEL_SHA,
                    llama_server_sha256=sha(binary), host="llama.cpp b7723 CPU, 8 threads",
                    platform=platform.platform(), python=platform.python_version(), seconds=TIMEOUT,
                    cost="total prompt + completion tokens, both attempts", max_tokens=4,
                    temperature=0, budget=800, top_k=3, cache=False,
                    files={str(p.relative_to(ROOT).as_posix()): sha(p) for p in [
                        HERE / "tasks.json", HERE / "oracles.json", HERE / "context/main.go",
                        HERE / "run.py", ROOT / "testdata/checkout/fixture/.devcontext/rules.json",
                        ROOT / "testdata/payment/payment_valid.json"]})
    def line(f, obj):
        print(json.dumps(obj, ensure_ascii=False, separators=(",", ":")), file=f, flush=True)
    with (folder / "cases.jsonl").open("x", encoding="utf8") as cases, \
            (folder / "decisions.jsonl").open("x", encoding="utf8") as results:
        for task in tasks:
            fields = dict(base, **task["given"])
            treatments = json.loads(subprocess.check_output(
                [renderer], input=json.dumps(fields).encode(), cwd=ROOT))
            order = list("ABCD")
            rng.shuffle(order)
            line(cases, dict(task=task, fields=fields, order=order, oracle=oracles[task["id"]]))
            for group in order:
                with server(binary, model) as url:
                    r = trial(url, task, fields, treatments[group], oracles[task["id"]], group)
                line(results, r)
                print(task["id"], group, r["status"], r["first"], r["tokens"], flush=True)
    for name in ("cases.jsonl", "decisions.jsonl"):
        manifest["files"][name] = sha(folder / name)
    (folder / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf8")


if __name__ == "__main__":
    run(*(Path(p).resolve() for p in sys.argv[1:]))
