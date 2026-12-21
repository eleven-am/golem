import importlib.util
import subprocess
import sys
import tempfile
from pathlib import Path
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "ci_tree_proof", Path(__file__).with_name("ci-tree-proof.py"),
)
proof = importlib.util.module_from_spec(spec)
spec.loader.exec_module(proof)

REPOSITORY = "example/golem"
MERGE = "merged"
VERSION = "v0.11.3"
SCRIPT = Path(__file__).resolve().with_name("ci-tree-proof.py")


def completed_job(name, conclusion="success"):
    return {"name": name, "status": "completed", "conclusion": conclusion}


class TestGitHub(proof.GitHub):
    def __init__(self):
        super().__init__(REPOSITORY)
        self.merge = {
            "sha": MERGE,
            "commit": {"verification": {"verified": True}},
        }
        self.main_run = {
            "id": 16, "run_attempt": 1, "event": "push",
            "head_branch": "main", "head_sha": MERGE, "status": "completed",
            "conclusion": "success",
        }
        self.main_jobs = [completed_job("Go vulncheck")]
        self.current_attempt = None

    def get(self, endpoint):
        if endpoint == f"commits/{MERGE}":
            return self.merge
        if endpoint == "actions/runs/16":
            return self.current_attempt or self.main_run
        raise AssertionError(endpoint)

    def pages(self, endpoint):
        if endpoint == f"actions/workflows/ci.yml/runs?event=push&branch=main&head_sha={MERGE}&per_page=100":
            return [{"workflow_runs": [self.main_run]}]
        if endpoint == "actions/runs/16/jobs?filter=latest&per_page=100":
            return [{"jobs": self.main_jobs}]
        raise AssertionError(endpoint)


class PullRequestTreeTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.repo = Path(scratch.name)
        self.git("init", "--quiet")
        self.base = self.commit("main")
        self.head = self.commit("PR", self.base)

    def git(self, *args):
        return subprocess.check_output(
            ["git", "-c", "user.name=CI fixture", "-c", "user.email=ci@example.test",
             "-c", "commit.gpgsign=false", *args],
            cwd=self.repo, text=True,
        ).strip()

    def commit(self, contents, *parents):
        (self.repo / "source.txt").write_text(contents)
        self.git("add", "source.txt")
        args = ["commit-tree", self.git("write-tree"), "-m", "CI fixture"]
        for parent in parents:
            args.extend(("-p", parent))
        return self.git(*args)

    def verify_candidate(self, checkout, candidate):
        self.git("checkout", "--detach", "--quiet", checkout)
        return subprocess.run(
            [sys.executable, "-B", str(SCRIPT), "pr", self.base, self.head, candidate],
            cwd=self.repo, text=True, capture_output=True,
        )

    def test_pr_candidate_matches_event_and_head_tree(self):
        candidate = self.commit("PR", self.base, self.head)
        result = self.verify_candidate(candidate, candidate)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(self.git("rev-parse", f"{self.head}^{{tree}}"), result.stdout)

    def test_pr_candidate_with_different_tree_is_rejected(self):
        candidate = self.commit("main and PR", self.base, self.head)
        result = self.verify_candidate(candidate, candidate)
        self.assertEqual(result.returncode, 1)
        self.assertIn("candidate tree differs", result.stderr)

    def test_pr_checkout_with_different_candidate_or_base_is_rejected(self):
        candidate = self.commit("PR", self.base, self.head)
        other_base = self.commit("updated main", self.base)
        wrong_base = self.commit("PR", other_base, self.head)
        for checkout, event_candidate in ((candidate, wrong_base), (wrong_base, wrong_base)):
            with self.subTest(checkout=checkout, event_candidate=event_candidate):
                result = self.verify_candidate(checkout, event_candidate)
                self.assertEqual(result.returncode, 1)
                self.assertIn("differs from the event's candidate or parents", result.stderr)


class TreeProofTest(unittest.TestCase):
    def setUp(self):
        self.api = TestGitHub()

    def test_release_uses_the_scan_when_issue_reporting_failed(self):
        self.api.main_run["conclusion"] = "failure"
        self.api.main_jobs.append(completed_job("Go vulncheck issue", "failure"))
        modules = ["github.com/example/golem/go"]
        with patch.object(proof, "release_modules", return_value=modules):
            self.assertEqual(proof.verify_release(self.api, MERGE, VERSION), modules)

    def test_release_requires_fresh_main_vulnerability_result(self):
        for jobs in ([], [completed_job("Go vulncheck", "skipped")],
                     [completed_job("Go vulncheck", "failure")]):
            with self.subTest(jobs=jobs):
                self.api.main_jobs = jobs
                with self.assertRaisesRegex(proof.MissingProof, "Go vulncheck"):
                    proof.verify_release(self.api, MERGE, VERSION)

    def test_release_rejects_vulnerability_evidence_from_another_commit(self):
        self.api.main_run["head_sha"] = "previous-commit"
        with self.assertRaisesRegex(proof.MissingProof, "latest push CI run"):
            proof.verify_release(self.api, MERGE, VERSION)

    def test_release_rejects_vulnerability_evidence_during_a_retry(self):
        self.api.current_attempt = dict(self.api.main_run, run_attempt=2)
        with self.assertRaisesRegex(proof.MissingProof, "changed during verification"):
            proof.verify_release(self.api, MERGE, VERSION)

    def test_release_requires_signed_commit(self):
        self.api.merge["commit"]["verification"]["verified"] = False
        with self.assertRaisesRegex(proof.MissingProof, "must be signed"):
            proof.verify_release(self.api, MERGE, VERSION)

    def test_release_resolves_all_annotated_tags_after_the_main_scan(self):
        tags = [f"refs/tags/{module}/{VERSION}" for module in proof.GO_MODULES]
        refs = "".join(f"annotation {tag}\n{MERGE} {tag}^{{}}\n" for tag in tags)
        with patch.object(proof.subprocess, "check_output", return_value=refs):
            self.assertEqual(
                proof.verify_release(self.api, MERGE, VERSION),
                [f"github.com/{REPOSITORY}/{module}" for module in proof.GO_MODULES],
            )

    def test_incomplete_or_wrong_tag_set_fails(self):
        tags = [f"refs/tags/{module}/{VERSION}" for module in proof.GO_MODULES]
        wrong_refs = [f"{MERGE} {tag}\n" for tag in tags[:-1]]
        for extra in ("", f"annotation {tags[-1]}\nwrong-tree {tags[-1]}^{{}}\n"):
            with patch.object(proof.subprocess, "check_output", return_value="".join(wrong_refs) + extra):
                with self.assertRaisesRegex(proof.MissingProof, "must resolve"):
                    proof.verify_release(self.api, MERGE, VERSION)

    def test_coverage_requires_exact_selected_outcomes(self):
        proof.verify_jobs(["success", "true:success", "false:skipped", "true:success", "true:success"])
        for result in ("true:skipped", "true:cancelled", "true:failure", ":skipped", "false:success"):
            with self.subTest(result=result), self.assertRaises(proof.MissingProof):
                proof.verify_jobs(["success", result, "false:skipped", "true:success", "true:success"])


if __name__ == "__main__":
    unittest.main()
