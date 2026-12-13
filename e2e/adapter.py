"""Run python3 e2e/adapter.py ./weightlink-v2 after building the CLI.

Loopback only. A fake OpenAI server supplies synthetic text and token counts.
The adapter declares simulation and writes only to a disposable ledger.
No model, external service, or credentials are required.
"""

import argparse
import base64
import http.client
import json
import queue
import re
import subprocess
import tempfile
import threading
import time
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


HOST = "127.0.0.1"
MODEL = "synthetic/adapter-smoke"
MESSAGES = [{"role": "user", "content": "Exercise the synthetic SSE fixture."}]
USAGE = {"prompt_tokens": 48, "completion_tokens": 12, "total_tokens": 60,
         "prompt_tokens_details": {"cached_tokens": 8}}


def check(ok, reason):
    if not ok:
        raise RuntimeError(reason)


class FakeOpenAI(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.path != "/v1/models":
            return self.send_error(404)
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps({"object": "list", "data": [{"id": MODEL}]}).encode())

    def do_POST(self):
        size = int(self.headers.get("Content-Length", 0))
        if self.path != "/v1/chat/completions" or not 0 < size <= 4096:
            return self.send_error(400)
        req = json.loads(self.rfile.read(size))
        if (req.get("model") != MODEL or req.get("messages") != MESSAGES
                or req.get("stream") is not True
                or req.get("stream_options") != {"include_usage": True}):
            return self.send_error(400)
        self.server.calls += 1
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def event(**fields):
            obj = dict(model=MODEL, object="chat.completion.chunk", **fields)
            self.wfile.write(b"data: " + json.dumps(obj).encode() + b"\n\n")

        for delta in ({"role": "assistant", "content": "Synthetic "},
                      {"content": "response."}, {}):
            event(choices=[{"index": 0, "delta": delta,
                            "finish_reason": None if delta else "stop"}])
        event(choices=[], usage=USAGE)
        self.wfile.write(b"data: [DONE]\n\n")


def launch(stack, binary, command, pattern, *args):
    proc = subprocess.Popen([binary, command, *args], stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, encoding="utf-8")

    def stop():
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=3)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
        proc.stdout.close()

    stack.callback(stop)
    ready = queue.Queue()

    def watch():
        for line in proc.stdout:
            match = re.search(pattern, line)
            if match:
                ready.put(match.group(1))
        ready.put(None)

    threading.Thread(target=watch, daemon=True).start()
    try:
        value = ready.get(timeout=10)
    except queue.Empty:
        raise RuntimeError(command + " startup timeout") from None
    check(value, command + " exited before becoming ready")
    return value


def request(port, path, payload=None):
    conn = http.client.HTTPConnection(HOST, port, timeout=10)
    try:
        if payload is None:
            conn.request("GET", path)
        else:
            conn.request("POST", path, json.dumps(payload), {
                "Content-Type": "application/json", "X-Weightlink-Include-Receipt": "true"})
        res = conn.getresponse()
        check(res.status == 200, f"{path} returned HTTP {res.status}")
        return json.loads(res.read()), res.headers
    finally:
        conn.close()


def smoke(binary, directory, stack):
    server = stack.enter_context(ThreadingHTTPServer((HOST, 0), FakeOpenAI))
    server.calls = 0
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    ledger = directory / "synthetic.jsonl"
    relay = launch(stack, binary, "relay", r"relay (127\.0\.0\.1:\d+)", "--listen", HOST + ":0")
    origin = "http://" + relay
    pin = launch(stack, binary, "provide", r"^Provider\s+([\w-]{43})$", "--relay", origin,
                 "--name", "Synthetic adapter test", "--model", MODEL, "--stream",
                 "--test-engine", "--engine", f"http://{HOST}:{server.server_port}/v1")
    port = int(launch(stack, binary, "client", r"http://127\.0\.0\.1:(\d+)/", "--relay", origin,
                      "--listen", HOST + ":0", "--provider", pin, "--api",
                      "--include-sim", "--ledger", str(ledger)))
    deadline = time.monotonic() + 10
    while True:
        models, _ = request(port, "/v1/models")
        if models["data"]:
            break
        check(time.monotonic() < deadline, "provider did not register")
        time.sleep(0.1)
    check([(m["id"], m["owned_by"], m["simulation"]) for m in models["data"]] == [(MODEL, pin, True)],
          "unexpected model or provider")

    result, headers = request(port, "/v1/chat/completions", {
        "model": MODEL, "messages": MESSAGES, "max_tokens": 128, "stream": False})
    choice, = result["choices"]
    check(server.calls == 1 and result["model"] == MODEL and result["usage"] == USAGE
          and choice["finish_reason"] == "stop" and choice["message"]["content"] == "Synthetic response.",
          "incomplete or duplicated synthetic completion")
    encoded = headers.get("X-Weightlink-Receipt")
    check(encoded and headers.get("X-Weightlink-Provider") == pin
          and headers.get("X-Weightlink-Simulation") == "true", "missing receipt or wrong provider")
    record = json.loads(base64.urlsafe_b64decode(encoded + "==="))
    check(json.loads(ledger.read_bytes()) == record, "ledger differs from receipt header")
    receipt = record["receipt"]
    check(receipt["model"] == MODEL and receipt["provider"] == pin and receipt["signature"]
          and receipt["simulation"] is True,
          "receipt lacks provider binding")

    # Reports exclude the current whole second. Wait until the receipt is in scope.
    delay = receipt["finished"] + 1.05 - time.time()
    check(delay < 3, "unexpected receipt timestamp")
    time.sleep(max(0, delay))

    def report(path):
        return json.loads(subprocess.check_output([binary, "report", "--ledger", str(path)], timeout=10))

    audit = report(ledger)
    check(audit["duplicates"] == audit["invalid"] == audit["subset_with_external_verifier_approval"]["calls"] == 0
          and audit["provider_signed_excluding_simulation"]["calls"] == 0
          and audit["declared_simulation"] == {
              "calls": 1, "prompt_tokens": 48, "completion_tokens": 12,
              "cached_tokens_in_prompt": 8, "total_tokens": 60}, "unexpected ledger totals")
    journal_args = ["--journal", str(directory / "checks.jsonl"), "--checkpoint", str(directory / "tip.jsonl")]
    for verb in ("export", "verify"):
        subprocess.check_output([binary, "korg", verb, "--ledger", str(ledger), *journal_args], timeout=10)
    receipt["completion_tokens"] += 1
    altered = directory / "altered.jsonl"
    altered.write_text(json.dumps(record) + "\n", encoding="utf-8")
    altered.chmod(0o600)
    changed = subprocess.run([binary, "korg", "verify", "--ledger", str(altered), *journal_args],
                             capture_output=True, timeout=10)
    check(changed.returncode != 0, "changed journal accepted")
    audit = report(altered)
    check(audit["invalid"] == 1 and audit["declared_simulation"]["calls"] == 0,
          "altered token count was accepted")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, help="path to the built Weightlink v2 CLI")
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as cleanup:
        smoke(str(parser.parse_args().binary.resolve(strict=True)), Path(tmp), cleanup)
    print("PASS · synthetic loopback SSE, signed receipt, ledger, Korg journal and tamper rejection. No model ran.")
