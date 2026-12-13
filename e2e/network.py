"""Start an installed client pinned to a test provider. Only for local tests."""
from contextlib import ExitStack
import argparse
import http.client
import json
from pathlib import Path
import signal
import threading
import time
from adapter import HOST, launch, check

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("binary", type=Path)
parser.add_argument("--compose", action="store_true", help="use the isolated llm-d fixture")
parser.add_argument("--port", type=int, default=18988)
args = parser.parse_args()
binary = str(args.binary.resolve(strict=True))

with ExitStack() as cleanup:
    if args.compose:
        deadline = time.monotonic() + 20
        while True:
            upstream = http.client.HTTPConnection(HOST, 18000, timeout=2)
            try:
                upstream.request("GET", "/v1/models")
                response = upstream.getresponse()
                if response.status == 200:
                    check(any(m["id"] == "sim/echo-v2" for m in json.loads(response.read())["data"]),
                          "unexpected simulator at 127.0.0.1:18000")
                    break
            except OSError:
                pass
            finally:
                upstream.close()
            check(time.monotonic() < deadline, "start the Compose simulator first")
            time.sleep(.2)
    relays = []
    for i in range(2):
        relay = launch(cleanup, binary, "relay", r"relay (127\.0\.0\.1:\d+)", "--listen", HOST + ":0")
        relays.extend(("--relay", "http://" + relay))
    flags = ["--test-engine", "--stream", "--model", "sim/echo-v2", "--engine",
             "http://127.0.0.1:18000/v1"] if args.compose else ["--sim"]
    pin = launch(cleanup, binary, "provide", r"^Provider\s+([\w-]{43})$",
                 "--name", "Test provider", *flags, *relays)
    port = launch(cleanup, binary, "client", r"http://127\.0\.0\.1:(\d+)/",
                  "--listen", f"{HOST}:{args.port}", "--provider", pin, "--include-sim", *relays)
    print(f"Test only · http://{HOST}:{port}/", flush=True)
    stop = threading.Event()
    for s in (signal.SIGINT, signal.SIGTERM):
        signal.signal(s, lambda *_: stop.set())
    stop.wait()
