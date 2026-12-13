"""Offline checks for Pirate Face v1 and hybrid magnet listings.

Validates the exact bencoded info dictionary, lengths and file inventories.
The API supplies file SHA-256s. Large-file checksums cannot be recovered
from a torrent's piece hashes. This is not a weight or piece-layer verifier.
Only the validated identifiers should be used to construct magnet links.
"""

import hashlib
import re
from urllib.parse import parse_qs, urlsplit


def _require(ok, message):
    if not ok:
        raise ValueError(message)


def _info(data):
    """Decode canonical bencode, retaining the original bytes hashed by clients."""
    _require(isinstance(data, bytes) and 0 < len(data) <= 16 * 1024 * 1024,
             "Missing or oversized torrent metadata")
    pos = nodes = 0
    encoded = None

    def decode(depth=0):
        nonlocal pos, nodes, encoded
        nodes += 1
        _require(depth <= 48 and nodes <= 150000, "Metadata complexity limit")
        token = data[pos:pos+1]
        _require(token, "Truncated bencode")
        if token.isdigit():
            end = data.find(b":", pos, pos + 10)
            _require(end > pos and re.fullmatch(rb"0|[1-9][0-9]*", data[pos:end]),
                     "Bad byte-string length")
            start = end + 1
            pos = start + int(data[pos:end])
            _require(pos <= len(data), "Truncated byte string")
            return data[start:pos]
        pos += 1
        if token == b"i":
            end = data.find(b"e", pos, pos + 21)
            _require(end > pos and re.fullmatch(rb"0|-?[1-9][0-9]*", data[pos:end]),
                     "Bad bencoded integer")
            value = int(data[pos:end])
            pos = end + 1
            return value
        _require(token in (b"l", b"d"), "Invalid bencode tag")
        result = [] if token == b"l" else {}
        previous = None
        while data[pos:pos+1] != b"e":
            if token == b"l":
                result.append(decode(depth + 1))
                continue
            key = decode(depth + 1)
            _require(isinstance(key, bytes) and (previous is None or key > previous),
                     "Invalid, duplicate or unordered dictionary key")
            previous = key
            start = pos
            result[key] = decode(depth + 1)
            if depth == 0 and key == b"info":
                encoded = data[start:pos]
        pos += 1
        return result

    meta = decode()
    _require(pos == len(data) and isinstance(meta, dict) and
             isinstance(meta.get(b"info"), dict), "Invalid torrent envelope")
    return meta[b"info"], encoded


def _component(part):
    # Restrict the accepted subset to portable names. Reject path separators,
    # drive names, hidden files, dot components, control chars and device names.
    _require(isinstance(part, bytes) and re.fullmatch(rb"[A-Za-z0-9_+-][A-Za-z0-9_+. -]{0,254}", part)
             and not part.endswith((b".", b" ")), "Unsafe torrent path")
    text = part.decode("ascii")
    _require(not re.fullmatch(r"(CON|AUX|NUL|PRN|COM[0-9]|LPT[0-9])",
                              text.split(".")[0].rstrip().upper()), "Reserved device name")
    return text


def _size(file):
    n = file.get(b"length")
    _require(isinstance(n, int) and 0 < n < 2**53, "Invalid file length")
    return n


