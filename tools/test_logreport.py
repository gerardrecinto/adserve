import io
import unittest
from logreport import percentile, summarize

LOG = """\
{"ts":"t","path":"/v1/ad","status":200,"rt":0.001,"urt":"0.001","up":"10.0.0.2:8080"}
{"ts":"t","path":"/v1/ad","status":200,"rt":0.002,"urt":"0.002","up":"10.0.0.3:8080"}
{"ts":"t","path":"/v1/ad","status":204,"rt":0.003,"urt":"0.003","up":"10.0.0.2:8080"}
{"ts":"t","path":"/v1/ad","status":200,"rt":0.150,"urt":"0.1, 0.05","up":"10.0.0.2:8080, 10.0.0.3:8080"}
this line is not json
{"ts":"t","status":"oops"}
"""


class T(unittest.TestCase):
    def test_summary(self):
        r = summarize(io.StringIO(LOG))
        self.assertEqual(r["requests"], 4)
        self.assertEqual(r["skipped_lines"], 2)
        self.assertEqual(r["status"], {200: 3, 204: 1})
        self.assertEqual(r["upstream"], {"10.0.0.2:8080": 2, "10.0.0.3:8080": 2})  # retried request credits the last server

    def test_percentile(self):
        self.assertEqual(percentile([], 0.99), 0.0)
        self.assertEqual(percentile([1, 2, 3, 4, 5], 0.5), 3)
        self.assertEqual(percentile([1, 2, 3, 4, 5], 1.0), 5)

    def test_empty(self):
        self.assertEqual(summarize(io.StringIO(""))["requests"], 0)


if __name__ == "__main__":
    unittest.main()
