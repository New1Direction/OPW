"""Match Pirate Face metadata, the public registry and pinned Hugging Face file listings.

This tool only reads JSON and BitTorrent descriptors, never weight files. It
does not start a torrent client, follow magnet links or contact any trackers.
"""
import argparse
from datetime import date
from hashlib import sha256
from base64 import b64encode
import json
from pathlib import Path
import re
import time
from urllib.error import HTTPError
from urllib.parse import quote, urlsplit, parse_qs
from urllib.request import build_opener, HTTPRedirectHandler, Request

from torrent_descriptor import checked_files

DOCS = Path(__file__).resolve().parents[1] / "docs"
SNAPSHOT = DOCS / "torrents.json"
TRACKER = "udp://tracker.pirateface.co:6969/announce"
PUBLIC = {"Apache-2.0", "MIT", "BSD-3-Clause", "CC-BY-4.0"}


# Hugging Face moved these repositories. Resolve only these reviewed aliases,
# and still require the exact pinned commit and every original file size.
MOVED = {
    "ACE-Step/acestep-5Hz-lm-4B": "ACE-Music/acestep-5Hz-lm-4B",
    "facebook/esm2_t6_8M_UR50D": "biohub/esm2_t6_8M_UR50D",
}


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def require(valid, reason):
    if not valid:
        raise ValueError(reason)


def read_metadata(url, filename, cache, online, binary=False):
    if cache and (cache / filename).exists():
        return (cache / filename).read_bytes()
    require(online, "Missing cached " + filename)
    time.sleep(0.4)
    types = {"application/x-bittorrent", "application/octet-stream"} if binary else {"application/json"}
    request = Request(url, headers={
        "User-Agent": "repo.ing metadata comparison (github.com/New1Direction/OPW)",
        "Accept": ", ".join(sorted(types))
    })
    with build_opener(NoRedirect()).open(request, timeout=15) as response:
        require(response.status == 200 and response.headers.get_content_type() in types,
                "Unexpected metadata response")
        data = response.read(4_000_001)
        require(len(data) <= 4_000_000, "Oversized metadata response")
    if cache:
        (cache / filename).write_bytes(data)
    return data


def candidates():
    for item in json.loads((DOCS / "ipfs.json").read_bytes()):
        if item["conditional"] or item["code"] or item["license"] not in PUBLIC:
            continue
        if re.fullmatch(r"[\w-][\w.-]*/[\w-][\w.-]*", item["repo"], re.ASCII):
            yield item


