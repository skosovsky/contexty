"""Offline acceptance of the Make runner against disposable modules."""
import json
import os
from pathlib import Path
import runpy
import shutil
import zipfile
import subprocess
import tempfile
import unittest


class CheckTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root / "scripts").mkdir()
        for file in ("Makefile", "scripts/check.py", "scripts/testsource.go"):
            shutil.copy(file, self.root / file)
        self.write("go.mod", "module example.invalid/check\n\ngo 1.27.1\n")
        self.write("main.go", 'package main\n\nimport "fmt"\n\nfunc main() { fmt.Println("fixture") }\n')

    def write(self, file, content):
        path = self.root / file
        path.parent.mkdir(exist_ok=True, parents=True)
        path.write_text(content)

    def make(self, target, **env):
        return subprocess.run(["make", target], cwd=self.root, text=True,
                              env=dict(os.environ, GOPROXY="off", RELEASE_GATE="", **env),
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def build_archive(self):
        archive = runpy.run_path("scripts/release_graph.py")["archive"]
        cwd = Path.cwd()
        try:
            os.chdir(self.root)
            archive(Path("proxy"), Path("widget"), "example.invalid/widget", "v0.1.0")
        finally:
            os.chdir(cwd)

    def test_unsafe_license(self):
        self.write("widget/go.mod", "module example.invalid/widget\n\ngo 1.27.1\n")
        with tempfile.TemporaryDirectory() as outside:
            target = Path(outside) / "private"
            target.write_text("synthetic")
            (self.root / "LICENSE").symlink_to(target)
            with self.assertRaisesRegex(SystemExit, "LICENSE"):
                self.build_archive()
        self.assertFalse((self.root / "proxy").exists())

    def test_module_files(self):
        self.write("widget/go.mod", "module example.invalid/widget\n\ngo 1.27.1\n")
        self.write("LICENSE", "fixture")
        included = {"vendor/README.md", "pkg/vendor/vendor.go", "pkg/.hg_archival.txt"}
        for name in included | {"vendor/modules.txt", "vendor/lib/x", ".hg_archival.txt", "sub/GO.MOD", "sub/file"}:
            self.write("widget/" + name, "fixture")
        self.build_archive()
        with zipfile.ZipFile(next(self.root.rglob("*.zip"))) as result:
            self.assertEqual(set(result.namelist()), {"example.invalid/widget@v0.1.0/" + name
                                                     for name in included | {"LICENSE", "go.mod"}})

    def test_tagged_performance_exclusions(self):
        for group, tags in (("bench", "bench"), ("fuzz", "fuzz && race")):
            with self.subTest(group=group):
                self.write("group_test.go", f'//go:build {tags}\n\npackage main\nimport "testing"\nfunc TestMissing(t *testing.T){{}}\n')
                result = self.make(group)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("TestMissing", result.stdout)

    def test_skip(self):
        self.write("main_test.go", 'package main\nimport "testing"\nfunc TestSkip(t *testing.T){t.Skip("offline fixture")}\n')
        result = self.make("test")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn("offline fixture", result.stdout)
        self.assertIn("skipped 1", result.stdout)

    def test_filter(self):
        self.write("group_test.go", '//go:build integration\n\npackage main\nimport "testing"\nfunc TestOther(t *testing.T){}\n')
        result = self.make("test-integration")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("tagged tests outside TestIntegration", result.stdout)

    def test_alternate_source(self):
        for tag, target in (("integration", "test-integration"), ("race", "test"), ("bench", "bench"), ("fuzz", "fuzz")):
            with self.subTest(tag=tag):
                source = 'package main\nimport "testing"\nfunc TestConnectivity(t *testing.T)'
                self.write("base_test.go", "//go:build !" + tag + "\n\n" + source + "{}\n")
                self.write("alternate_test.go", "//go:build " + tag + "\n\n" + source + "{}\n")
                result = self.make(target)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("TestConnectivity", result.stdout)
                self.assertIn("base_test.go" if tag == "race" else "alternate_test.go", result.stdout)

    def test_live_isolation(self):
        for constraint, target in (("", "test"), ("", "cover"), ("", "test-live"),
                                   ("integration && live", "test-live"), ("integration && live", "test-integration"),
                                   ("integration || live", "test-integration")):
            with self.subTest(constraint=constraint, target=target):
                header = "//go:build " + constraint + "\n\n" if constraint else ""
                self.write("group_test.go", header + 'package main\nimport "testing"\nfunc TestLivePaid(t *testing.T){t.Log("paid probe executed")}\n')
                result = self.make(target)
                self.assertNotIn("paid probe executed", result.stdout)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("TestLivePaid", result.stdout)

    def test_inherited_go_flags(self):
        self.write("live_test.go", '//go:build live\n\npackage main\nimport "testing"\nfunc TestLivePaid(t *testing.T){t.Log("unexpected paid probe")}\n')
        self.write("env", "GOFLAGS=-tags=live\n")
        for env in ({"GOENV": str(self.root / "env")}, {"GOFLAGS": "-tags=live"}):
            with self.subTest(env=env):
                result = self.make("test", **env)
                self.assertNotIn("unexpected paid probe", result.stdout)
                self.assertEqual(result.returncode, 0, result.stdout)
                self.assertIn("selected 0", result.stdout)

    def test_hidden_by_saved_flags(self):
        self.write("ordinary_test.go", '//go:build !live && !integration && !e2e && !fuzz && !bench\n\npackage main\nimport "testing"\nfunc TestOrdinary(t *testing.T){t.Fatal("must be selected")}\n')
        self.write("env", "GOFLAGS=-tags=live\n")
        result = self.make("test", GOENV=str(self.root / "env"))
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("must be selected", result.stdout)

    def test_live_fixture(self):
        self.write("live_test.go", '//go:build live\n\npackage main\nimport "testing"\nfunc TestLiveFixture(t *testing.T){t.Log("offline probe")}\n')
        for target in ("test", "test-live"):
            with self.subTest(target=target):
                result = self.make(target)
                self.assertEqual(result.returncode, 0, result.stdout)
                self.assertEqual("offline probe" in result.stdout, target == "test-live")

    def test_nonrace_suite(self):
        self.write("group_test.go", '//go:build live && !race\n\npackage main\nimport "testing"\nfunc TestLiveOnly(t *testing.T){}\n')
        result = self.make("test-live")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("TestLiveOnly", result.stdout)

    def test_masked_failure(self):
        self.write("masked_test.go", """package main
import ("os"; "testing")
func TestReportedFailure(t *testing.T) { t.Fatal("failure masked by TestMain") }
func TestMain(m *testing.M) { m.Run(); os.Exit(0) }
""")
        result = self.make("test")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("TestReportedFailure", result.stdout)

    def test_hidden_performance_targets(self):
        self.write("fuzz_test.go", """//go:build !fuzz

package main
import "testing"
func FuzzHidden(f *testing.F) { f.Fuzz(func(t *testing.T, x int) {}) }
""")
        self.write("bench_test.go", """//go:build race

package main
import "testing"
func BenchmarkRaceOnly(b *testing.B) {}
""")
        for group, name in (("fuzz", "FuzzHidden"), ("bench", "BenchmarkRaceOnly")):
            with self.subTest(group=group):
                result = self.make(group)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(name, result.stdout)

    def test_silent_main(self):
        self.write("group_test.go", """//go:build integration

package main
import ("os"; "testing")
func TestIntegrationOnly(t *testing.T) {}
func TestMain(m *testing.M) { os.Exit(0) }
""")
        result = self.make("test-integration")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("TestIntegrationOnly", result.stdout)

    def test_race_filter(self):
        self.write("group_test.go", '//go:build integration && race\n\npackage main\nimport "testing"\nfunc TestOffPrefix(t *testing.T){}\n')
        result = self.make("test-integration")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("TestOffPrefix", result.stdout)

    def test_missing_performance_result(self):
        self.write("performance_test.go", r"""
package main
import ("os"; "testing"; "strings")
func BenchmarkMissing(b *testing.B) {}
func FuzzMissing(f *testing.F) { f.Fuzz(func(t *testing.T, x int) {}) }
func TestMain(m *testing.M) {
    for _, arg := range os.Args {
        if strings.HasPrefix(arg, "-test.bench=") || strings.HasPrefix(arg, "-test.fuzz=") { os.Exit(0) }
    }
    os.Exit(m.Run())
}
""")
        for group in ("bench", "fuzz"):
            with self.subTest(group=group):
                result = self.make(group)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("missing result", result.stdout)

    def test_benchmark(self):
        self.write("performance_test.go", """package main
import "testing"
func BenchmarkParent(b *testing.B) { b.Run("child", func(b *testing.B) { for b.Loop() {} }) }
""")
        result = self.make("bench")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn("BenchmarkParent/child", result.stdout)

    def test_lint(self):
        self.write(".golangci.yml", 'version: "2"\nlinters:\n  enable: [unknown-fixture-linter]\n')
        result = self.make("lint")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unknown-fixture-linter", result.stdout)

    def test_vuln(self):
        modified = "2026-01-01T00:00:00Z"
        item = {"id": "GO-2099-9999", "modified": modified}
        self.write("db/index/db.json", json.dumps({"modified": modified}))
        self.write("db/index/modules.json", json.dumps([{"path": "stdlib", "vulns": [item]}]))
        issue = dict(item, database_specific={"url": "https://example.invalid/fixture"}, schema_version="1.3.1", details="Synthetic fixture", affected=[{
            "package": {"name": "stdlib", "ecosystem": "Go"},
            "ranges": [{"type": "SEMVER", "events": [{"introduced": "0"}]}],
            "ecosystem_specific": {"imports": [{"path": "fmt", "symbols": ["Println"]}]}}])
        self.write("db/ID/GO-2099-9999.json", json.dumps(issue))
        result = self.make("vuln", VULN_DB=(self.root / "db").as_uri())
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(item["id"], result.stdout)
        self.assertIn("exit 3", result.stdout)


if __name__ == "__main__":
    unittest.main()
