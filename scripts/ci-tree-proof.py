import argparse
import json
import re
import subprocess
import sys
from urllib.parse import urlencode


CI_WORKFLOW = "ci.yml"
GO_MODULES = (
    "go",
    "go/provider/sqlite",
    "go/provider/postgresql",
    "go/internal/tooling",
    "go/cmd/golem",
)


class MissingProof(Exception):
    pass


class GitHub:
    def __init__(self, repository):
        self.repository = repository

    def get(self, endpoint):
        return json.loads(self.request(endpoint))

    def pages(self, endpoint):
        return json.loads(self.request(endpoint, "--paginate", "--slurp"))

    def request(self, endpoint, *flags):
        return subprocess.check_output(
            ["gh", "api", f"repos/{self.repository}/{endpoint}", *flags],
            text=True,
            timeout=30,
        )

    def latest_run(self, event, branch, head):
        query = urlencode({
            "event": event, "branch": branch, "head_sha": head, "per_page": 100,
        })
        pages = self.pages(f"actions/workflows/{CI_WORKFLOW}/runs?{query}")
        runs = [run for page in pages for run in page["workflow_runs"]]
        require(runs, f"no {event} CI run for {head}")
        run = max(runs, key=lambda result: result["id"])
        require(
            (run["event"], run["head_branch"], run["head_sha"]) == (event, branch, head)
            and run["status"] == "completed",
            f"latest {event} CI run for {head} does not match the completed candidate",
        )
        return run

    def require_job(self, run, name):
        pages = self.pages(f'actions/runs/{run["id"]}/jobs?filter=latest&per_page=100')
        matching = [job for page in pages for job in page["jobs"] if job["name"] == name]
        require(
            len(matching) == 1
            and matching[0]["status"] == "completed"
            and matching[0]["conclusion"] == "success",
            f"{name} did not pass in run {run['id']}",
        )
        current = self.get(f'actions/runs/{run["id"]}')
        require(
            current["run_attempt"] == run["run_attempt"] and current["status"] == "completed",
            f"CI run {run['id']} changed during verification",
        )


def require(condition, message):
    if not condition:
        raise MissingProof(message)


def require_signed_commit(api, commit):
    result = api.get(f"commits/{commit}")
    require(
        result["sha"] == commit and result["commit"]["verification"]["verified"] is True,
        "the exact commit must be signed",
    )


def verify_pr_tree(base, head, candidate):
    checkout = subprocess.check_output(
        ["git", "rev-parse", "HEAD", "HEAD^1", "HEAD^2", "HEAD^{tree}", f"{head}^{{tree}}"],
        text=True,
        timeout=30,
    )
    commit, base_parent, head_parent, candidate_tree, head_tree = checkout.splitlines()
    require((commit, base_parent, head_parent) == (candidate, base, head),
            "the PR checkout differs from the event's candidate or parents")
    require(candidate_tree == head_tree,
            "the candidate tree differs from the PR head tree; update the PR branch with its base")
    return candidate_tree


def release_modules(repository, commit, version):
    require(re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?", version),
            "expected a Go release version")
    references = [f"refs/tags/{module}/{version}" for module in GO_MODULES]
    patterns = [value for ref in references for value in (ref, f"{ref}^{{}}")]
    output = subprocess.check_output(
        ["git", "ls-remote", "--tags", "origin", *patterns], text=True, timeout=30,
    )
    observed = {}
    for line in output.splitlines():
        target, ref = line.split()
        observed[ref] = target
    for ref in references:
        require(ref in observed and observed.get(f"{ref}^{{}}", observed[ref]) == commit,
                f"{ref} must resolve to the verified commit")
    return [f"github.com/{repository}/{module}" for module in GO_MODULES]


def verify_release(api, commit, version):
    require_signed_commit(api, commit)
    run = api.latest_run("push", "main", commit)
    api.require_job(run, "Go vulncheck")
    return release_modules(api.repository, commit, version)


def verify_jobs(results):
    require(results[0] == "success", "CI planning failed")
    for result in results[1:]:
        selected, conclusion = result.split(":", 1)
        require(selected in ("true", "false"), "CI plan is missing a check selection")
        expected = "success" if selected == "true" else "skipped"
        require(conclusion == expected, f"expected {expected}, received {conclusion}")


def main():
    parser = argparse.ArgumentParser()
    commands = parser.add_subparsers(dest="command", required=True)
    pr = commands.add_parser("pr")
    pr.add_argument("base")
    pr.add_argument("head")
    pr.add_argument("candidate")
    tag = commands.add_parser("tag")
    tag.add_argument("repository")
    tag.add_argument("commit")
    tag.add_argument("version")
    gate = commands.add_parser("verify-jobs")
    gate.add_argument("results", nargs=5)
    options = parser.parse_args()
    try:
        if options.command == "pr":
            tree = verify_pr_tree(options.base, options.head, options.candidate)
            print(f"Verified PR candidate {options.candidate} with tree {tree}")
        elif options.command == "tag":
            print(*verify_release(GitHub(options.repository), options.commit, options.version), sep="\n")
        else:
            verify_jobs(options.results)
    except (MissingProof, OSError, subprocess.SubprocessError, KeyError, TypeError, ValueError) as error:
        print(f"CI evidence unavailable: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
