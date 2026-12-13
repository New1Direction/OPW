"""Synthetic BEP 3, 47 and 52 metadata fixtures. Does not connect to peers."""

import hashlib
import unittest

from torrent_descriptor import checked_files


def encode(x):
    if isinstance(x, bytes):
        return str(len(x)).encode() + b":" + x
    if isinstance(x, int):
        return b"i" + str(x).encode() + b"e"
    if isinstance(x, list):
        return b"l" + b"".join(map(encode, x)) + b"e"
    return b"d" + b"".join(encode(k) + encode(x[k]) for k in sorted(x)) + b"e"


def fixture(hybrid=True):
    info = {b"name": b"org__demo", b"piece length": 16384, b"files": [], b"pieces": b""}
    if hybrid:
        info.update({b"meta version": 2, b"file tree": {}})
    files = []
    for name, data in [(b"README.md", b"hello"), (b"sample.bin", b"world")]:
        size = len(data)
        pad = 16384 - size
        digest = hashlib.sha256(data).digest()
        files.append({"path": name.decode(), "sha256": digest.hex(), "bytes": size})
        if hybrid:
            info[b"file tree"][name] = {b"": {b"length": size, b"pieces root": digest}}
        info[b"files"].extend([{b"path": [name], b"length": size},
                               {b"path": [b".pad", str(pad).encode()], b"length": pad, b"attr": b"p"}])
        info[b"pieces"] += hashlib.sha1(data + bytes(pad)).digest()
    return info, files


def listing(info, files):
    raw = encode(info)
    digest = hashlib.sha1(raw).hexdigest()
    magnet = "magnet:?xt=urn:btih:" + digest
    if b"meta version" in info:
        magnet += "&xt=urn:btmh:1220" + hashlib.sha256(raw).hexdigest()
    return encode({b"info": info}), {"status": "approved", "infohash": digest,
                                    "magnet": magnet, "files": files}


class DescriptorTests(unittest.TestCase):
    def test_v1_and_hybrid_skip_padding_and_use_descriptor_sizes(self):
        for hybrid in [False, True]:
            info, files = fixture(hybrid)
            rows = [{"path": f["path"], "sha256": f["sha256"]} for f in reversed(files)]
            self.assertEqual(checked_files(*listing(info, rows)), files)

    def test_numbered_padding(self):
        info, files = fixture()
        info[b"files"][1][b"path"] = [b".pad", b"1-16379"]
        info[b"files"][3][b"path"] = [b".pad", b"2-16379"]
        self.assertEqual(checked_files(*listing(info, files)), files)
        info[b"files"][1][b"path"] = [b".pad", b"1-16378"]
        with self.assertRaises(ValueError):
            checked_files(*listing(info, files))

    def test_single_file(self):
        info = {b"name": b"a", b"length": 3, b"pieces": hashlib.sha1(b"abc").digest(),
                b"piece length": 16384}
        rows = [{"path": "a", "sha256": hashlib.sha256(b"abc").hexdigest()}]
        self.assertEqual(checked_files(*listing(info, rows)), [dict(rows[0], bytes=3)])

    def test_bad_encoding(self):
        good, row = listing(*fixture())
        for blob in [good[:-1], good + b"x", good.replace(b"i5e", b"i05e", 1),
                     b"d4:infode4:infodee", b"d1:zi1e1:ai2ee", b"l" * 50 + b"e" * 50,
                     b"999999999:x", b"i-0e", b"ie", b"", b"x", None]:
            with self.assertRaises(ValueError):
                checked_files(blob, row)

    def test_both_info_hashes_required(self):
        data, row = listing(*fixture())
        magnet = row["magnet"]
        for overrides in [dict(status="pending"), dict(infohash="a" * 40),
                          dict(magnet=magnet.split("&")[0]), dict(magnet=magnet + "&xt=other"),
                          dict(magnet=magnet[:-1] + "z"), dict(magnet=None)]:
            with self.assertRaises(ValueError):
                checked_files(data, dict(row, **overrides))
        with self.assertRaises(ValueError):
            checked_files(data.replace(b"org__demo", b"org__test"), row)

    def test_bad_v1_paths(self):
        for path in [[b"."], [b"..", b"name"], [b"C:foo"], [b"/abs"], [b"dir/other"],
                     [b"dir\\other"], [b"CON.txt"], [b"bad."], [b"note "], [b"sample.bin"],
                     [b"SAMPLE.bin"], [b"sample.bin", b"other"], [b"bad\x00name"],
                     [b".pad", b"0"], [], 0]:
            info, files = fixture(False)
            info[b"files"][0][b"path"] = path
            if path:
                files[0]["path"] = b"/".join(path).decode()
            with self.assertRaises(ValueError):
                checked_files(*listing(info, files))

    def test_unsupported_metadata_and_inconsistent_layouts(self):
        for edit in [
            lambda i: i.update({b"name.utf-8": b"../bad"}),
            lambda i: i.update({b"length": 100}),
            lambda i: i.update({b"pieces": b"x" * 20}),
            lambda i: i.update({b"piece length": 0}),
            lambda i: i[b"files"][0].update({b"symlink path": [b"file"]}),
            lambda i: i[b"files"][0].update({b"attr": b"l"}),
            lambda i: i[b"files"][0].update({b"attr": b"x"}),
            lambda i: i[b"files"][0].update({b"path.utf-8": [b"../bad"]}),
            lambda i: i[b"files"][1].update({b"path": [b".pad", b"1"]}),
            lambda i: i[b"files"].pop(1),
            lambda i: i[b"file tree"][b"sample.bin"][b""].update({b"length": 4}),
            lambda i: i[b"file tree"][b"sample.bin"][b""].update({b"pieces root": bytes(32)}),
            lambda i: i[b"file tree"][b"sample.bin"][b""].update({b"attr": b"l"}),
            lambda i: i[b"file tree"].pop(b"sample.bin"),
        ]:
            info, files = fixture()
            edit(info)
            with self.assertRaises(ValueError):
                checked_files(*listing(info, files))

    def test_bad_api_rows(self):
        info, files = fixture()
        a, b = files
        for rows in [[], None, [a], [a, a], [a, b, b], [a, dict(b, path="extra")],
                     [a, dict(b, bytes=1)], [a, dict(b, sha256=None)],
                     [a, dict(b, sha256="a" * 64)], [a, {}], [a, 0]]:
            with self.assertRaises(ValueError):
                checked_files(*listing(info, rows))


if __name__ == "__main__":
    unittest.main()
