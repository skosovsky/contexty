"""Run one Make profile, retaining discovery, test outcomes and process status."""
from datetime import datetime
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

PREFIX = {"integration": "TestIntegration", "e2e": "TestE2E", "live": "TestLive"}
VULN = "v1.11.0"


def run(*args, capture=False):
    print("+", *args, flush=True)
    result = subprocess.run(args, stdout=subprocess.PIPE if capture else None, text=True)
    print("exit", result.returncode, flush=True)
    if result.returncode:
        if capture:
            print(result.stdout)
        result.check_returncode()
    return result.stdout


def inventory():
    helper = Path(__file__).resolve().with_name("testsource.go")
    return json.loads(run("go", "run", str(helper), capture=True))


def discover(flags, declarations):
    # Inspect Go's generated test registrations. A package TestMain can exit
    # before testing.M.Run, hiding every declaration from go test -list.
    template = (r'{{if not .ForTest}}{{.ImportPath}}{{"\t"}}'
                '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}'
                r'{{range .TestGoFiles}}{{"\t"}}_test/{{.}}{{end}}'
                r'{{range .XTestGoFiles}}{{"\t"}}_xtest/{{.}}{{end}}'
                '{{else if and (eq .Name "main") .GoFiles}}{{index .GoFiles 0}}{{end}}{{end}}')
    output = run("go", "list", "-test", *flags, "-f", template, "./...", capture=True)
    packages = {}
    files = {}
    for line in output.splitlines():
        if not line:
            continue
        package, value, *suite = line.split("\t")
        packages[package] = value
        for entry in suite:
            alias, file = entry.split("/", 1)
            files[str(Path(value) / file)] = package, alias, file
    if not files:
        return set()
    # Equal names in mutually exclusive files are independent implementations.
    sources = {}
    for path, (package, alias, file) in files.items():
        funcs = declarations.get(os.path.relpath(path))
        if funcs is None:
            raise ValueError(f"test file missing from inventory: {path}")
        for func in funcs:
            sources[package, alias, func] = file
    names, seen = set(), set()
    for package in sorted({entry[0] for entry in files.values()}):
        filename = packages.get(package + ".test")
        if not filename or not Path(filename).is_absolute():
            raise ValueError(f"no test registry for {package}")
        registry = Path(filename).read_text()
        if "testing.InternalTest{" not in registry:
            raise ValueError(f"unrecognized Go test registry for {package}")
        for line in registry.splitlines():
            if line.strip().startswith('{"'):
                registration = re.match(r'^\s*\{"(\w+)",\s*(_x?test)\.', line)
                if not registration:
                    raise ValueError(f"unknown registration in {package}")
                key = (package, registration[1])
                if key[1].startswith("TestLive") and "-tags=live" not in flags:
                    raise ValueError(f"live registration outside live profile: {key}")
                if key in seen:
                    raise ValueError(f"duplicate test registration: {key}")
                seen.add(key)
                source = sources.get((package, registration[2], registration[1]))
                if not source:
                    raise ValueError(f"unknown declaration: {key}")
                names.add((*key, source))
    return names


def performance(profile, strict):
    declarations = inventory()
    fuzz = profile == "fuzz"
    tags = ["-tags=fuzz"] if fuzz else []
    names = discover(tags, declarations)
    prefix = "Fuzz" if fuzz else "Benchmark"
    ordinary = (discover([], declarations) if fuzz else names) | discover(["-race"], declarations)
    tagged = (names if fuzz else discover(["-tags=bench"], declarations)) | discover(["-race", "-tags=" + profile], declarations)
    available = ordinary | tagged
    selected = {key for key in names if key[1].startswith(prefix)}
    print("selected", len(selected), "unselected", len(available - selected))
    for key in sorted(available):
        print("selected" if key in selected else "unselected", *key)
    hidden = {key for key in available - selected if key[1].startswith(prefix)}
    missing = hidden | (tagged - ordinary - selected)
    if missing:
        raise ValueError(f"targets excluded by {profile} build flags or filter: {sorted(missing)}")
    for package, name, _ in sorted(selected):
        flags = ["-fuzz=^" + name + "$", "-fuzztime=30s", "-timeout=90s"] if fuzz else [
            "-bench=^" + name + "$", "-benchmem"]
        output = run("go", "test", "-json", *tags, "-run=^$", *flags, package, capture=True)
        print(output, end="")
        events = [json.loads(line) for line in output.splitlines()]
        if any(event["Action"] in ("fail", "build-fail") for event in events):
            raise ValueError(f"failure reported by {package} {name}")
        skipped = [event["Test"] for event in events if event.get("Test") and event["Action"] == "skip"]
        if strict and skipped:
            raise ValueError(f"release skipped targets: {skipped}")
        results = [event for event in events if event.get("Package") == package
                   and event.get("Test", "").split("/")[0] == name]
        if fuzz:
            measured = any(e["Action"] == "pass" and e["Test"] == name for e in results)
        else:
            # test2json may split a benchmark line before its iteration count.
            report = "".join(e.get("Output", "") for e in results)
            measured = re.search(r"^" + re.escape(name) + r"(?:/\S+)?(?:-\d+)?[ \t]+[1-9]\d*\s+",
                                 report, re.MULTILINE)
        if not measured and name not in skipped:
            raise ValueError(f"missing result: {package} {name}")


