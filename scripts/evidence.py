"""Collect CPU and remote GPU evidence inside an enrolled Linux guest.

This is a collector only. Never install verifier signing keys in this guest.
"""
import argparse
import base64
import json
import os
import re
import stat
import subprocess
import sys
from pathlib import Path

BIN = Path(__file__).resolve().parent.parent / "bin"
MAX = 1 << 20
def unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate field")
    return obj

def token32(s):
    if not isinstance(s, str) or not re.fullmatch(r"[A-Za-z0-9_-]{43}",s):
        raise ValueError("invalid commitment")
    value = base64.urlsafe_b64decode(s+"=")
    if len(value) != 32 or base64.urlsafe_b64encode(value).decode()[:-1] != s:
        raise ValueError("noncanonical value")
    return value

def detached(data):
    if len(data) > MAX:
        raise ValueError("oversized result")
    obj = json.loads(data, object_pairs_hook=unique)
    if type(obj) is not dict or type(obj.get("result_code")) is not int or obj["result_code"] != 0:
        raise ValueError("remote appraisal failed")
    eat = obj.get("detached_eat")
    if (type(eat) is not list or len(eat) != 2 or type(eat[0]) is not list or len(eat[0]) != 2
            or eat[0][0] != "JWT" or type(eat[1]) is not dict or not 1 <= len(eat[1]) <= 16
            or set(eat[1]) != {"GPU-"+str(i) for i in range(len(eat[1]))}):
        raise ValueError("unexpected detached token profile")
    for jwt in [eat[0][1], *eat[1].values()]:
        if not isinstance(jwt, str) or not re.fullmatch(r"[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+",jwt):
            raise ValueError("malformed token")
    return json.dumps(eat, separators=(",",":")).encode()+b"\n"

def run(argv,remote=False):
    env = {"PATH":"/usr/bin:/bin","LANG":"C"}
    if remote:
        env["NV_ATTESTATION_SERVICE_KEY"]=os.environ["NV_ATTESTATION_SERVICE_KEY"]
    # Do not forward NVIDIA credentials to other tools or echo vendor logs.
    p = subprocess.run(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                       env=env, timeout=60, check=True)
    if len(p.stdout) > MAX:
        raise ValueError("oversized result")
    return p.stdout

def save(path,data):
    with open(path,'xb') as out:
        out.write(data)
        out.flush()
        os.fsync(out.fileno())

def collect(a):
    if not a.run_nras or not sys.platform.startswith("linux") or not os.environ.get("NV_ATTESTATION_SERVICE_KEY"):
        raise ValueError("requires Linux, explicit NRAS opt-in and service key")
    os.umask(0o077)
    token32(a.challenge)
    tool=Path(a.nvattest)
    if not tool.is_absolute() or not tool.is_file() or tool.stat().st_mode & (stat.S_IWGRP | stat.S_IWOTH):
        raise ValueError("choose a trusted installation")
    out=Path(a.out).absolute()
    out.mkdir(mode=0o700, exist_ok=False)
    binding=run([BIN/"weightlink-v2-linux-amd64","binding","--policy",a.policy,"--socket",a.socket,
                 "--challenge",a.challenge])
    b=json.loads(binding,object_pairs_hook=unique)
    if b["challenge"]!=a.challenge:
        raise ValueError("wrong challenge")
    nonce=token32(b["commitment_sha256"]).hex()
    save(out/"binding.json",binding)
    returned=run([BIN/"collect-linux-amd64","--binding",out/"binding.json","--challenge",a.challenge,
                  "--report",out/"report.bin"]).decode().strip()
    if returned != nonce or (out/"report.bin").stat().st_size != 1184:
        raise ValueError("inconsistent CPU evidence")
    raw=run([tool,"attest","--device","gpu","--verifier","remote","--gpu-evidence-source","nvml",
             "--nras-url","https://nras.attestation.nvidia.com","--nonce",nonce,"--format","json"],True)
    save(out/"nras.json",detached(raw))
    print("Collected evidence only. Transfer the three files to the independent verifier.")

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    for field in ("challenge","policy","socket","nvattest","out"):
        p.add_argument("--"+field,required=True)
    p.add_argument("--run-nras",action="store_true",help="send device evidence to NVIDIA for appraisal")
    try:
        collect(p.parse_args())
    except (ValueError,KeyError,TypeError,OSError,subprocess.SubprocessError):
        sys.exit("Collection failed. Discard any partial evidence. Check guest, policy, tool, key and challenge.")
