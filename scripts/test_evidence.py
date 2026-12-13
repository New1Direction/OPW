import base64
import json
import unittest
import evidence

class EvidenceTest(unittest.TestCase):
    def test_binding(self):
        text=base64.urlsafe_b64encode(bytes(range(32))).decode()[:-1]
        self.assertEqual(evidence.token32(text),bytes(range(32)))
        for x in (text+'=', text[:-1], text[:-1]+'_', None):
            with self.assertRaises(ValueError):
                evidence.token32(x)
    def test_only_expected_envelope(self):
        # A correctly shaped fake token cannot pass the independent verifier.
        eat=[["JWT","a.b.c"],{"GPU-0":"x.y.z"}]
        result={"result_code":0,"claims":[],"detached_eat":eat}
        self.assertEqual(json.loads(evidence.detached(json.dumps(result).encode())),eat)
        for bad in ({"result_code":1},{"result_code":False},{"detached_eat":[]},
                    {"detached_eat":[eat[0],{"GPU-2":"x.y.z"}]},{"detached_eat":[eat[0],{"GPU-0":""}]}):
            with self.assertRaises(ValueError):
                evidence.detached(json.dumps({**result,**bad}).encode())
        with self.assertRaises(ValueError):
            evidence.detached(b'{"result_code":0,"result_code":1}')
if __name__=="__main__":
    unittest.main()
