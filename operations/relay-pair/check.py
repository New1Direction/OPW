"""Check two WSS origins from a client host. Distinct labels cannot prove host independence."""
import argparse
import http.client
import json
from pathlib import Path
import re
import subprocess as sp
import sys

ROOT = Path(__file__).resolve().parents[2]
CLI = ROOT / "bin" / ("weightlink-v2-linux-amd64" if sys.platform.startswith("linux") else "weightlink-v2")
LABEL = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?")


def fetch(host, path):
    # HTTPSConnection uses the system trust store, with no proxy or redirect handling.
    conn = http.client.HTTPSConnection(host, timeout=10)
    try:
        conn.request("GET", path, headers={"Cache-Control": "no-cache"})
        response = conn.getresponse()
        if response.status != 200:
            raise ValueError(f"{path} returned HTTP {response.status}")
        body = response.read(4097)
        if len(body) > 4096:
            raise ValueError(f"oversized {path} response")
        return body.decode("utf-8").strip()
    finally:
        conn.close()


def inspect(origin):
    host = origin[6:]
    health = json.loads(fetch(host, "/healthz"))
    if (not isinstance(health, dict) or health.get("service") != "weightlink"
            or health.get("protocol") != "weightlink.h2.v2"
            or type(health.get("policy_required")) is not bool):
        raise ValueError("invalid Weightlink health response")
    name = fetch(host, "/relay-id")
    if not LABEL.fullmatch(name):
        raise ValueError("invalid relay ID")
    result = sp.run([str(CLI), "list", "--relay", origin, "--include-sim"],
                    stdout=sp.PIPE, timeout=15, check=True)
    rows = json.loads(result.stdout)
    if not isinstance(rows, list):
        raise ValueError("invalid directory response")
    return name, health["policy_required"], len(rows)


def check(origins, probe=False):
    if len(set(origins)) != 2:
        raise ValueError("supply two distinct origins")
    for origin in origins:
        host = origin[6:]
        if (not origin.startswith("wss://") or len(host) > 253 or "." not in host
                or host.split(".")[-1].isdigit() or not all(LABEL.fullmatch(x) for x in host.split("."))):
            raise ValueError("expected wss://lowercase.dns.name on port 443 without a path")
    names, modes = set(), set()
    for origin in origins:
        try:
            name, gated, count = inspect(origin)
        except (ValueError, OSError, sp.SubprocessError, http.client.HTTPException) as exc:
            raise ValueError(f"{origin} failed check ({exc})") from exc
        print(f"{origin}  id={name}  policy_required={gated}  listings_including_sim={count}", flush=True)
        names.add(name)
        modes.add(gated)
    if len(names) != 2:
        raise ValueError("both origins reported the same relay ID")
    if len(modes) != 1:
        raise ValueError("inconsistent relay admission modes")
    if probe:
        if True in modes:
            raise ValueError("a gated directory cannot accept a simulated worker")
        # probe.py pins one fresh provider, validates both signed answers and stops it.
        sp.run([sys.executable, "-B", str(ROOT / "scripts" / "probe.py"), *origins], check=True)
    print("PASS · HTTPS health and WSS directories" + (" and signed synthetic replies" if probe else ""))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("origin", nargs=2, metavar="wss://host")
    parser.add_argument("--probe", action="store_true",
                        help="briefly register a disposable simulator and verify one reply on each open relay")
    args = parser.parse_args()
    try:
        check(args.origin, args.probe)
    except (OSError, ValueError, sp.SubprocessError) as error:
        sys.exit(f"FAIL · {error}")
