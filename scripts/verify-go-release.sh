#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 3 ] || [[ "$3" != go/v* ]]; then
    echo "Usage: bash scripts/verify-go-release.sh REPOSITORY COMMIT go/VERSION" >&2
    exit 2
fi

release_repo="$1"
release_commit=$(git rev-parse --verify "$2^{commit}")
release_version=${3#go/}
test "$(git rev-parse HEAD)" = "$release_commit"
release_module_paths=$(python3 -B scripts/ci-tree-proof.py tag "$release_repo" "$release_commit" "$release_version")
unset GH_TOKEN

release_scratch=$(mktemp -d "${TMPDIR:-/tmp}/golem-release-check.XXXXXXXX")
trap 'rm -rf -- "$release_scratch"' EXIT
export GOWORK=off GOENV=off GOTOOLCHAIN=local GOFLAGS='-p=1 -modcacherw' GOMAXPROCS="${GOMAXPROCS:-2}"
export GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org
export GOPRIVATE='' GONOPROXY=none GONOSUMDB=none GOINSECURE=''
export GOMODCACHE="$release_scratch/modcache" GOBIN="$release_scratch/bin"

release_modules=()
while IFS= read -r module; do
    release_modules+=("$module@$release_version")
done <<< "$release_module_paths"

release_fixture=()
while IFS= read -r -d '' path; do
    release_fixture+=("$path")
done < <(git ls-files -z -- go/examples/kernel ':(glob,exclude)go/examples/kernel/**/*old/**')
test "${#release_fixture[@]}" -gt 0
git archive "$release_commit" -- "${release_fixture[@]}" | tar -xf - -C "$release_scratch"

cd "$release_scratch"
if ! go mod download -json "${release_modules[@]}" > modules.json; then
    echo "Public module download failed. Retrying in 30 seconds."
    sleep 30
    if ! go mod download -json "${release_modules[@]}" > modules.json; then
        cat modules.json >&2
        exit 1
    fi
fi
go install "github.com/$release_repo/go/cmd/golem@$release_version"
go version -m "$GOBIN/golem" > cli-build.txt
python3 - "$release_commit" "$release_version" "${release_modules[@]}" <<'PY'
import json
import sys
from pathlib import Path

commit, version, *requests = sys.argv[1:]
expected = set(request.split("@", 1)[0] for request in requests)
found = {}
decoder = json.JSONDecoder()
result = Path("modules.json").read_text().strip()
while result:
    module, end = decoder.raw_decode(result)
    result = result[end:].lstrip()
    path = module["Path"]
    if path not in expected or path in found or module["Version"] != version:
        raise SystemExit(f"unexpected public module {path}@{module['Version']}")
    if module.get("Origin", {}).get("Hash") != commit:
        raise SystemExit(f"public module {path} does not identify commit {commit}")
    if not all(module.get(key, "").startswith("h1:") for key in ("Sum", "GoModSum")):
        raise SystemExit(f"public module {path} is missing a verified checksum")
    found[path] = module["Sum"]
    print(f"Verified {path}@{version} at {commit}")

if found.keys() != expected:
    raise SystemExit("public module set is incomplete")

cli_modules = {}
for line in Path("cli-build.txt").read_text().splitlines()[1:]:
    fields = line.split()
    if fields and fields[0] == "=>":
        raise SystemExit("the installed CLI contains a module replacement")
    if len(fields) == 4 and fields[0] in ("mod", "dep") and fields[1] in expected:
        cli_modules[fields[1]] = (fields[2], fields[3])

if cli_modules != {path: (version, checksum) for path, checksum in found.items()}:
    raise SystemExit("installed CLI does not use all verified public modules")
PY
"$GOBIN/golem" version --json | jq -e --arg version "$release_version" '.version == $version'
cd "$release_scratch/go/examples/kernel"
"$GOBIN/golem" check --schema ./kernel --app-out ./kernel --migrations migrations
go mod verify
