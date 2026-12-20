"""Offline, owner-operated copy migration. No database or model connections."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import stat
import subprocess
import sys
import tempfile


def need(condition, reason):
    if not condition:
        raise ValueError(reason)


def unique(items):
    result = {}
    for key, value in items:
        need(key not in result, "duplicate field")
        result[key] = value
    return result


def decode(raw):
    return json.loads(raw, object_pairs_hook=unique)


def encode(data):
    return json.dumps(data, sort_keys=True, separators=(",", ":"), allow_nan=False).encode() + b"\n"


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def private(path, directory=False):
    info = path.lstat()
    expected = stat.S_ISDIR if directory else stat.S_ISREG
    need(expected(info.st_mode) and info.st_uid == os.geteuid() and not info.st_mode & 0o077,
         "private owner path required")
    return path


def read_set(folder):
    return {p.name: private(p).read_bytes() for p in private(folder, True).iterdir()}


def sync_dir(folder):
    fd = os.open(folder, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def write(path, raw):
    with path.open("xb") as out:
        out.write(raw)
        out.flush()
        os.fchmod(out.fileno(), 0o400)
        os.fsync(out.fileno())


def publish(folder, files):
    if folder.exists():
        need(read_set(folder) == files, "destination differs")
        return
    # Interrupted copies remain separate, never an active version.
    temp = Path(tempfile.mkdtemp(prefix=".partial-", dir=folder.parent))
    for name, data in files.items():
        write(temp / name, data)
    need(read_set(temp) == files, "copy mismatch")
    temp.chmod(0o500)
    sync_dir(temp)
    temp.rename(folder)
    sync_dir(folder.parent)


def codec(binary, action, kind, raw, previous="", approved=""):
    result = subprocess.run([binary, action, kind, previous, approved], input=raw,
                            capture_output=True, timeout=60)
    need(result.returncode == 0, action + " codec refused")
    return result.stdout if action == "upgrade" else decode(result.stdout)


def ordered(records):
    pending = dict(records)
    done = set()
    while pending:
        ready = []
        for key, manifest in pending.items():
            ref = manifest.get("previous_record")
            if ref is not None:
                need(ref["id"] in records and ref["digest"] == records[ref["id"]]["digest"],
                     "missing previous record")
                if ref["id"] not in done:
                    continue
            ready.append(key)
        need(ready, "dependency cycle")
        for key in sorted(ready):
            yield key
            del pending[key]
            done.add(key)


def summary(raw, kind):
    data = decode(raw)
    m = data["manifest"] if kind == "saved" else data
    return m, {"id": m["id"], "digest": m["digest"], "sha256": sha(raw),
               "state": data.get("state", ""), "decision": data.get("decision_ref", "")}


def verify_source(args, files, authority):
    need(set(authority) == {"version", "export", "portable", "owner", "frozen", "count", "entries"}
         and type(authority["count"]) is int and isinstance(authority["owner"], str)
         and authority["owner"].strip() and isinstance(authority["entries"], dict), "invalid authority")
    need(authority["version"] == "v0.13.4" and authority["export"] is True
         and authority["portable"] is True and authority["owner"] and authority["frozen"] is True,
         "owner authorization required")
    items = authority["entries"]
    need(files and len(files) == authority["count"] and set(files) == set(items), "inventory mismatch")
    records, groups, proposals = {}, {}, set()
    summaries, decisions = {}, set()
    for name in sorted(files):
        item, raw = items[name], files[name]
        need(re.fullmatch(r"[a-z0-9][a-z0-9_-]*\.json", name) and name != "index.json", "invalid name")
        kind = item["kind"]
        need(kind in ("saved", "manifest", "compaction") and item["sha256"] == sha(raw), "source mismatch")
        m, facts = summary(raw, kind)
        need(set(item) == set(facts) | {"kind"} | (set() if kind == "compaction" else {"expectation"}),
             "invalid inventory entry")
        need(all(item[k] == value for k, value in facts.items()), "decision mismatch")
        key = m["id"]
        if kind == "compaction":
            body = {k: v for k, v in m.items() if k not in ("digest", "state", "decision_ref")}
            identity = (key, m["state"])
            need(identity not in decisions and summaries.setdefault(key, body) == body, "compaction collision")
            decisions.add(identity)
            if m["state"] == "proposed":
                ref = (key, m["digest"])
                need(ref not in proposals, "duplicate proposal")
                proposals.add(ref)
            continue
        need(records.setdefault(key, m) == m, "manifest collision")
        group = groups.setdefault(key, {})
        need(kind not in group, "duplicate identity")
        group[kind] = name
    for m in records.values():
        for link in m.get("compactions") or []:
            ref = link["record"]
            need((ref["id"], ref["digest"]) in proposals, "missing compaction proposal")
    order = list(ordered(records))
    checked = {}
    for name, item in items.items():
        kind = item["kind"]
        wanted = item.get("expectation", "")
        need(kind == "compaction" or re.fullmatch("[0-9a-f]{64}", wanted), "expectation required")
        checked[name] = codec(args.old, "old", kind, files[name], approved=wanted)
    return order, records, groups, checked


def convert(args, files, authority):
    order, records, groups, checked = verify_source(args, files, authority)
    result, links, entries = {}, {}, {}
    for key in order:
        old = records[key]
        prior = old.get("previous_record")
        mapped = links[prior["id"]]["new"] if prior else ""
        for kind, name in sorted(groups[key].items()):
            raw = codec(args.new, "upgrade", kind, files[name], previous=mapped)
            m, facts = summary(raw, kind)
            original = decode(files[name])
            expected = original["manifest"] if kind == "saved" else original
            expected.update(revision=2, target_omissions=None, digest=m["digest"])
            if prior:
                expected["previous_record"]["digest"] = mapped
            for output in expected["compile_configuration"]["outputs"]:
                output["on_budget_overflow"] = ""
            need(encode(original) == encode(decode(raw)), "unexpected transformation")
            need(m["id"] == key and m["revision"] == 2 and not m["target_omissions"], "invalid outcome")
            link = {"old": old["digest"], "new": m["digest"]}
            need(links.setdefault(key, link) == link, "mapping collision")
            info = codec(args.new, "new", kind, raw)
            entries[name] = dict(facts, kind=kind, **info)
            result[name] = raw
    for name, item in authority["entries"].items():
        if item["kind"] == "compaction":
            codec(args.new, "new", "compaction", files[name])
            result[name] = files[name]
            entries[name] = item
    index = {"version": "v0.14.0", "owner": authority["owner"], "authority": sha(encode(authority)),
             "order": order, "links": links, "entries": entries, "count": len(entries)}
    return result, index, checked


def current(root):
    return private(root / "CURRENT").read_bytes()


def switch(root, before, after):
    need(current(root) == before, "active version changed")
    fd, name = tempfile.mkstemp(dir=root, prefix=".pointer-")
    with os.fdopen(fd, "wb") as pointer:
        pointer.write(after)
        pointer.flush()
        os.fsync(pointer.fileno())
    os.replace(name, root / "CURRENT")
    sync_dir(root)


def run(args):
    root = private(args.root, True)
    active = current(root)
    need(active in (b"old\n", b"new\n"), "unknown active version")
    decision = private(args.authority).read_bytes()
    authority = decode(decision)
    source = read_set(root / "old")
    if args.action == "backup":
        need(active == b"old\n", "old version required")
        verify_source(args, source, authority)
        publish(root / "backup", source)
        return
    backup = read_set(root / "backup")
    need(all(not p.lstat().st_mode & 0o222 for p in [root / "backup", *(root / "backup").iterdir()]),
         "backup must be read-only")
    need(backup == source, "backup mismatch")
    if args.action == "rollback":
        need(active == b"new\n", "new version required")
        verify_source(args, backup, authority)
        need(private(args.authority).read_bytes() == decision, "authority changed")
        need(read_set(root / "old") == source and read_set(root / "backup") == source, "archive changed")
        # Leave the whole new generation, including any later events, in quarantine.
        switch(root, active, b"old\n")
        return
    if active == b"old\n":
        need(not os.path.lexists(root / "new-events"), "quarantined events")
    result, index, checked = convert(args, backup, authority)
    table = encode(index)
    if args.action == "plan":
        sys.stdout.buffer.write(table)
        return
    need(args.approval is not None, "new index approval required")
    proof = private(args.approval).read_bytes()
    need(decode(proof) == {"owner": authority["owner"], "index": sha(table), "decision": "approve"},
         "new index not approved")
    for name, item in index["entries"].items():
        if item["kind"] == "compaction":
            continue
        audit = codec(args.new, "new", item["kind"], result[name], approved=item["expectation"])
        need(audit.get("replay") == checked[name].get("replay"), "replay differs")
    result["index.json"] = table
    need(private(args.authority).read_bytes() == decision and private(args.approval).read_bytes() == proof,
         "authority changed")
    need(read_set(root / "old") == source and read_set(root / "backup") == source, "archive changed")
    if args.action == "write":
        need(active == b"old\n", "old version required")
        publish(root / "new", result)
    else:
        need(read_set(root / "new") == result, "staged set differs")
        if active != b"new\n":
            switch(root, active, b"new\n")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["backup", "plan", "write", "switch", "rollback"])
    for option in ("root", "authority", "approval", "old", "new"):
        parser.add_argument("--" + option, type=Path, required=option != "approval")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    try:
        run(parser.parse_args())
    except KeyboardInterrupt:
        sys.exit(130)
    except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError, AttributeError) as exc:
        print(str(exc) if type(exc) is ValueError else "archive operation failed", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