def tests(profile, strict):
    declarations = inventory()
    tags = ["-tags=" + profile] if profile in PREFIX else []
    flags = [] if profile == "cover" else ["-race"]
    names = discover([*flags, *tags], declarations)
    if flags:
        excluded = discover(tags, declarations) - names
        if excluded:
            raise ValueError(f"tests hidden by -race: {sorted(excluded)}")
    prefix = PREFIX.get(profile, "")
    selected = {key for key in names if key[1].startswith(prefix) and not key[1].startswith("Benchmark")}
    for key in sorted(names - selected):
        print("unselected", *key)
    if tags:
        missing = names - discover(flags, declarations) - selected
        if missing:
            raise ValueError(f"tagged tests outside {prefix}: {sorted(missing)}")
    with tempfile.TemporaryDirectory() as tmp:
        coverage = str(Path(tmp) / "coverage.out")
        flags = ["-coverprofile=" + coverage] if profile == "cover" else ["-race"]
        if tags:
            flags += ["-timeout=30m", "-run=^" + prefix]
        args = ["go", "test", "-json", "-count=1", *tags, *flags, "./..."]
        print("+", *args, flush=True)
        finished, skipped, failures = set(), set(), set()
        with subprocess.Popen(args, stdout=subprocess.PIPE, text=True) as proc:
            for line in proc.stdout:
                print(line, end="")
                event = json.loads(line)
                if event["Action"] in ("fail", "build-fail"):
                    failures.add((event.get("Package", ""), event.get("Test", "")))
                if "Test" in event and event["Action"] in ("pass", "skip", "fail"):
                    key = event["Package"], event["Test"]
                    finished.add(key)
                    if event["Action"] == "skip":
                        skipped.add(key)
        print("exit", proc.returncode, "selected", len(selected), "unselected", len(names-selected),
              "finished including subtests", len(finished), "skipped", len(skipped))
        if proc.returncode:
            raise subprocess.CalledProcessError(proc.returncode, args)
        if failures:
            raise ValueError(f"test failures: {sorted(failures)}")
        missing = {key[:2] for key in selected} - finished
        if missing:
            raise ValueError(f"missing results: {sorted(missing)}")
        if strict and skipped:
            raise ValueError(f"release skipped tests: {sorted(skipped)}")
        if profile == "cover":
            run("go", "tool", "cover", "-func=" + coverage)


PUBLIC_DB = "https://vuln.go.dev"


def vuln():
    db = os.getenv("VULN_DB", PUBLIC_DB)
    if db != PUBLIC_DB and (not db.startswith("file:///") or os.getenv("RELEASE_GATE")):
        raise ValueError("only local fixtures may override the public database")
    # Read metadata from the actual scan, not a separate version probe.
    args = ["govulncheck", "-db", db, "-show", "traces,version", "./..."]
    print("+", *args, flush=True)
    result = subprocess.run(args, capture_output=True, text=True)
    print(result.stdout, end="")
    print(result.stderr, file=sys.stderr, end="")
    print("exit", result.returncode, flush=True)
    header, _, body = result.stdout.partition("\n\n")
    expected = (r"Go: go\d+\.\d+\.\d+\nScanner: govulncheck@" + re.escape(VULN)
                + r"\nDB: " + re.escape(db) + r"\nDB updated: (.+) \+0000 UTC")
    match = re.fullmatch(expected, header)
    if result.stderr or not match:
        raise ValueError("unexpected scanner output or missing database status")
    datetime.strptime(match[1], "%Y-%m-%d %H:%M:%S")
    # The scanner also reports unused vulnerable modules. Preserve the full
    # advisory in logs and distinguish it from a reachable symbol finding.
    summary = body.removeprefix("=== Symbol Results ===\n\n")
    if result.returncode or not summary.startswith("No vulnerabilities found.\n"):
        raise ValueError("scan failed or vulnerabilities found")


def main(profile, modules):
    # GOFLAGS can also come from go env -w. The runner owns all build tags.
    os.environ["GOENV"] = "off"
    os.environ.pop("GOFLAGS", None)
    root = Path.cwd()
    failed = False
    if not modules:
        raise ValueError("empty module inventory")
    for module in modules:
        os.chdir(root / module)
        print(f"[{profile}] {module}", flush=True)
        try:
            if profile == "vuln":
                vuln()
            elif profile == "lint":
                run("golangci-lint", "config", "verify")
                run("golangci-lint", "fmt", "--diff")
                run("golangci-lint", "run", "--allow-serial-runners", "./...")
            elif profile in {"bench", "fuzz"}:
                performance(profile, bool(os.getenv("RELEASE_GATE")))
            else:
                tests(profile, bool(os.getenv("RELEASE_GATE")))
        except (OSError, ValueError, subprocess.CalledProcessError) as exc:
            print(f"[{profile}] {module} FAILED: {exc}", file=sys.stderr)
            failed = True
    return int(failed)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1], sys.argv[2:]))