def match(item, args):
    repo = item["repo"]
    key = repo.replace("/", "@")
    row = json.loads(read_metadata("https://pirateface.co/api/torrents?repo=" + quote(repo, safe=""),
                                   key + ".json", args.cache, args.online))
    require(row.get("repoId") == repo and row.get("hf") is True and row.get("status") == "approved",
            "Unconfirmed listing")
    rev, info = row.get("revision", ""), row.get("infohash", "")
    require(re.fullmatch("[0-9a-f]{40}", rev) and re.fullmatch("[0-9a-f]{40}", info), "Invalid identifiers")
    require(type(row.get("seeders")) is int and row["seeders"] >= 0, "Missing seeder observation")
    expected = {f["path"]: (f["bytes"], f["sha256"]) for f in item["files"]}
    require({f["path"]: f["sha256"] for f in row["files"]} ==
            {k: v[1] for k, v in expected.items()}, "File list mismatch")
    require(row.get("torrent") == "/api/torrents/" + info + ".torrent", "No public descriptor")
    data = read_metadata("https://pirateface.co/api/torrents/" + info + ".torrent",
                         info + ".meta", args.cache, args.online, binary=True)
    files = checked_files(data, row)
    require({f["path"]: (f["bytes"], f["sha256"]) for f in files} == expected, "Size mismatch")
    canonical = MOVED.get(repo, repo)
    source = json.loads(read_metadata("https://huggingface.co/api/models/" + canonical +
                                      "/revision/" + rev + "?blobs=true", key + "-" + rev + ".hf",
                                      args.cache, args.online))
    require(source["sha"] == rev and source["id"] == canonical and source["gated"] is False and
            source["private"] is False, "Source is gated, private or changed")
    require(source.get("cardData", {}).get("license") == item["license"].lower(), "License mismatch")
    original = {f["rfilename"]: f for f in source["siblings"]}
    for file in item["files"]:
        published = original.get(file["path"], {})
        require(published.get("size") == file["bytes"], "Source file missing or size mismatch")
        if file["role"] == "weights" or published.get("lfs"):
            require(published.get("lfs", {}).get("sha256") == file["sha256"], "Missing or different source checksum")
    params = parse_qs(urlsplit(row["magnet"]).query)
    require(TRACKER in params.get("tr", []), "Unexpected tracker")
    webseed = "https://pirateface.co/api/ws/" + repo + "/" + rev + "/"
    v2 = next((x[13:] for x in params["xt"] if x.startswith("urn:btmh:1220")), None)
    return dict(name=item["name"], source=canonical, revision=rev, v1=info, v2=v2, seeds=row["seeders"],
                webseed=webseed in params.get("ws", []))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--online", action="store_true", help="fetch missing metadata")
    parser.add_argument("--cache", type=Path, help="private metadata cache outside the public site")
    parser.add_argument("--discover", action="store_true", help="compare every eligible build")
    parser.add_argument("--write", action="store_true", help="replace snapshot with matches for review")
    args = parser.parse_args()
    if args.cache:
        args.cache.mkdir(parents=True, exist_ok=True)
    eligible = {item["name"]: item for item in candidates()}
    if args.discover:
        require(args.cache is not None, "Discovery needs --cache to reuse repository lookups")
        found = []
        for item in eligible.values():
            try:
                found.append(match(item, args))
            except HTTPError as error:
                if error.code not in {301, 302, 303, 307, 308, 404}:
                    raise
                print("Skip", item["name"], "metadata HTTP", error.code)
            except ValueError as error:
                print("Skip", item["name"], str(error))
        require(found, "No matches")
        print("Matches:", [m["name"] for m in found])
        if args.write:
            data = dict(observed=date.today().isoformat(), builds=sorted(found, key=lambda m: m["name"]))
            SNAPSHOT.write_text(json.dumps(data, indent=2) + "\n")
            print("Review changes and update the integrity value in docs/seeding.js")
            print("sha256-" + b64encode(sha256(SNAPSHOT.read_bytes()).digest()).decode())
        return
    require(not args.write, "Use --discover for a snapshot refresh")
    raw = SNAPSHOT.read_bytes()
    data = json.loads(raw)
    date.fromisoformat(data["observed"])
    seen = set()
    require(data["builds"], "No matches")
    for record in data["builds"]:
        require(set(record) == {"name", "source", "revision", "v1", "v2", "seeds", "webseed"}, "Schema changed")
        require(record["name"] in eligible and record["name"] not in seen, "Ineligible or duplicate build")
        repo = eligible[record["name"]]["repo"]
        require(record["source"] == MOVED.get(repo, repo), "Unknown source")
        seen.add(record["name"])
        for key in ["v1", "revision"]:
            require(re.fullmatch("[0-9a-f]{40}", record[key]), "Invalid " + key)
        require(record["v2"] is None or re.fullmatch("[0-9a-f]{64}", record["v2"]), "Invalid v2 hash")
        require(type(record["seeds"]) is int and record["seeds"] >= 0 and
                type(record["webseed"]) is bool, "Invalid record")
        if args.cache or args.online:
            current = match(eligible[record["name"]], args)
            current["seeds"] = record["seeds"]  # Dated snapshot, not a live tracker count.
            require(current == record, "Torrent metadata changed for " + record["name"])
    integrity = "sha256-" + b64encode(sha256(raw).digest()).decode()
    require(integrity in (DOCS / "seeding.js").read_text(), "Update the reviewed integrity pin")
    print(len(seen), "public torrents checked", "(metadata verified)" if args.cache or args.online else "(offline)")


if __name__ == "__main__":
    main()
