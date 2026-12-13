"""Validate the static IPFS catalog. Only registry metadata is read.

--online fetches the pinned index, file table and JSON manifests. --cache
reads an existing local copy of the same pins/ tree. Either can regenerate
the reviewed catalog with --write. Neither downloads IPFS blocks or models.
UnixFS CIDs identify DAG roots. Registry agreement is not a transfer test.
"""
import argparse
import base64
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
import csv
import hashlib
import http.client
import json
from pathlib import Path
import re
import sys
import time

DOCS = Path(__file__).resolve().parents[1] / "docs"
PINS = DOCS / "ipfs.json"
REV = "9f785a1f8e05595afb31355590e784da61d1c5ec"
INDEX = "7fdc5454ce27f86c7b9c5ec9b8b96cd532e0a4c097a999a12ebc8f14a3fa3eb0"
TABLE = "085c918b8c21dc9a8b458e0da4f170d08b72750a7993017b932f77653bd21d67"
SNAPSHOT = "6eaed494937b7cbbb05ff8d39a5fe6a0159b9157720d472301229a5f45631155"
LIMIT = 2**21


def require(ok, message):
    if not ok:
        raise ValueError(message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def raw_cid(digest):
    # CIDv1, raw codec, SHA2-256 multihash, unpadded base32.
    binary = bytes.fromhex("01551220" + digest)
    return "b" + base64.b32encode(binary).decode("ascii").lower().rstrip("=")


def fetch(path):
    for attempt in range(3):
        conn = http.client.HTTPSConnection("raw.githubusercontent.com", timeout=20)
        try:
            conn.request("GET", f"/6529-Collections/6529-ai/{REV}/pins/{path}")
            response = conn.getresponse()
            if response.status == 200:
                return response.read(LIMIT + 1)
            require(response.status in (429, 500, 502, 503, 504), f"{path} HTTP {response.status}")
        except (OSError, http.client.HTTPException):
            if attempt == 2:
                raise
        finally:
            conn.close()
        time.sleep(2**attempt)
    raise ValueError(f"{path} unavailable after retries")


def metadata(cache, path, expected):
    raw = (cache / path).read_bytes() if cache else fetch(path)
    require(len(raw) <= LIMIT and sha(raw) == expected, f"{path} digest mismatch")
    return raw


def folder_table(raw):
    # A flat TSV directory can contain several separately indexed builds.
    # Match directories by CID. Registry and TSV slugs are not interchangeable.
    rows = csv.reader(raw.decode("utf-8").splitlines(), delimiter="\t")
    require(next(rows, None) == ["model", "file", "cid", "sha256", "bytes"], "invalid TSV header")
    groups, folders = defaultdict(dict), {}
    for group, path, cid, digest, size in rows:
        if path == "(directory)":
            require(cid not in folders, f"duplicate directory {group}")
            folders[cid] = groups[group]
        else:
            require(path not in groups[group], f"duplicate path {group}/{path}")
            groups[group][path] = (cid, digest, int(size))
    return folders


def convert(entry, raw, folder):
    name, cid = entry["name"], entry["filesCid"]
    require(entry["manifestCid"] == raw_cid(sha(raw)), f"{name} manifest CID mismatch")
    require(re.fullmatch(r"bafybei[a-z2-7]{52}", cid), f"{name} bad directory CID")
    manifest = json.loads(raw)
    lic, files = manifest["license"], manifest["files"]
    require(entry["kind"] == "model" and entry["cidProfile"] == 2 and
            manifest["schema"] == "6529.ai.manifest.v2", f"{name} unsupported registry schema")
    require(all(entry[k] == manifest[k] for k in ("inputs", "outputs", "engines")),
            f"{name} runtime mismatch")
    require(lic["class"] in ("permissive", "conditional") and lic["class"] == entry["licenseClass"]
            and lic["conditions"]["bits"] == entry["conditions"], f"{name} license mismatch")
    conditional = lic["class"] == "conditional"
    require(conditional or entry["conditions"] == 1, f"{name} unreviewed conditions")
    if "textSha256" in lic:
        require(lic["textCid"] == raw_cid(lic["textSha256"]) and any(
            f["role"] == "license" and f["sha256"] == lic["textSha256"] and
            f["cid"] == lic["textCid"] for f in files), f"{name} license file mismatch")
    require(any(f["role"] == "weights" for f in files), f"{name} missing weights")
    require(sum(f["bytes"] for f in files) == entry["totalBytes"], f"{name} size mismatch")
    require(len({f["path"] for f in files}) == len(files), f"{name} duplicate path")
    for f in files:
        path, digest = f["path"], f["sha256"]
        require(re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_. -]*", path), f"{name} unsafe filename")
        require(re.fullmatch("[0-9a-f]{64}", digest) and type(f["bytes"]) is int and f["bytes"] > 0,
                f"{name}/{path} invalid file metadata")
        require(re.fullmatch("bafybei[a-z2-7]{52}", f["cid"]) or f["cid"] == raw_cid(digest),
                f"{name}/{path} invalid file CID")
        require(folder.get(path) == (f["cid"], digest, f["bytes"]), f"{name}/{path} TSV mismatch")
        if "source" in f:
            src = f["source"]
            require(src["host"] == "huggingface.co" and re.fullmatch(r"[\w.-]+/[\w.-]+", src["repo"], re.ASCII)
                    and re.fullmatch("[a-f0-9]{40}", src["revision"]), f"{name} unexpected origin")
    # Conversions may have no weight-level source. Prefer the model card then.
    repo = next((f["source"]["repo"] for role in ("weights", "model-card", "config", "license")
                 for f in files if f["role"] == role and "source" in f), "")
    item = {
        "name": name, "title": manifest["name"],
        "publisher": manifest.get("publisher") or repo.partition("/")[0],
        "format": manifest["format"], "quant": manifest.get("quantization", ""),
        "inputs": entry["inputs"], "outputs": entry["outputs"], "engines": entry["engines"],
        "license": lic.get("name") or lic["spdx"], "licenseUrl": lic.get("url", ""),
        "conditional": conditional, "summary": lic["conditions"]["summary"], "repo": repo,
        "size": entry["totalBytes"], "code": manifest["runtime"]["requiresModelCode"],
        "manifestBytes": len(raw), "folderBytes": sum(row[2] for row in folder.values()),
    }
    keys = ["path", "role", "bytes", "sha256"]
    if conditional:
        # Verify a user-supplied pair without publishing its CIDs in the catalog.
        item["pairHash"] = sha((cid + "\n" + entry["manifestCid"]).encode("ascii"))
    else:
        item.update(folder=cid, manifest=entry["manifestCid"])
        keys.append("cid")
    item["files"] = [{key: f[key] for key in keys} for f in files]
    return item


def generate(cache):
    index = json.loads(metadata(cache, "registry/index.json", INDEX))
    require(index["schema"] == "6529.ai.registry-index.v1", "unsupported index")
    folders = folder_table(metadata(cache, "ipfs.tsv", TABLE))
    rows = index["models"]
    require(len({e["name"] for e in rows}) == len(rows) == 297, "unexpected registry size")

    def read(entry):
        name = entry["name"]
        require(re.fullmatch(r"[a-z0-9][a-z0-9_.-]*", name), "invalid registry slug")
        raw = metadata(cache, f"registry/manifests/{name}.json", entry["manifestSha256"])
        return convert(entry, raw, folders[entry["filesCid"]])

    with ThreadPoolExecutor(max_workers=5) as pool:
        items = list(pool.map(read, rows))
    covered, classes = defaultdict(set), defaultdict(set)
    for entry, item in zip(rows, items):
        cid = entry["filesCid"]
        covered[cid].update(f["path"] for f in item["files"])
        classes[cid].add(item["conditional"])
    for cid, paths in covered.items():
        require(set(folders[cid]) == paths, "folder contains unlisted files")
        require(len(classes[cid]) == 1, "folder mixes license classes")
    return ("[\n" + ",\n".join(json.dumps(item, separators=(",", ":")) for item in items)
            + "\n]\n").encode("ascii")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group()
    source.add_argument("--online", action="store_true", help="check pinned 6529 registry metadata")
    source.add_argument("--cache", type=Path, help="verify a local copy of the pinned pins/ directory")
    parser.add_argument("--write", action="store_true", help="regenerate docs/ipfs.json")
    args = parser.parse_args()
    if args.write and not (args.online or args.cache):
        parser.error("--write requires --online or --cache")
    raw = generate(args.cache) if args.online or args.cache else PINS.read_bytes()
    require(sha(raw) == SNAPSHOT, f"unexpected IPFS snapshot {sha(raw)}")
    items = json.loads(raw)
    public = [i for i in items if not i["conditional"]]
    require(len(public) == 269 and len(items) == 297, "unexpected license distribution")
    for item in items:
        if item["conditional"]:
            require(not re.search(r"baf(?:krei|ybei)[a-z2-7]{52}", json.dumps(item)),
                    "conditional entry exposed a CID")
    sri = "sha256-" + base64.b64encode(hashlib.sha256(raw).digest()).decode("ascii")
    if args.write:
        PINS.write_bytes(raw)
        print(f"Use {sri} in docs/ipfs.js")
    else:
        require(PINS.read_bytes() == raw, "local snapshot differs from registry")
        module = (DOCS / "ipfs.js").read_text(encoding="utf-8")
        require(sri in module and REV in module, f"check docs/ipfs.js registry revision and integrity {sri}")
    mode = "online" if args.online else "cache" if args.cache else "offline"
    print(f"{len(items)} IPFS entries passed, {len(public)} public and {len(items)-len(public)} conditional ({mode})")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, http.client.HTTPException) as err:
        sys.exit(f"IPFS check failed ({err})")
