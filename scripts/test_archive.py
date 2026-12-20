"""Run from the repository root with python3 -B."""
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import migrate_archive as archive

FIX = Path("testdata/archive")
BASE = Path("testdata/v0.13.4")
APPROVED = {
    "chain": "7534b420df630631a6ba8ddadd61f88d2bf20386099ca9e8429519112b4547e9",
    "denied": "c9d099600b366455098be954b428487ca29e5f9d87ec128462d531e6fc7f81e0",
    "superseded": "891110236474a29678ed11fdfd3938e88b71614a6696886d629f56709878089a",
}


class Migration(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        os.umask(0o077)
        temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temp.cleanup)
        cls.work = Path(temp.name) / "tools"
        subprocess.run(["sh", "scripts/build_archive.sh", cls.work], check=True)
        pinned = cls.work / "pinned"
        shutil.copyfile(FIX / "fixture.go.txt", pinned / "fixture.go")
        subprocess.run(["go", "run", "-mod=readonly", "fixture.go"], cwd=pinned, check=True)
        other = cls.work / "other"
        other.mkdir()
        for filename in ("go.mod", "go.sum"):
            shutil.copyfile(pinned / filename, other / filename)
        variant = (pinned / "fixture.go").read_text().replace('ID: "json"', 'ID: "foreign"')
        (other / "fixture.go").write_text(variant)
        subprocess.run(["go", "run", "-mod=readonly", "fixture.go"], cwd=other, check=True)
        current = cls.work / "current"
        current.mkdir()
        subprocess.run(["go", "run", "-mod=readonly", pinned / "fixture.go", current], check=True)

    def check_intent(self, plan):
        # Two fresh compilations of host inputs, independent of archived
        # manifests, the importer and its expectation calculation.
        for name, prior in self.auth["entries"].items():
            current = plan["entries"][name]
            if name.startswith("summary-"):
                state = "accepted" if name == "summary-accepted.json" else "proposed"
                for entry in (prior, current):
                    self.assertEqual(state, entry["state"])
                    self.assertEqual("accept-summary" if state == "accepted" else "", entry["decision"])
                continue
            for generation, item, version in [("pinned", prior, "old"), ("current", current, "new")]:
                directory = self.work / generation
                fixture = {"manifest.json": "accepted.json", "target.json": "chain.json"}.get(name, name)
                raw = (directory / fixture).read_bytes()
                expected = archive.decode(raw)
                if item["kind"] == "manifest":
                    expected = expected["manifest"]
                else:
                    self.assertEqual(archive.sha(raw), item["sha256"])
                self.assertEqual(expected.get("state", ""), item["state"])
                self.assertEqual(expected.get("decision_ref", ""), item["decision"])
                m = expected.get("manifest", expected)
                self.assertEqual(m["digest"], item["digest"])
                if item["kind"] != "compaction":
                    self.assertEqual(m["digest"], plan["links"][m["id"]][version])
                    intent = (directory / fixture).with_suffix(".expect").read_bytes()
                    self.assertEqual(archive.sha(intent), item["expectation"])

    def arrange(self, group="chain"):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.source = self.root / "old"
        self.source.mkdir()
        self.active = self.root / "CURRENT"
        self.active.write_bytes(b"old\n")
        self.authority = self.root / "owner"
        shutil.copyfile(FIX / (group + ".json"), self.authority)
        self.auth = archive.decode(self.authority.read_bytes())
        self.approval = self.root / "approval"
        self.approval.write_bytes(archive.encode(dict(owner="fixture", index=APPROVED[group], decision="approve")))
        for name in self.auth["entries"]:
            src = BASE / name
            shutil.copyfile(src if src.exists() else self.work / "pinned" / name, self.source / name)
        self.argv = ["--root", self.root, "--old", self.work / "old", "--new", self.work / "new",
                     "--authority", self.authority, "--approval", self.approval]

    def invoke(self, action, code=0):
        before = archive.read_set(self.source)
        active = self.active.read_bytes()
        p = subprocess.run([sys.executable, "-B", "scripts/migrate_archive.py", action, *self.argv],
                           capture_output=True)
        self.assertEqual(code, p.returncode, p.stderr)
        self.assertEqual(before, archive.read_set(self.source))
        if code or action not in ("switch", "rollback"):
            self.assertEqual(active, self.active.read_bytes())
        return p.stdout

    def test_pair(self):
        self.arrange()
        self.invoke("backup")
        before = set(self.root.iterdir())
        table = self.invoke("plan")
        self.check_intent(archive.decode(table))
        self.assertEqual(before, set(self.root.iterdir()))
        self.assertEqual(APPROVED["chain"], archive.sha(table))
        self.invoke("write")
        staged = self.root / "new"
        data = archive.read_set(staged)
        self.invoke("write")
        self.invoke("switch")
        self.invoke("switch")
        self.assertEqual(b"new\n", self.active.read_bytes())
        self.assertEqual(data, archive.read_set(staged))
        self.assertEqual(table, data["index.json"])
        plan = archive.decode(table)
        self.assertEqual(["extra", "one", "two"], plan["order"])
        self.assertEqual(plan["links"]["one"]["new"], archive.decode(data["chain.json"])["manifest"]["previous_record"]["digest"])
        for name in ("accepted.json", "chain.json", "manifest.json", "target.json", "extra.json"):
            prior = self.auth["entries"][name]
            current = plan["entries"][name]
            kind = prior["kind"]
            raw = (self.source / name).read_bytes()
            with self.assertRaises(ValueError):
                archive.codec(self.work / "new", "new", kind, raw)
            old = archive.codec(self.work / "old", "old", kind, raw, approved=prior["expectation"])
            new = archive.codec(self.work / "new", "new", kind, data[name], approved=current["expectation"])
            self.assertEqual(old.get("replay"), new.get("replay"))
            self.assertEqual(kind == "saved", "replay" in new)
            if name == "extra.json":
                self.assertEqual(old["reports"][0][3], new["reports"][0][3])
                for info, entry in [(old, prior), (new, current)]:
                    self.assertEqual(entry["digest"], info["reports"][0][2]["digest"])
        link = archive.decode(data["extra.json"])["manifest"]["compactions"][0]["record"]
        self.assertEqual(link["digest"], archive.decode(data["link.json"])["digest"])
        self.assertNotEqual(link["digest"], archive.decode(data["approved.json"])["digest"])
        for name in ("link.json", "approved.json", "summary-accepted.json", "summary-proposed.json"):
            self.assertEqual((self.source / name).read_bytes(), data[name])
        # Isolate post-switch writes alongside the sealed generation.
        (self.root / "new-events").write_bytes(b"later")
        self.invoke("rollback")
        self.assertEqual(b"old\n", self.active.read_bytes())
        self.assertEqual(archive.read_set(self.source), archive.read_set(self.root / "backup"))
        self.assertEqual(data, archive.read_set(staged))
        self.assertEqual(b"later", (self.root / "new-events").read_bytes())
        self.invoke("switch", 1)

    def test_unapproved(self):
        for group in ("denied", "superseded"):
            self.arrange(group)
            self.invoke("backup")
            self.check_intent(archive.decode(self.invoke("plan")))
            self.invoke("write")
            self.invoke("switch")
            name = group + ".json"
            new = archive.decode((self.root / "new" / name).read_bytes())
            old = archive.decode((self.source / name).read_bytes())
            for field in ("content", "omitted", "state", "decision_ref"):
                self.assertEqual(old.get(field), new.get(field))
            self.assertNotEqual("accepted", new["state"])

    def test_unknown_content(self):
        for state in ("accepted", "proposed", "superseded"):
            raw = (FIX / ("unknown-" + state + ".json")).read_bytes()
            kind = "saved" if state == "superseded" else "compaction"
            with self.subTest(state=state), self.assertRaises(ValueError):
                archive.codec(self.work / "old", "old", kind, raw)

    def test_occurrence(self):
        self.arrange()
        target = archive.decode((BASE / "target.json").read_bytes())
        target["previous_record"]["occurrence"] = "stage"
        target["digest"] = ""
        target["digest"] = archive.sha(archive.encode(target).strip())
        raw = json.dumps(target, separators=(",", ":")).encode()
        files = {"manifest.json": (BASE / "manifest.json").read_bytes(), "target.json": raw}
        self.auth["entries"] = {k: self.auth["entries"][k] for k in files}
        self.auth["count"] = 2
        self.auth["entries"]["target.json"].update(
            digest=target["digest"], sha256=archive.sha(raw),
            expectation="d5f65f54d54c5b85647003518083bc460d0e952d71c58e9c062c402b74a4e52b")
        from types import SimpleNamespace
        args = SimpleNamespace(old=self.work / "old", new=self.work / "new")
        result, table, _ = archive.convert(args, files, self.auth)
        parent = archive.decode(result["target.json"])["previous_record"]
        self.assertEqual("stage", parent["occurrence"])
        self.assertEqual(table["links"]["one"]["new"], parent["digest"])

    def test_unknown_profile(self):
        # A valid, digest-correct published encoding must still be refused.
        raw = (self.work / "other" / "extra.json").read_bytes()
        out = subprocess.run([self.work / "old", "old", "saved", "", ""], input=raw, capture_output=True)
        self.assertEqual(1, out.returncode)
        self.assertEqual(b"codec-profile", out.stderr.strip())

    def test_refuse(self):
        for fault in ("export", "portable", "frozen", "state", "decision", "expectation", "digest",
                      "missing", "proposal", "duplicate", "codec", "count"):
            with self.subTest(fault=fault):
                self.arrange()
                items = self.auth["entries"]
                first = items["accepted.json"]
                if fault in ("export", "portable", "frozen"):
                    self.auth[fault] = False
                elif fault in ("state", "decision", "expectation"):
                    first[fault] = "0" * 64
                elif fault == "count":
                    self.auth["count"] = 1
                elif fault in ("missing", "proposal"):
                    for name in (["link.json"] if fault == "proposal" else ["accepted.json", "manifest.json"]):
                        del items[name]
                        (self.source / name).unlink()
                        self.auth["count"] -= 1
                elif fault == "duplicate":
                    items["copy.json"] = first
                    self.auth["count"] += 1
                    shutil.copyfile(self.source / "accepted.json", self.source / "copy.json")
                else:
                    path = self.source / "accepted.json"
                    raw = path.read_bytes()
                    if fault == "digest":
                        raw = raw.replace(first["digest"].encode(), b"0" * 64)
                        first["digest"] = "0" * 64
                    else:
                        raw = raw.replace(b'"json"', b'"unknown"')
                    path.write_bytes(raw)
                    first["sha256"] = archive.sha(raw)
                self.authority.write_bytes(archive.encode(self.auth))
                self.invoke("backup", 1)
                self.assertFalse((self.root / "backup").exists())
        with self.assertRaisesRegex(ValueError, "cycle"):
            list(archive.ordered({"a": {"digest": "d", "previous_record": {"id": "a", "digest": "d"}}}))

    def test_interruption(self):
        self.arrange("denied")
        self.invoke("backup")
        approval = self.approval.read_bytes()
        self.approval.write_bytes(b"{}")
        self.invoke("write", 1)
        self.approval.write_bytes(approval)
        self.invoke("write")
        with mock.patch.object(sys, "argv", ["driver", "switch", *map(str, self.argv)]), \
                mock.patch.object(os, "replace", side_effect=lambda *_: signal.raise_signal(signal.SIGINT)), \
                self.assertRaises(SystemExit) as caught:
            archive.main()
        self.assertEqual(130, caught.exception.code)
        self.assertEqual(b"old\n", self.active.read_bytes())
        for folder in ("new", "backup"):
            path = self.root / folder / "denied.json"
            path.chmod(0o600)
            path.write_bytes(b"{}")
            self.invoke("switch", 1)


if __name__ == "__main__":
    unittest.main(verbosity=2)
