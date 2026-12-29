"""Run locally with Python and dulwich. No network or real repository."""
import unittest
from unittest.mock import patch

from dulwich.objects import Blob, Commit, Tree
from dulwich.repo import MemoryRepo

import inspect_source as src


class SourceSearchTest(unittest.TestCase):
    def setUp(self):
        self.repo = MemoryRepo()

        def tree(files):
            node = Tree()
            for name, content in files.items():
                if isinstance(content, dict):
                    node.add(name.encode(), 0o040000, tree(content))
                else:
                    blob = Blob.from_string(content.encode())
                    self.repo.object_store.add_object(blob)
                    node.add(name.encode(), 0o100644, blob.id)
            self.repo.object_store.add_object(node)
            return node.id

        commit = Commit()
        commit.tree = tree({"src": {"views": {"label": {
            "TSR": {"ts": {
                "load.ts": "const token = 'not for output'\nimg.onerror = fail\nshow('图片加载失败')",
                "url.ts": "const url = await getPresignedUrl(image)",
                "upload.ts": "const upload = await getPresignedUrl(result)",
                "other.ts": "// 图片加载",
            }},
            "TSR_E2E": {"unrelated.ts": "throw Error('图片加载异常')"},
            "Road_3D": {"save.ts": "throw Error(label + '没有选值')"},
        }}}})
        commit.author = commit.committer = b"test <test@example.org>"
        commit.author_time = commit.commit_time = 0
        commit.author_timezone = commit.commit_timezone = 0
        commit.message = b"test"
        self.repo.object_store.add_object(commit)
        self.sha = commit.id

    def test_batch_search(self):
        hits, status = src.search(self.repo, self.sha, "tsr", ["图片加载异常"], float("inf"))
        self.assertEqual(status, "ok")
        files = [p for p, _, _ in hits]
        self.assertIn("ts/load.ts", files)
        self.assertIn("ts/url.ts", files)
        self.assertNotIn("ts/upload.ts", files)
        self.assertNotIn("unrelated.ts", files)
        self.assertNotIn("not for output", str(hits))
        self.assertLessEqual(len(hits), 4)

    def test_module_and_deadline(self):
        hits, _ = src.search(self.repo, self.sha, "road_3d", ["没有选值"], float("inf"))
        self.assertEqual(hits[0][:2], ("save.ts", 0))
        for module, status in [("missing", "unknown_module"), ("tsr", "partial")]:
            self.assertEqual(src.search(self.repo, self.sha, module, ["图片加载"], 0), ([], status))

    def test_reject_unsafe_args_before_sync(self):
        for args in (["feature", "TSR", "image"], ["master", "../", "img"],
                     ["develop", "TSR", "a;ls"], ["master", "ANY"]):
            with self.assertRaises(ValueError):
                src.parse(args)

    def test_sync_failure_never_reads_stale_code(self):
        with patch.object(src, "sync", side_effect=TimeoutError), patch.object(src, "Repo") as repo:
            with self.assertRaises(TimeoutError):
                src.main(["master", "TSR", "图片加载"])
            repo.assert_not_called()


if __name__ == "__main__":
    unittest.main()

