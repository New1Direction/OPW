"""Offline regression checks. No model, SSH, live relay, or DNS lookup."""
import contextlib
import io
import subprocess
import unittest
from unittest.mock import Mock, patch

import check

PAIR = ["wss://a.example.org", "wss://b.example.org"]
HEALTH = '{"service":"weightlink","protocol":"weightlink.h2.v2","policy_required":false}'


class RelayChecks(unittest.TestCase):
    def setUp(self):
        self.out = contextlib.redirect_stdout(io.StringIO())
        self.out.__enter__()
        self.addCleanup(self.out.__exit__, None, None, None)

    @patch("check.http.client.HTTPSConnection")
    def test_reject_redirect_and_oversize(self, tls):
        response = tls.return_value.getresponse.return_value
        response.status = 302
        with self.assertRaisesRegex(ValueError, "HTTP 302"):
            check.fetch("relay.example.org", "/relay-id")
        response.read.assert_not_called()
        response.status = 200
        response.read.return_value = b"a" * 4097
        with self.assertRaisesRegex(ValueError, "oversized"):
            check.fetch("relay.example.org", "/relay-id")
        self.assertEqual(tls.call_count, 2)

    @patch("check.inspect")
    def test_invalid_inputs(self, inspect):
        for o in (PAIR[0], "ws://b.example.org", "wss://b.example.org:443",
                  "wss://x@b.example.org", "wss://127.0.0.1", PAIR[1]+"/x"):
            with self.assertRaises(ValueError):
                check.check([PAIR[0], o])
        inspect.assert_not_called()

    @patch("check.sp.run", return_value=Mock(stdout=b"[]"))
    @patch("check.fetch")
    def test_distinct_and_probe(self, fetch, run):
        fetch.side_effect = [HEALTH, "a", HEALTH, "b"] * 2
        check.check(PAIR)
        self.assertEqual(run.call_count, 2)
        self.assertEqual([c.args[0][-2] for c in run.call_args_list], PAIR)
        check.check(PAIR, True)
        self.assertEqual(run.call_count, 5)
        self.assertTrue(run.call_args.args[0][2].endswith("/scripts/probe.py"))
        self.assertEqual(run.call_args.args[0][-2:], PAIR)
        self.assertTrue(run.call_args.kwargs["check"])

    @patch("check.sp.run", return_value=Mock(stdout=b"[]"))
    @patch("check.fetch")
    def test_fail_closed(self, fetch, run):
        gated = HEALTH.replace("false", "true")
        for replies in ([HEALTH, "a", HEALTH, "a"], [HEALTH, "a", gated, "b"],
                        [gated, "a", gated, "b"], [HEALTH, "bad id"], ['{"service":"other"}']):
            fetch.side_effect = replies
            with self.assertRaises(ValueError):
                check.check(PAIR, True)
        self.assertTrue(all(c.args[0][1] == "list" for c in run.call_args_list))
        run.side_effect = subprocess.CalledProcessError(1, "list")
        fetch.side_effect = [HEALTH, "a"]
        with self.assertRaises(ValueError):
            check.check(PAIR)


if __name__ == "__main__":
    unittest.main()
