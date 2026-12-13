"""Only synthetic inputs. No network, external programs or cloud services."""
import hashlib
import io
import sys
import tarfile
import unittest
from unittest.mock import patch

import pair

HOSTS = ("a.example.org", "b.example.org")

class OfflineKit(unittest.TestCase):
    def test_host_and_alias_validation(self):
        self.assertEqual(pair.names(*HOSTS), HOSTS)
        for bad in (HOSTS[0], "localhost", "a.12", "127.0.0.1", "bad.host\n{}", "a:443", "*.site.test", "host/path", "a..org"):
            with self.assertRaises(ValueError):
                pair.names(HOSTS[0], bad)
        with patch.object(pair, "remote") as remote:
            for bad in ("same", "-F", "name with spaces", "user@host"):
                with self.assertRaises(ValueError):
                    pair.preflight(("same", bad), None)
            remote.assert_not_called()

    def test_same_vm_refused_before_install(self):
        with patch.object(pair,"remote",return_value="0"*64) as remote:
            with self.assertRaisesRegex(ValueError,"machine identity"):
                pair.preflight(("alpha","beta"),None)
            self.assertEqual(remote.call_count,2)
            self.assertTrue(all(x.args[2]==pair.PREFLIGHT for x in remote.call_args_list))

    def test_offline_requires_explicit_actions(self):
        with patch.object(pair,"remote") as remote, patch.object(pair.urllib.request,"urlopen") as fetch:
            for args in ([],["--apply"],["--preflight"],["--output","ignore","--ssh","one","two"]):
                with patch.object(sys,"argv",["pair.py",*HOSTS,*args]), patch.object(sys,"stderr",io.StringIO()):
                    with self.assertRaises(SystemExit):
                        pair.main()
            remote.assert_not_called()
            fetch.assert_not_called()

    def test_changed_gateway_archive_refused(self):
        with self.assertRaisesRegex(ValueError,"digest"):
            pair.load_files(b"tampered")

    def test_per_host_archive(self):
        parts={"weightlink":b"dummy binary","caddy":b"dummy gateway"}
        first=pair.package(parts,HOSTS[0],"relay-a")
        self.assertEqual(first,pair.package(parts,HOSTS[0],"relay-a"))
        self.assertNotEqual(first,pair.package(parts,HOSTS[1],"relay-b"))
        with tarfile.open(fileobj=io.BytesIO(first),mode="r:") as t:
            config=t.extractfile("Caddyfile").read()
            self.assertIn(b'a.example.org {',config)
            self.assertIn(b'respond @id "relay-a"',config)
            self.assertIn(b'reverse_proxy @rpc 127.0.0.1:18981',config)
            sums=t.extractfile("SHA256SUMS").read().decode().splitlines()
            self.assertEqual(len(sums),len(parts)+1)
            for row in sums:
                digest,name=row.split("  ")
                self.assertEqual(hashlib.sha256(t.extractfile(name).read()).hexdigest(),digest)

if __name__=="__main__":
    unittest.main()
