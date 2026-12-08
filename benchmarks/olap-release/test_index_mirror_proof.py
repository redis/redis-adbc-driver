"""RAM reruns must prove that fresh indexes have the merged key mirrors."""
import json
import unittest
from ec2.index_mirror_proof import summarize


class IndexMirrorProofTest(unittest.TestCase):
    def test_resp_forms_and_allowlisted_output(self):
        attr=['identifier','k','attribute','__adbc_ktag_k','type','TAG']
        result=summarize([{'index_name':'private-index-token','num_docs':42,'attributes':[attr]},
                          ['num_docs',0,'attributes',[dict(zip(attr[::2],attr[1::2]))]]])
        self.assertEqual(result['total_integer_key_tag_mirrors'],2)
        self.assertEqual(result['indexes'][0]['indexed_documents'],42)
        self.assertNotIn('private-index-token',json.dumps(result))

    def test_missing_or_invalid_mirrors_cannot_pass(self):
        for infos in [[],[{'num_docs':1,'attributes':[]}],
                      [{'num_docs':1,'attributes':[['attribute','__adbc_ktag_k','identifier','wrong','type','TAG']]}],
                      [{'num_docs':1,'attributes':[['attribute','__adbc_ktag_k','identifier','k','type','NUMERIC']]}]]:
            with self.assertRaises(ValueError):summarize(infos)
