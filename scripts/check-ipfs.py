"""Check docs/ipfs.json offline, or compare with 6529's published metadata.

Use --online --write to regenerate the reviewed snapshot. No gateway calls
or model downloads. Large UnixFS CIDs identify DAG roots, so we cross-check
those IDs against the published file table. Confirm the actual GGUF SHA-256
after download. A successful check does not imply live peer availability.
"""
import argparse
import base64
import csv
import hashlib
import http.client
import json
import re
import sys
from pathlib import Path

DOCS = Path(__file__).resolve().parents[1] / "docs"
PINS = DOCS / "ipfs.json"
REV = "9f785a1f8e05595afb31355590e784da61d1c5ec"
# Explicitly reviewed public bundles at https://6529.io/ai/models/pinned.
# Keep the revision used for manifest links in sync when updating this list.
BUNDLES = {
    "smollm2-360m": "smollm2-360m",
    "qwen2-5-coder-1-5b": "qwen2.5-coder-1.5b",
    "gemma-4-12b": "gemma-4-12b",
    "granite-4-2-8b": "granite-4.2-8b",
    "gemma-4-26b": "gemma-4-26b-a4b",
}
# Bind the offline check to the reviewed mapping, including the exact CIDs.
SNAPSHOT = "680c2e995c73b83a3e46588521e799ef6660caadcd688988ce2c1989f8342aca"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def metadata(path):
    conn = http.client.HTTPSConnection("raw.githubusercontent.com", timeout=20)
    try:
        conn.request("GET", f"/6529-Collections/6529-ai/{REV}/pins/{path}")
        response = conn.getresponse()
        require(response.status == 200, f"{path} HTTP {response.status}")
        data = response.read(2**21 + 1)
        require(len(data) <= 2**21, f"{path} too large")
        return data
    finally:
        conn.close()


def raw_cid(digest):
    # CIDv1, raw codec, SHA2-256 multihash, unpadded base32.
    binary = bytes.fromhex("01551220" + digest)
    return "b" + base64.b32encode(binary).decode("ascii").lower().rstrip("=")


def generate(models):
    index = json.loads(metadata("registry/index.json"))["models"]
    table = list(csv.reader(metadata("ipfs.tsv").decode("utf-8").splitlines(), delimiter="\t"))
    pins = []
    for slug, name in BUNDLES.items():
        model = models[slug]
        entry, = (row for row in index if row["name"] == name)
        raw = metadata(f"registry/manifests/{name}.json")
        digest = hashlib.sha256(raw).hexdigest()
        require(entry["manifestSha256"] == digest and entry["manifestCid"] == raw_cid(digest),
                f"{name} manifest hash or CID mismatch")
        manifest = json.loads(raw)
        files, lic = manifest["files"], manifest["license"]
        require(manifest["schema"] == "6529.ai.manifest.v2" and manifest["format"] == "GGUF"
                and entry["kind"] == "model" and entry["cidProfile"] == 2, f"{name} format mismatch")
        require(entry["licenseClass"] == lic["class"] == "permissive" and lic["spdx"] == "Apache-2.0"
                and entry["conditions"] == lic["conditions"]["bits"] == 1, f"{name} license changed")
        notice, = (f for f in files if f["role"] == "license")
        require(notice["sha256"] == lic["textSha256"]
                and notice["cid"] == lic["textCid"] == raw_cid(notice["sha256"]),
                f"{name} missing matching license")
        require(sum(f["bytes"] for f in files) == entry["totalBytes"], f"{name} folder size mismatch")
        rows = [[name, f["path"], f["cid"], f["sha256"], str(f["bytes"])] for f in files]
        rows.append([name, "(directory)", entry["filesCid"], "", ""])
        require(sorted(rows) == sorted(r for r in table if r and r[0] == name),
                f"{name} file table mismatch")
        weight, = (f for f in files if f["role"] == "weights")
        src = weight["source"]
        # Granite has different upstream commits with the same exact file.
        require(src["host"] == "huggingface.co" and src["repo"] == model["repo"]
                and src["path"] == weight["path"] and re.fullmatch(r"[a-f0-9]{40}", src["revision"]),
                f"{name} unexpected origin")
        require({"name": weight["path"], "quant": manifest["quantization"],
                 "bytes": weight["bytes"], "sha256": weight["sha256"]} in model["files"],
                f"{name} GGUF metadata mismatch")
        pins.append({
            "id": slug, "name": name, "sha256": weight["sha256"], "bytes": weight["bytes"],
            "cid": weight["cid"], "folder": entry["filesCid"], "manifest": entry["manifestCid"],
            "total": entry["totalBytes"] + len(raw),
        })
    return sorted(pins, key=lambda p: p["total"])


def validate(pins, models):
    digest = hashlib.sha256(json.dumps(pins, sort_keys=True).encode("ascii")).hexdigest()
    require(digest == SNAPSHOT, f"unexpected IPFS snapshot {digest}")
    require({p["id"]: p["name"] for p in pins} == BUNDLES and len(pins) == len(BUNDLES),
            "incorrect set of bundles")
    for pin in pins:
        model = models[pin["id"]]
        require(model["license"] == "Apache 2.0" and any(
            f["sha256"] == pin["sha256"] and f["bytes"] == pin["bytes"] for f in model["files"]
        ), f"{pin['name']} catalog mismatch")
        require(all(re.fullmatch(r"bafybei[a-z2-7]{52}", pin[key]) for key in ("cid", "folder"))
                and re.fullmatch(r"bafkrei[a-z2-7]{52}", pin["manifest"]), f"{pin['name']} invalid CID")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--online", action="store_true", help="compare pinned 6529 metadata")
    parser.add_argument("--write", action="store_true", help="regenerate docs/ipfs.json")
    args = parser.parse_args()
    if args.write and not args.online:
        parser.error("--write requires --online")
    models = {m["id"]: m for m in json.loads((DOCS / "models.json").read_bytes())}
    pins = generate(models) if args.online else json.loads(PINS.read_bytes())
    validate(pins, models)
    if args.write:
        PINS.write_text(json.dumps(pins, indent=2) + "\n", encoding="utf-8")
    elif args.online:
        require(json.loads(PINS.read_bytes()) == pins, "IPFS metadata differs from registry")
    module = (DOCS / "ipfs.js").read_text(encoding="utf-8")
    sri = "sha256-" + base64.b64encode(hashlib.sha256(PINS.read_bytes()).digest()).decode("ascii")
    require(sri in module and REV in module, f"check docs/ipfs.js registry revision and integrity {sri}")
    mode = "registry metadata" if args.online else "offline"
    print(f"{len(pins)} IPFS mappings passed ({mode})")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, http.client.HTTPException) as err:
        sys.exit(f"IPFS check failed ({err})")
