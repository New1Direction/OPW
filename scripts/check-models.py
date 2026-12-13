"""Validate the catalog offline or use --online for metadata and anonymous HEAD checks.

The online check never requests a weight body. It compares Hugging Face's
repository metadata, resolver headers and final CDN size. It cannot verify
the binary itself. Check a file's SHA-256 after downloading it.
"""
import argparse
import base64
import concurrent.futures
import hashlib
import http.client
import json
import re
import sys
import urllib.parse
from pathlib import Path

CATALOG = Path(__file__).resolve().parents[1] / "docs" / "models.json"
HOST = "huggingface.co"
MODEL_FIELDS = {
    "id", "name", "publisher", "params", "kind", "summary", "source",
    "repo", "revision", "license", "licenseUrl", "files",
}
FILE_FIELDS = {"name", "bytes", "sha256", "quant"}


def require(ok, message):
    if not ok:
        raise ValueError(message)


def validate(model):
    require(isinstance(model, dict) and set(model) == MODEL_FIELDS, "invalid model fields")
    for field in MODEL_FIELDS - {"files"}:
        require(isinstance(model[field], str) and model[field].strip(), f"missing {field}")
    require(re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", model["id"]), "invalid ID")
    require(model["kind"] in {"Chat", "Code", "General", "Reasoning"}, "invalid category")
    require(re.fullmatch(r"\d+(?:\.\d+)?[MB]", model["params"]), "invalid parameter count")
    for field in ["repo", "source"]:
        require(re.fullmatch(r"[\w-]+/[\w-][\w.-]*", model[field], re.ASCII), "invalid repo")
    require(re.fullmatch(r"[a-f0-9]{40}", model["revision"]), "expected a pinned commit")
    lic = urllib.parse.urlsplit(model["licenseUrl"])
    require(lic.scheme == "https" and lic.netloc in {
        HOST, "www.apache.org", "www.nvidia.com", "gemma.ai"
    }, "unexpected license link")
    require(isinstance(model["files"], list) and model["files"], "missing files")
    quants = set()
    for f in model["files"]:
        require(isinstance(f, dict) and set(f) == FILE_FIELDS, "invalid file fields")
        name = f["name"]
        require(re.fullmatch(r"[\w-][\w.-]*\.gguf", name, re.ASCII), "unsafe GGUF filename")
        require("mmproj" not in name.lower() and "-of-" not in name.lower(), "incomplete file")
        require(type(f["bytes"]) is int and 0 < f["bytes"] < 2**53, "bad byte count")
        require(re.fullmatch(r"[a-f0-9]{64}", f["sha256"]), "bad SHA-256")
        quant = f["quant"]
        require(quant and quant.lower() in name.lower() and quant not in quants, "bad quantization")
        quants.add(quant)


def metadata(model):
    conn = http.client.HTTPSConnection(HOST, timeout=20)
    try:
        path = f"/api/models/{model['repo']}/revision/{model['revision']}?blobs=true"
        conn.request("GET", path)
        response = conn.getresponse()
        require(response.status == 200, f"model metadata HTTP {response.status}")
        data = json.loads(response.read(4 * 1024 * 1024))
    finally:
        conn.close()
    require(data["sha"] == model["revision"] and data["id"] == model["repo"], "revision mismatch")
    require(data["gated"] is False and data["private"] is False, "restricted model")
    return {file["rfilename"]: file for file in data["siblings"]}


def check_headers(model, f):
    # Keep HEAD across redirects. Some redirect handlers silently change to GET.
    path = f"/{model['repo']}/resolve/{model['revision']}/{f['name']}?download=true"
    url = f"https://{HOST}{path}"
    for hop in range(5):
        parts = urllib.parse.urlsplit(url)
        host = parts.hostname or ""
        require(parts.scheme == "https" and parts.netloc == host and
                (host == HOST or host.endswith((".hf.co", ".huggingface.co"))),
                "unexpected redirect destination")
        conn = http.client.HTTPSConnection(host, timeout=20)
        try:
            target = urllib.parse.urlunsplit(("", "", parts.path, parts.query, ""))
            conn.request("HEAD", target)
            response = conn.getresponse()
            if hop == 0:
                require(response.getheader("X-Linked-Etag", "").strip('"') == f["sha256"],
                        "resolver SHA-256 mismatch")
                require(response.getheader("X-Linked-Size") == str(f["bytes"]),
                        "resolver size mismatch")
            if response.status == 200:
                require(response.getheader("Content-Length") == str(f["bytes"]),
                        "CDN size mismatch")
                return
            require(response.status in (301, 302, 303, 307, 308), f"HEAD HTTP {response.status}")
            dest = response.getheader("Location")
            require(dest, "missing redirect")
            url = urllib.parse.urljoin(url, dest)
        finally:
            conn.close()
    raise ValueError("too many redirects")


def check_remote(model):
    remote = metadata(model)
    for f in model["files"]:
        meta = remote.get(f["name"], {})
        lfs = meta.get("lfs", {})
        require(meta.get("size") == lfs.get("size") == f["bytes"], "LFS size mismatch")
        require(lfs.get("sha256") == f["sha256"], "LFS SHA-256 mismatch")
        check_headers(model, f)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--online", action="store_true", help="check Hugging Face metadata and headers")
    args = parser.parse_args()
    raw = CATALOG.read_bytes()
    digest = base64.b64encode(hashlib.sha256(raw).digest()).decode("ascii")
    client = CATALOG.with_name("catalog.js").read_text(encoding="utf-8")
    require(f'integrity:"sha256-{digest}"' in client, "models.json and the catalog.js integrity pin differ")
    models = json.loads(raw)
    require(isinstance(models, list) and models, "expected a nonempty array")
    ids, hashes = set(), set()
    for model in models:
        validate(model)
        require(model["id"] not in ids, "duplicate model ID")
        ids.add(model["id"])
        for file in model["files"]:
            require(file["sha256"] not in hashes, "duplicate weights")
            hashes.add(file["sha256"])
    if args.online:
        errors = 0
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
            jobs = [(model["id"], pool.submit(check_remote, model)) for model in models]
            for slug, job in jobs:
                try:
                    job.result()
                except Exception as err:
                    # Signed redirect URLs are temporary credentials. Omit network exceptions.
                    detail = str(err) if type(err) is ValueError else type(err).__name__
                    print(f"{slug} failed ({detail})", file=sys.stderr)
                    errors += 1
        if errors:
            return 1
    mode = "metadata and HEAD" if args.online else "offline"
    print(f"{len(ids)} models and {len(hashes)} GGUF files passed ({mode})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
