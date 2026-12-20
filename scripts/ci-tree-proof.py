import argparse
import json
import re
import subprocess
import sys
from urllib.parse import urlencode


CI_WORKFLOW = "ci.yml"
PROOF_PATHS = (".github/workflows/", "scripts/")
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
            (run["event"], run["head_branch"], run["head_sha"], run["conclusion"])
            == (event, branch, head, "success")
            and run["status"] == "completed",
            f"latest {event} CI run for {head} has not passed",
        )
        return run

    def require_jobs(self, run, *names):
        pages = self.pages(f'actions/runs/{run["id"]}/jobs?filter=latest&per_page=100')
        jobs = [job for page in pages for job in page["jobs"]]
        for name in names:
            matching = [job for job in jobs if job["name"] == name]
            require(
                len(matching) == 1
                and matching[0]["status"] == "completed"
                and matching[0]["conclusion"] == "success",
                f"{name} did not pass in run {run['id']}",
            )
        current = self.get(f'actions/runs/{run["id"]}')
        require(
            current["run_attempt"] == run["run_attempt"]
            and current["status"] == "completed"
            and current["conclusion"] == "success",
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
    return result


def require_unchanged_verifier(parent, commit):
    changed = subprocess.check_output(
        ["git", "diff", "--name-only", parent, commit, "--", *PROOF_PATHS,
         ":(glob,exclude)**/*old/**"],
        text=True,
        timeout=30,
    )
    require(not changed, "the workflows or verification scripts changed")


def reusable_pr(api, commit):
    merged = require_signed_commit(api, commit)
    require(len(merged["parents"]) == 1, "expected a squash merge with one parent")
    require_unchanged_verifier(merged["parents"][0]["sha"], commit)
    candidates = [
        pr for page in api.pages(f"commits/{commit}/pulls?per_page=100") for pr in page
        if pr["merged_at"] and pr["merge_commit_sha"] == commit and pr["base"]["ref"] == "main"
    ]
    require(len(candidates) == 1, "expected one merged PR for this exact commit")
    pr = candidates[0]
    head = pr["head"]
    require(head["repo"] and head["repo"]["full_name"] == api.repository,
            "the PR head must belong to this repository")
    tested_head = api.get(f'git/commits/{head["sha"]}')
    require(tested_head["tree"]["sha"] == merged["commit"]["tree"]["sha"],
            "the signed merge tree differs from the PR head tree")
    run = api.latest_run("pull_request", head["ref"], head["sha"])
    api.require_jobs(run, f"PR verification #{pr['number']}")
    return run["html_url"]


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
    api.require_jobs(run, "Main verification", "Go vulncheck")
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
    for name in ("main", "tag"):
        command = commands.add_parser(name)
        command.add_argument("repository")
        command.add_argument("commit")
        if name == "tag":
            command.add_argument("version")
    gate = commands.add_parser("verify-jobs")
    gate.add_argument("results", nargs=5)
    options = parser.parse_args()
    try:
        if options.command == "main":
            url = reusable_pr(GitHub(options.repository), options.commit)
            print(f"Reusing successful PR checks from {url}", file=sys.stderr)
            print("true")
        elif options.command == "tag":
            print(*verify_release(GitHub(options.repository), options.commit, options.version), sep="\n")
        else:
            verify_jobs(options.results)
    except (MissingProof, OSError, subprocess.SubprocessError, KeyError, TypeError, ValueError) as error:
        print(f"CI evidence unavailable: {error}", file=sys.stderr)
        if options.command == "main":
            print("false")
        else:
            return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
