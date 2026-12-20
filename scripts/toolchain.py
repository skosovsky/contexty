"""Verify release inputs independently of the CI runner's working directory."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys

MODULES = (".", "adapters/store/postgres", "adapters/store/redis", "integration/chat")


def output(*cmd, cwd="."):
    return subprocess.check_output(cmd, cwd=cwd, text=True).strip()


def check():
    os.environ.update(GOWORK="off", GOENV="off", GOTOOLCHAIN="local")
    modules = output("make", "--no-print-directory", "-s", "modules").splitlines()
    if tuple(modules) != MODULES:
        sys.exit(f"unexpected module inventory: {modules}")
    go = output("go", "env", "GOVERSION")
    lint = output("golangci-lint", "version")
    if go != "go1.27.5" or not re.search(r"\bversion 2\.16\.0 built with go1\.27\.5\b", lint):
        sys.exit(f"unexpected toolchain: {go}, {lint}")
    print(go, lint)
    for module in modules:
        declared = output("go", "mod", "edit", "-json", cwd=module)
        if not (Path(module) / "go.mod").is_file():
            sys.exit(f"missing manifest: {module}")
        print(module, json.loads(declared)["Go"])
        subprocess.run(["go", "list", "-deps", "-test", "-mod=readonly",
                        "-tags=integration,e2e,live,fuzz", "./..."], cwd=module,
                       stdout=subprocess.DEVNULL, check=True)
        subprocess.run(["go", "mod", "verify"], cwd=module, check=True)
        subprocess.run(["go", "mod", "tidy", "-diff"], cwd=module, check=True)
    nonstandard = output("go", "list", "-deps", "-f",
                         "{{if not .Standard}}{{.ImportPath}}{{end}}", ".")
    if nonstandard != "github.com/skosovsky/contexty":
        sys.exit(f"unexpected core imports: {nonstandard}")


if __name__ == "__main__":
    check()
