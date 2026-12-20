import importlib.util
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
PARENT = "base"
HEAD = "head"
TREE = "tested-tree"
VERSION = "v0.11.3"


def completed_job(name, conclusion="success"):
    return {"name": name, "status": "completed", "conclusion": conclusion}


class TestGitHub(proof.GitHub):
    def __init__(self):
        super().__init__(REPOSITORY)
        self.merge = {
            "sha": MERGE,
            "parents": [{"sha": PARENT}],
            "commit": {"tree": {"sha": TREE}, "verification": {"verified": True}},
        }
        self.pull_request = {
            "number": 12,
            "merged_at": "2026-01-01T00:00:00Z",
            "merge_commit_sha": MERGE,
            "base": {"ref": "main"},
            "head": {"ref": "patch", "sha": HEAD, "repo": {"full_name": REPOSITORY}},
        }
        self.tested_head = {"tree": {"sha": TREE}}
        self.pr_run = {
            "id": 15, "run_attempt": 1, "event": "pull_request",
            "head_branch": "patch", "head_sha": HEAD, "status": "completed",
            "conclusion": "success", "pull_requests": [{"number": 12}],
            "html_url": "https://example.test/ci/15",
        }
        self.main_run = {
            "id": 16, "run_attempt": 1, "event": "push",
            "head_branch": "main", "head_sha": MERGE, "status": "completed",
            "conclusion": "success", "html_url": "https://example.test/ci/16",
        }
        self.pr_jobs = [completed_job("PR verification #12")]
        self.main_jobs = [completed_job("Main verification"), completed_job("Go vulncheck")]
        self.newer_pr = None
        self.current_attempt = None

    def get(self, endpoint):
        if endpoint == f"commits/{MERGE}":
            return self.merge
        if endpoint == f"git/commits/{HEAD}":
            return self.tested_head
        if endpoint == "actions/runs/15":
            return self.current_attempt or self.pr_run
        if endpoint == "actions/runs/16":
            return self.main_run
        raise AssertionError(endpoint)

    def pages(self, endpoint):
        if endpoint.startswith("actions/workflows/ci.yml/runs?"):
            if "event=pull_request" in endpoint:
                pages = [{"workflow_runs": [self.pr_run]}]
                if self.newer_pr:
                    pages.append({"workflow_runs": [self.newer_pr]})
                return pages
            return [{"workflow_runs": [self.main_run]}]
        if endpoint == f"commits/{MERGE}/pulls?per_page=100":
            return [[self.pull_request]]
        if endpoint == "actions/runs/15/jobs?filter=latest&per_page=100":
            return [{"jobs": self.pr_jobs}]
        if endpoint == "actions/runs/16/jobs?filter=latest&per_page=100":
            return [{"jobs": self.main_jobs}]
        raise AssertionError(endpoint)


class TreeProofTest(unittest.TestCase):
    def setUp(self):
        self.api = TestGitHub()

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_equal_signed_squash_tree_reuses_passing_pr(self, command):
        self.assertEqual(proof.reusable_pr(self.api, MERGE), self.api.pr_run["html_url"])
        command.assert_called_once()

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_deleted_pr_branch_can_reuse_run_for_exact_pr(self, _command):
        self.api.pr_run["pull_requests"] = []
        self.assertEqual(proof.reusable_pr(self.api, MERGE), self.api.pr_run["html_url"])

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_changed_tree_requires_fallback(self, _command):
        self.api.tested_head["tree"]["sha"] = "different-tree"
        with self.assertRaisesRegex(proof.MissingProof, "differs"):
            proof.reusable_pr(self.api, MERGE)

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_direct_push_requires_fallback(self, _command):
        self.api.pull_request["merge_commit_sha"] = "different-commit"
        with self.assertRaisesRegex(proof.MissingProof, "one merged PR"):
            proof.reusable_pr(self.api, MERGE)

    @patch.object(proof.subprocess, "check_output", return_value=".github/workflows/ci.yml\n")
    def test_ci_owner_change_requires_fallback(self, _command):
        with self.assertRaisesRegex(proof.MissingProof, "verification scripts changed"):
            proof.reusable_pr(self.api, MERGE)

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_unrelated_pr_run_cannot_supply_proof(self, _command):
        self.api.pr_run["pull_requests"] = []
        self.api.pr_jobs = [completed_job("PR verification #23")]
        with self.assertRaisesRegex(proof.MissingProof, "PR verification #12"):
            proof.reusable_pr(self.api, MERGE)

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_newest_failed_run_cannot_reuse_older_success(self, _command):
        self.api.newer_pr = dict(self.api.pr_run, id=22, conclusion="failure")
        with self.assertRaisesRegex(proof.MissingProof, "latest pull_request"):
            proof.reusable_pr(self.api, MERGE)

    @patch.object(proof.subprocess, "check_output", return_value="")
    def test_missing_skipped_or_changed_attempt_cannot_pass(self, _command):
        for jobs in ([], [completed_job("PR verification #12", "skipped")]):
            with self.subTest(jobs=jobs):
                self.api.pr_jobs = jobs
                with self.assertRaisesRegex(proof.MissingProof, "PR verification"):
                    proof.reusable_pr(self.api, MERGE)
        self.api.pr_jobs = [completed_job("PR verification #12")]
        self.api.current_attempt = dict(self.api.pr_run, run_attempt=2)
        with self.assertRaisesRegex(proof.MissingProof, "changed during verification"):
            proof.reusable_pr(self.api, MERGE)

    def test_release_requires_fresh_main_vulnerability_result(self):
        self.api.main_jobs = [completed_job("Main verification")]
        with self.assertRaisesRegex(proof.MissingProof, "Go vulncheck"):
            proof.verify_release(self.api, MERGE, VERSION)

    def test_release_requires_signed_commit(self):
        self.api.merge["commit"]["verification"]["verified"] = False
        with self.assertRaisesRegex(proof.MissingProof, "must be signed"):
            proof.verify_release(self.api, MERGE, VERSION)

    def test_release_resolves_all_annotated_tags(self):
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
