"""Current builds must not claim to contain the archived quota PR."""

import sys
from pathlib import Path
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from release_assets import validate_metadata


class ReleaseProvenanceTests(unittest.TestCase):
    def test_release_without_quota_pr_is_valid_and_pr_claim_is_rejected(self):
        metadata = {
            "release_version": "v0.2.27-share.15",
            "patch_repository": "TeacherLi07/sub2api-sharepatch",
            "patch_commit": "b" * 40,
            "upstream_repository": "Wei-Shaw/sub2api",
            "upstream_tag": "v0.2.27",
            "upstream_commit": "a" * 40,
            "targets": ["linux/amd64"],
            "archive": "sub2api_0.2.27-share.15_linux_amd64.tar.gz",
            "image_repository": "ghcr.io/teacherli07/sub2api-sharepatch",
            "binary_sha256": "c" * 64,
            "codex_pool_quota_patch": None,
        }
        args = ("0.2.27-share.15", "TeacherLi07/sub2api-sharepatch", "a" * 40, "b" * 40)
        validate_metadata(metadata, *args)
        metadata["codex_pool_quota_patch"] = {"pull_request": 9024}
        with self.assertRaisesRegex(ValueError, "provenance"):
            validate_metadata(metadata, *args)


if __name__ == "__main__":
    unittest.main()
