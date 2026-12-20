"""Prepare module sums, then verify a committed release using private archives."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import zipfile
from graphlib import TopologicalSorter

GIT = ["git", "-c", "commit.gpgSign=false", "-c", "tag.gpgSign=false", "-c", "push.gpgSign=false"]


def read(*args, cwd="."):
    return subprocess.check_output(args, cwd=cwd, text=True).strip()


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def next_version(kind):
    root = re.compile(r"refs/tags/v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")
    latest = (0, 0, 0)
    for row in sys.stdin:
        if row.strip():
            _, ref = row.split()
            match = root.fullmatch(ref)
            if match:
                latest = max(latest, tuple(map(int, match.groups())))
    major, minor, patch = latest
    require(major < 2 and (kind == "patch" or major == 0), "v2+ requires a semantic import-version migration")
    target = (major, minor, patch + 1) if kind == "patch" else (0, minor + 1, 0)
    print(".".join(map(str, latest)), "v" + ".".join(map(str, target)))


def verify_export(state, scratch):
    # Go consumes git archive, which may differ from a clean checkout after
    # line-ending conversion or export attributes. Never attest a different zip.
    candidate = (state / "candidate").read_text().strip()
    require(read(*GIT, "rev-parse", "HEAD") == candidate, "unexpected export commit")
    output = scratch / "export.zip"
    subprocess.run([*GIT, "-c", "core.autocrlf=input", "-c", "core.eol=lf", "archive",
                    "--format=zip", "-o", output, "--end-of-options", candidate], check=True)
    paths = set(subprocess.check_output([*GIT, "ls-files", "-z"]).decode().split("\0")[:-1])
    with zipfile.ZipFile(output) as exported:
        require(paths == {entry.filename for entry in exported.infolist() if not entry.is_dir()},
                "Git export inventory differs from checkout")
        for file in paths:
            path = Path(file)
            if not path.is_symlink():
                require(path.read_bytes() == exported.read(file), f"Git export differs from checkout: {file}")


def check_url(directory, url):
    # Git expands pushInsteadOf separately from ls-remote --get-url. Reject
    # applicable rules even when an explicit origin.pushurl would hide one.
    require(url not in read(*GIT, "remote", cwd=directory).splitlines(), "remote alias shadows URL")
    rules = subprocess.run([*GIT, "config", "--null", "--get-regexp", r"^url\..*\.pushinsteadof$"],
                           cwd=directory, stdout=subprocess.PIPE, text=True)
    require(rules.returncode in (0, 1), "cannot inspect push rewrite rules")
    for record in rules.stdout.split("\0"):
        if record:
            require(not url.startswith(record.partition("\n")[2]), "push URL rewrite")


def inventory(state):
    modules = (state / "modules").read_text().splitlines()
    paths = (state / "module-paths").read_text().splitlines()
    tracked = read(*GIT, "ls-files", "-z").split("\0")
    directories = set()
    for file in tracked:
        path = Path(file)
        if path.name != "go.mod" or any(p.startswith(".") or p == "vendor" for p in path.parts):
            continue
        require(not path.is_symlink() and path.is_file(), f"invalid manifest: {path}")
        directories.add(str(path.parent))
    require(modules == sorted(directories) and len(paths) == len(modules), "module inventory mismatch")
    require(re.fullmatch(r"[a-z0-9.-]+(?:/[a-z0-9_-]+)+", paths[0]), "invalid root path")
    result = {}
    for directory, name in zip(modules, paths):
        root = Path(directory)
        require(not (root / "go.sum").is_symlink(), "symlinked go.sum")
        expected = paths[0] if directory == "." else paths[0] + "/" + directory
        data = json.loads(read("go", "mod", "edit", "-json", cwd=root))
        require(name == expected == data["Module"]["Path"], "module path mismatch")
        result[name] = root, data
    return result


def archive(proxy, root, name, version):
    for file in (Path("LICENSE"), root / "LICENSE", root / "go.mod"):
        require(not file.is_symlink(), f"symlinked release input: {file}")
    base = proxy / name / "@v"
    base.mkdir(parents=True)
    (base / "list").write_text(version + "\n")
    (base / (version + ".info")).write_text(json.dumps({"Version": version, "Time": "2000-01-01T00:00:00Z"}))
    (base / (version + ".mod")).write_bytes((root / "go.mod").read_bytes())
    prefix = name + "@" + version + "/"
    with zipfile.ZipFile(base / (version + ".zip"), "w", zipfile.ZIP_DEFLATED) as output:
        def walk_error(error):
            raise error

        for directory, dirs, files in os.walk(root, onerror=walk_error):
            parent = Path(directory)
            regular = sorted(f for f in files if not (parent / f).is_symlink() and (parent / f).is_file())
            if parent != root and any(f.lower() == "go.mod" for f in regular):
                dirs.clear()
                continue
            # x/mod/zip since Go 1.24 keeps files directly inside vendor,
            # except for the module's own vendor/modules.txt.
            dirs[:] = [] if parent.name == "vendor" else sorted(d for d in dirs if d != ".git")
            for file in regular:
                path = parent / file
                relative = path.relative_to(root).as_posix()
                if relative not in {".hg_archival.txt", "vendor/modules.txt"}:
                    output.write(path, prefix + relative)
        if root != Path(".") and not (root / "LICENSE").exists() and Path("LICENSE").is_file():
            output.write("LICENSE", prefix + "LICENSE")


def graph(mode, state, scratch):
    modules = inventory(state)
    if mode == "inventory":
        return
    if mode == "verify":
        verify_export(state, scratch)
    version = (state / "version").read_text().strip()
    main = next(iter(modules))
    proxy = scratch / "proxy"
    # Keep public checksum checks enabled. Only this project's future versions
    # receive local sums. The temporary cache cannot affect ordinary builds.
    os.environ.update(GOWORK="off", GOPATH=str(scratch / "go"), GOMODCACHE=str(scratch / "cache"), GOSUMDB="sum.golang.org",
                      GONOSUMDB="none", GONOPROXY="none", GOPRIVATE="", GOTOOLCHAIN="local",
                      GOPROXY=proxy.as_uri() + ",https://proxy.golang.org")
    # Only exact internal pins from the private, single-version proxy may
    # bypass sumdb. No fallback or inherited exception for public releases.
    local = dict(os.environ, GOPROXY=proxy.as_uri(), GONOSUMDB=main)
    deps = {}
    for name, (_, data) in modules.items():
        require(not data.get("Replace"), f"{name}: replacement in candidate")
        deps[name] = []
        for req in data.get("Require") or []:
            path = req["Path"]
            if path == main or path.startswith(main + "/"):
                require(path in modules and req["Version"] == version, f"invalid pin: {path}")
                deps[name].append(path)
    for name in TopologicalSorter(deps).static_order():
        root = modules[name][0]
        if mode == "prepare" and deps[name]:
            subprocess.run(["go", "mod", "download", *deps[name]], cwd=root, env=local, check=True)
        archive(proxy, root, name, version)
    if mode == "prepare":
        return

    verify_archives(modules, scratch, main, version, local)
    matrix(state)


def verify_archives(modules, scratch, main, version, local):
    imports, commands = set(), set()
    for root, _ in modules.values():
        subprocess.run(["go", "list", "-deps", "-test", "-mod=readonly", "./..."],
                       cwd=root, stdout=subprocess.DEVNULL, check=True)
        packages = read("go", "list", "-mod=readonly", "-f",
                        '{{if .GoFiles}}{{.Name}} {{.ImportPath}}{{end}}', "./...", cwd=root)
        for line in packages.splitlines():
            if not line:
                continue
            package, path = line.split()
            if package == "main":
                commands.add(path)
            elif "internal" not in path.split("/"):
                imports.add(path)
    require(main in imports, "missing importable root package")
    consumer = scratch / "external"
    consumer.mkdir()
    requirements = "".join(f"require {name} {version}\n" for name in modules)
    (consumer / "go.mod").write_text("module example.invalid/consumer\n\ngo " +
                                     modules[main][1]["Go"] + "\n\n" + requirements)
    # Validate every zip, including command-only modules with no importers.
    subprocess.run(["go", "mod", "download", *modules], cwd=consumer, env=local, check=True)
    for index, command in enumerate(sorted(commands)):
        subprocess.run(["go", "build", "-mod=mod", "-o", str(scratch / f"program-{index}"), command],
                       cwd=consumer, check=True)
    selected = read("go", "list", "-m", "-f", "{{.Path}} {{.Version}}", *modules, cwd=consumer)
    require(set(selected.splitlines()) == {f"{name} {version}" for name in modules}, "external version drift")
    (consumer / "consumer.go").write_text("package consumer\n" + "".join(
        f'import _ "{path}"\n' for path in sorted(imports)))
    subprocess.run(["go", "mod", "tidy"], cwd=consumer, check=True)
    subprocess.run(["go", "build", "-mod=readonly", "./..."], cwd=consumer, check=True)


def matrix(state):
    os.environ["RELEASE_GATE"] = "1"
    candidate = (state / "candidate").read_text().strip()

    def unchanged():
        require(read(*GIT, "rev-parse", "HEAD") == candidate, "candidate changed during verification")
        require(not read(*GIT, "status", "--porcelain", "--untracked-files=all", "--ignored"),
                "candidate modified during verification")

    unchanged()
    targets = ("modules", "lint", "test", "test-integration", "test-e2e", "test-live",
               "vuln", "cover", "fuzz", "bench")
    for target in targets:
        print("candidate:", target, flush=True)
        with (state / ("gate-" + target + ".log")).open("a") as log:
            print("candidate", candidate, "target", target, file=log, flush=True)
            result = subprocess.run(["make", "--no-print-directory", target], stdout=log, stderr=subprocess.STDOUT)
            print("exit", result.returncode, file=log)
            result.check_returncode()
        unchanged()


if __name__ == "__main__":
    if sys.argv[1] == "version":
        next_version(sys.argv[2])
    elif sys.argv[1] == "url":
        check_url(*sys.argv[2:])
    else:
        with tempfile.TemporaryDirectory() as scratch:
            graph(sys.argv[1], Path(sys.argv[2]), Path(scratch))
