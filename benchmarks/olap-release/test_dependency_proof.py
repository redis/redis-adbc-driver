"""Dependency receipts must bind the native build to the canonical module."""
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from ec2.dependency_proof import proof, MODULE


class DependencyProofTest(unittest.TestCase):
    def test_canonical_build_is_bound_and_replacements_or_checksum_drift_refused(self):
        revision = 'a'*40;version = 'v9.24.2-0.20261208160805-fb01e370b508'
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp);repo = root/'repo';(repo/'go').mkdir(parents=True)
            (repo/'go/go.mod').write_text('module example\n')
            reader = root/'module/internal/proto/reader.go';reader.parent.mkdir(parents=True);reader.write_text('reader')
            library = root/'library.so';library.write_bytes(b'native binary')
            base_mod = {'Require': [{'Path': MODULE, 'Version': version}], 'Replace': []}
            resolved = {'Path': MODULE, 'Version': version, 'Sum': 'h1:canonical', 'GoModSum': 'h1:mod', 'Dir': str(root/'module')}
            native = f'''{library}: go1.27.4
 dep {MODULE} {version} h1:canonical
 build -buildmode=c-shared
 build CGO_ENABLED=1
 build GOARCH=arm64
 build GOOS=linux
 build vcs.revision={revision}
 build vcs.modified=false
'''
            def check(mod, binary):
                with patch('ec2.dependency_proof.subprocess.check_output', side_effect=[revision+'\n', json.dumps(mod), json.dumps(resolved), binary]):
                    return proof(repo, library, 'go', revision, version)
            receipt = check(base_mod, native)
            self.assertIsNone(receipt['native_go_redis_replacement'])
            self.assertNotIn(str(root), json.dumps(receipt))
            with self.assertRaises(AssertionError):
                check(base_mod, native.replace('h1:canonical', 'h1:wrong'))
            with self.assertRaises(AssertionError):
                check(base_mod, native.replace('vcs.modified=false', 'vcs.modified=true'))
            replaced = {**base_mod, 'Replace': [{'Old': {'Path': MODULE}, 'New': {'Path': 'example/fork'}}]}
            with self.assertRaisesRegex(AssertionError, 'no replacement'):
                check(replaced, native)


if __name__ == '__main__':
    unittest.main()
