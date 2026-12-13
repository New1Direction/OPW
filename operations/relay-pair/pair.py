"""Build offline or install on two existing dedicated Debian x86-64 hosts.

No cloud API, account, DNS write or VM creation. SSH needs --preflight or --apply.
"""
import argparse
import hashlib
import io
from pathlib import Path
import re
import ssl
import subprocess
import sys
import tarfile
import urllib.request

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
VERSION = "2.11.9"
ASSET = f"caddy_{VERSION}_linux_amd64.tar.gz"
URL = f"https://github.com/caddyserver/caddy/releases/download/v{VERSION}/{ASSET}"
CADDY_SHA = "5b8cb7faf8726a2028ad96a66e54e6e81e8f361bc6175e5d22bbd997cc5177fb"
BINARY = "bin/weightlink-v2-linux-amd64"
LABEL = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?")
ID = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}")

def names(a,b):
    if a==b:
        raise ValueError("choose different relay names")
    for host in (a,b):
        if (len(host)>253 or "." not in host or host.split(".")[-1].isdigit()
                or not all(LABEL.fullmatch(item) for item in host.split("."))):
            raise ValueError("use distinct lowercase DNS names without ports, paths or schemes")
    return (a,b)

def sha(data):
    return hashlib.sha256(data).hexdigest()

def load_files(archive):
    if sha(archive)!=CADDY_SHA:
        raise ValueError("Caddy archive digest mismatch")
    with tarfile.open(fileobj=io.BytesIO(archive),mode="r:gz") as tg:
        files={"caddy":tg.extractfile("caddy").read(), "CADDY-LICENSE":tg.extractfile("LICENSE").read()}
    for item in ("weightlink-relay.service","weightlink-edge.service","install.sh"):
        files[item]=(HERE/item).read_bytes()
    files["THIRD_PARTY.txt"]=(ROOT/"THIRD_PARTY.txt").read_bytes()
    files["weightlink"]=(ROOT/BINARY).read_bytes()
    if sha(files["weightlink"])+"  "+BINARY not in (ROOT/"SHA256SUMS").read_text().splitlines():
        raise ValueError("Linux relay checksum mismatch")
    return files

def render(host,role):
    return (HERE/"Caddyfile.template").read_text().replace("HOSTNAME",host).replace("RELAY_ID",role).encode()

def package(shared,host,role):
    files=dict(shared,Caddyfile=render(host,role))
    files["SHA256SUMS"]="".join(f"{sha(files[k])}  {k}\n" for k in sorted(files)).encode()
    buf=io.BytesIO()
    with tarfile.open(fileobj=buf,mode="w") as tar:
        for name,data in sorted(files.items()):
            item=tarfile.TarInfo(name)
            item.size=len(data)
            item.mode=0o755 if name in ("weightlink","caddy","install.sh") else 0o644
            tar.addfile(item,io.BytesIO(data))
    return buf.getvalue()

# No secrets or account details are copied. A hash distinguishes VM installs.
PREFLIGHT = r"""
set -eu
test "$(uname -m)" = x86_64
test -s /etc/machine-id
test -d /run/systemd/system
test -d /opt
for cmd in python3 tar ss sha256sum systemctl install cmp; do command -v "$cmd" >/dev/null; done
if [ "$(id -u)" != 0 ]; then sudo -n true; fi
if [ ! -e /opt/weightlink-relay ]; then
    ports=$(ss -H -ltn 'sport = :80 or sport = :443 or sport = :18981')
    if [ -n "$ports" ]; then echo 'Required port in use.' >&2; exit 1; fi
fi
sha256sum /etc/machine-id | cut -d' ' -f1
"""