def _files_v1(info, piece, hybrid):
    root = _component(info.get(b"name"))
    single = b"length" in info
    _require(single != (b"files" in info), "Ambiguous torrent layout")
    files = [{b"path": [root.encode()], b"length": info[b"length"]}] if single else info[b"files"]
    _require(isinstance(files, list) and files, "Invalid v1 file list")
    total = 0
    result, paths, dirs = {}, set(), set()
    for entry in files:
        _require(isinstance(entry, dict) and set(entry) <= {b"path", b"length", b"attr"},
                 "Unsupported v1 file metadata")
        length, parts = _size(entry), entry.get(b"path")
        _require(isinstance(parts, list) and 0 < len(parts) <= 32, "Missing path")
        if entry.get(b"attr") == b"p":
            # Accept BEP 47 names and Pirate Face's numbered alternative.
            names = (str(length).encode(), f"{len(result)}-{length}".encode())
            _require(len(parts) == 2 and parts[0] == b".pad" and parts[1] in names
                     and length == -total % piece, "Invalid padding file")
        else:
            _require(entry.get(b"attr", b"") == b"" and (not hybrid or total % piece == 0),
                     "Unsupported attributes or missing hybrid padding")
            path = "/".join(_component(part) for part in parts)
            key = path.lower()
            parents = {key[:i] for i, char in enumerate(key) if char == "/"}
            _require(key not in paths and key not in dirs and not paths.intersection(parents),
                     "Duplicate or colliding file path")
            dirs.update(parents)
            paths.add(key)
            result[path] = length
        total += length
    pieces = info.get(b"pieces")
    _require(isinstance(pieces, bytes) and len(pieces) == 20 * ((total + piece - 1) // piece),
             "Wrong v1 piece count")
    return result


def _tree(node, prefix, checksums):
    _require(isinstance(node, dict) and node, "Invalid v2 file tree")
    if b"" in node:
        leaf = node[b""]
        _require(len(node) == 1 and prefix and isinstance(leaf, dict)
                 and set(leaf) == {b"pieces root", b"length"}, "Invalid v2 leaf")
        path, length, root = "/".join(prefix), _size(leaf), leaf[b"pieces root"]
        _require(isinstance(root, bytes) and len(root) == 32, "Invalid v2 pieces root")
        # For a single 16 KiB leaf the root is the whole-file SHA-256.
        if length <= 16384:
            _require(checksums.get(path) == root.hex(), "v2 leaf hash mismatch")
        yield path, length
        return
    for part, child in node.items():
        yield from _tree(child, prefix + [_component(part)], checksums)


def checked_files(data: bytes, row: dict) -> list[dict]:
    """Return approved API file hashes with sizes from matching torrent metadata."""
    info, raw = _info(data)
    _require(isinstance(row, dict) and row.get("status") == "approved",
             "Missing or unapproved listing")
    _require(set(info) <= {b"name", b"piece length", b"pieces", b"length", b"files",
                            b"meta version", b"file tree"}, "Unsupported info fields")
    v1 = hashlib.sha1(raw).hexdigest()  # BitTorrent v1 identifier, BEP 3
    _require(row.get("infohash") == v1, "v1 infohash mismatch")
    hybrid = b"meta version" in info or b"file tree" in info
    expected = ["urn:btih:" + v1]
    if hybrid:
        _require(info.get(b"meta version") == 2 and b"file tree" in info, "Invalid hybrid layout")
        expected.append("urn:btmh:1220" + hashlib.sha256(raw).hexdigest())
    magnet = row.get("magnet")
    _require(isinstance(magnet, str) and magnet.startswith("magnet:?") and len(magnet) <= 16384,
             "Missing public magnet")
    xt = parse_qs(urlsplit(magnet).query, keep_blank_values=True, max_num_fields=64).get("xt", [])
    _require(sorted(xt) == expected, "Magnet exact-topic mismatch")
    piece = info.get(b"piece length")
    _require(isinstance(piece, int) and 16384 <= piece <= 128 * 1024 * 1024 and
             piece & (piece - 1) == 0, "Invalid torrent piece length")
    sizes = _files_v1(info, piece, hybrid)
    files = row.get("files")
    _require(isinstance(files, list) and len(files) == len(sizes), "API file count mismatch")
    hashes = {}
    for file in files:
        _require(isinstance(file, dict), "Invalid API file")
        path, digest = file.get("path"), file.get("sha256")
        _require(isinstance(path, str) and path in sizes and path not in hashes,
                 "Unexpected or duplicate API path")
        _require(isinstance(digest, str) and re.fullmatch(r"[0-9a-f]{64}", digest),
                 "Invalid API file hash")
        for key in ("bytes", "length", "size"):
            if key in file:
                _require(type(file[key]) is int and file[key] == sizes[path], "API size mismatch")
        hashes[path] = digest
    if hybrid:
        _require(list(_tree(info[b"file tree"], [], hashes)) == list(sizes.items()),
                 "v1/v2 file layout mismatch")
    return [{"path": path, "bytes": length, "sha256": hashes[path]} for path, length in sizes.items()]