def remote(alias,config,command,data=None):
    if not ID.fullmatch(alias):
        raise ValueError("provide a simple SSH host alias")
    args=["ssh","-T"]
    if config:
        args.extend(["-F",str(config)])
    args+=["-o","BatchMode=yes","-o","StrictHostKeyChecking=yes","-o","ClearAllForwardings=yes",
           "-o","ForwardAgent=no","-o","ConnectTimeout=12",alias,command]
    return subprocess.run(args,input=data or b"",stdout=subprocess.PIPE,check=True,timeout=240).stdout.decode().strip()

def preflight(aliases,config):
    if aliases[0]==aliases[1] or not all(ID.fullmatch(x) for x in aliases):
        raise ValueError("choose two distinct SSH aliases")
    ids=[remote(alias,config,PREFLIGHT) for alias in aliases]
    if len(set(ids))<2 or any(not re.fullmatch("[0-9a-f]{64}",x) for x in ids):
        raise ValueError("duplicate or unreadable machine identity")
    print("Preflight passed for two OS identities. Check separate failure domains independently.", flush=True)

def install(alias,config,bundle):
    # The hash is computed locally from the exact bytes streamed over pinned SSH.
    command=r"""
set -eu
elevate=''
if [ "$(id -u)" != 0 ]; then elevate='sudo -n'; fi
$elevate /bin/bash -ec '
umask 077
dir=$(mktemp -d /var/tmp/weightlink-install.XXXXXXXX)
trap "rm -rf -- \"$dir\"" EXIT
cd "$dir"
cat > release.tar
echo "DIGEST  release.tar" | sha256sum -c - >/dev/null
tar --no-same-owner -xf release.tar
/bin/bash ./install.sh
'
"""
    print(remote(alias,config,command.replace("DIGEST",sha(bundle)),bundle),flush=True)

def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("host",nargs=2,metavar="dns.name")
    p.add_argument("--ssh",nargs=2,metavar=("ALIAS_A","ALIAS_B"))
    p.add_argument("--ssh-config",type=Path)
    actions=p.add_mutually_exclusive_group(required=True)
    actions.add_argument("--output",type=Path,help="write two private tar files to a new local directory")
    actions.add_argument("--preflight",action="store_true",help="read-only SSH inventory checks")
    actions.add_argument("--apply",action="store_true",help="install boot services on the two specified hosts")
    source=p.add_mutually_exclusive_group()
    source.add_argument("--caddy-archive",type=Path)
    source.add_argument("--fetch-caddy",action="store_true",help="fetch the pinned Caddy release asset from GitHub")
    a=p.parse_args()
    hosts=names(*a.host)
    if a.output and (a.ssh or a.ssh_config):
        p.error("offline packaging takes no SSH settings")
    if not a.output and not a.ssh:
        p.error("supply two --ssh aliases")
    if a.preflight:
        preflight(a.ssh,a.ssh_config)
        return
    if a.fetch_caddy:
        with urllib.request.urlopen(URL,context=ssl.create_default_context(),timeout=60) as response:
            archive=response.read(40<<20)
    elif a.caddy_archive:
        archive=a.caddy_archive.read_bytes()
    else:
        p.error("choose --caddy-archive or --fetch-caddy")
    files=load_files(archive)
    if a.output:
        a.output.mkdir(mode=0o700,exist_ok=False)
    else:
        preflight(a.ssh,a.ssh_config)
    for i,role in enumerate(("relay-a","relay-b")):
        bundle=package(files,hosts[i],role)
        print(role,hosts[i],sha(bundle),flush=True)
        if a.output:
            (a.output/(role+".tar")).write_bytes(bundle)
        else:
            install(a.ssh[i],a.ssh_config,bundle)
    if a.apply:
        print("Check TLS, directory listings and signed calls with check.py before announcing either address.")

if __name__=="__main__":
    try:
        main()
    except subprocess.CalledProcessError as e:
        sys.exit(f"SSH failed with code {e.returncode}. Inspect both hosts before retrying.")
    except (OSError,ValueError,tarfile.TarError,subprocess.TimeoutExpired) as e:
        sys.exit(f"Pair preparation failed: {e}")
