import importlib.util
import json
import os
from pathlib import Path
import stat
import tempfile
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("headroom_go_licenses", ROOT / "packaging/go_licenses.py")
MODULE = importlib.util.module_from_spec(SPEC)
assert SPEC.loader
SPEC.loader.exec_module(MODULE)


class GoLicensesTests(unittest.TestCase):
    def test_go_target_env_maps_platforms_and_architectures(self):
        env = MODULE.go_target_env(platform="macos", arch="x86_64", base_env={"PATH": "/usr/bin"})
        self.assertEqual(env["GOOS"], "darwin")
        self.assertEqual(env["GOARCH"], "amd64")
        self.assertNotIn("CGO_ENABLED", env)

        env_cgo = MODULE.go_target_env(platform="windows", arch="arm64", cgo_enabled="0", base_env={})
        self.assertEqual(env_cgo["GOOS"], "windows")
        self.assertEqual(env_cgo["GOARCH"], "arm64")
        self.assertEqual(env_cgo["CGO_ENABLED"], "0")

    def test_collect_discovers_runtime_and_linked_modules_excluding_local_and_source_files(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            goroot = root / "goroot"
            goroot.mkdir()
            (goroot / "LICENSE").write_text("Go BSD license\n", encoding="utf-8")
            (goroot / "PATENTS").write_text("Go patents\n", encoding="utf-8")

            server_mod = root / "server"
            manager_mod = root / "manager"
            server_mod.mkdir()
            manager_mod.mkdir()

            yaml_dir = root / "cache/gopkg.in/yaml.v3@v3.0.1"
            yaml_dir.mkdir(parents=True)
            (yaml_dir / "LICENSE").write_text("YAML license\n", encoding="utf-8")
            (yaml_dir / "NOTICE").write_text("YAML notice\n", encoding="utf-8")
            (yaml_dir / "LICENSE").chmod(0o444)

            sqlite_dir = root / "cache/modernc.org/sqlite@v1.39.1"
            sqlite_dir.mkdir(parents=True)
            (sqlite_dir / "LICENSE").write_text("BSD\n", encoding="utf-8")
            (sqlite_dir / "SQLITE-LICENSE").write_text("Public domain\n", encoding="utf-8")

            libc_dir = root / "cache/modernc.org/libc@v1.66.10"
            linked_subpkg = libc_dir / "honnef.co/go/netdb"
            unlinked_testdata = libc_dir / "testdata/crlibm"
            linked_subpkg.mkdir(parents=True)
            unlinked_testdata.mkdir(parents=True)
            (libc_dir / "LICENSE").write_text("libc license\n", encoding="utf-8")
            (libc_dir / "COPYRIGHT-MUSL").write_text("musl MIT\n", encoding="utf-8")
            (linked_subpkg / "LICENSE").write_text("netdb MIT\n", encoding="utf-8")
            (linked_subpkg / "license.go").write_text("package netdb\n", encoding="utf-8")
            (linked_subpkg / "copyright_test.go").write_text("package netdb\n", encoding="utf-8")
            (unlinked_testdata / "COPYING").write_text("unused testdata\n", encoding="utf-8")
            if hasattr(os, "symlink"):
                (libc_dir / "NOTICE-SYMLINK").symlink_to(libc_dir / "LICENSE")

            server_records = [
                {"Dir": str(goroot / "src/fmt")},
                {
                    "Dir": str(server_mod / "cmd/usage-server"),
                    "Module": {
                        "Path": "github.com/AaronFeledy/claude-usage-widget/server",
                        "Main": True,
                        "Dir": str(server_mod),
                    },
                },
                {
                    "Dir": str(yaml_dir),
                    "Module": {"Path": "gopkg.in/yaml.v3", "Version": "v3.0.1", "Dir": str(yaml_dir)},
                },
                {
                    "Dir": str(sqlite_dir),
                    "Module": {"Path": "modernc.org/sqlite", "Version": "v1.39.1", "Dir": str(sqlite_dir)},
                },
            ]
            manager_records = [
                {
                    "Dir": str(server_mod / "app"),
                    "Module": {
                        "Path": "github.com/AaronFeledy/claude-usage-widget/server",
                        "Version": "v0.0.0",
                        "Replace": {"Path": "../server", "Dir": str(server_mod)},
                        "Dir": str(server_mod),
                    },
                },
                {
                    "Dir": str(linked_subpkg),
                    "Module": {"Path": "modernc.org/libc", "Version": "v1.66.10", "Dir": str(libc_dir)},
                },
            ]

            def fake_run_go(arguments, cwd, env=None):
                if arguments == ["env", "GOROOT"]:
                    return str(goroot) + "\n"
                self.assertEqual(arguments[:3], ["list", "-deps", "-json=Dir,Module"])
                records = server_records if cwd == server_mod.resolve() else manager_records
                return "\n".join(json.dumps(item) for item in records) + "\n"

            output = root / "bundle/share/licenses/go"
            with mock.patch.object(MODULE, "run_go", side_effect=fake_run_go):
                summary = MODULE.collect(
                    [(server_mod, ["./cmd/usage-server"]), (manager_mod, ["./cmd/headroom", "./cmd/headroom-manager"])],
                    output,
                    platform="macos",
                    arch="arm64",
                )

            self.assertEqual([item["path"] for item in summary], [
                "gopkg.in/yaml.v3",
                "modernc.org/libc",
                "modernc.org/sqlite",
            ])
            copied = sorted(p.relative_to(output).as_posix() for p in output.rglob("*") if p.is_file())
            self.assertEqual(copied, [
                "gopkg.in/yaml.v3/LICENSE",
                "gopkg.in/yaml.v3/NOTICE",
                "modernc.org/libc/COPYRIGHT-MUSL",
                "modernc.org/libc/LICENSE",
                "modernc.org/libc/honnef.co/go/netdb/LICENSE",
                "modernc.org/sqlite/LICENSE",
                "modernc.org/sqlite/SQLITE-LICENSE",
                "runtime/LICENSE",
                "runtime/PATENTS",
            ])
            if os.name != "nt":
                mode = stat.S_IMODE((output / "gopkg.in/yaml.v3/LICENSE").stat().st_mode)
                self.assertEqual(mode, 0o644)

    def test_collect_rejects_module_without_license_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            goroot = root / "goroot"
            goroot.mkdir()
            (goroot / "LICENSE").write_text("Go license\n", encoding="utf-8")
            work = root / "server"
            work.mkdir()
            unlicensed = root / "cache/example.com/nolicense@v1.0.0"
            unlicensed.mkdir(parents=True)
            (unlicensed / "README.md").write_text("no license here\n", encoding="utf-8")

            def fake_run_go(arguments, cwd, env=None):
                if arguments == ["env", "GOROOT"]:
                    return str(goroot) + "\n"
                return json.dumps({
                    "Dir": str(unlicensed),
                    "Module": {"Path": "example.com/nolicense", "Version": "v1.0.0", "Dir": str(unlicensed)},
                })

            with mock.patch.object(MODULE, "run_go", side_effect=fake_run_go):
                with self.assertRaisesRegex(ValueError, "no license or notice files found"):
                    MODULE.collect([(work, ["./cmd/usage-server"])], root / "out")

    def test_collect_handles_multi_version_modules_and_replace_precedence(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            goroot = root / "goroot"
            goroot.mkdir()
            (goroot / "LICENSE").write_text("Go license\n", encoding="utf-8")
            mod_a = root / "mod_a"
            mod_b = root / "mod_b"
            mod_a.mkdir()
            mod_b.mkdir()
            v1 = root / "cache/example.com/lib@v1.0.0"
            v2 = root / "cache/example.com/lib@v2.0.0"
            v2_rep = root / "cache/example.com/lib@v2.1.0"
            same_a = root / "cache/example.com/same@v1.0.0"
            same_b = root / "cache/example.com/same@v1.1.0"
            for directory in (v1, v2, v2_rep, same_a, same_b):
                directory.mkdir(parents=True)
            (v1 / "LICENSE").write_text("v1 license\n", encoding="utf-8")
            (v2 / "LICENSE").write_text("stale v2 license\n", encoding="utf-8")
            (v2_rep / "LICENSE").write_text("v2.1 replaced license\n", encoding="utf-8")
            (same_a / "LICENSE").write_text("identical license\n", encoding="utf-8")
            (same_b / "LICENSE").write_text("identical license\n", encoding="utf-8")

            def fake_run_go(arguments, cwd, env=None):
                if arguments == ["env", "GOROOT"]:
                    return str(goroot) + "\n"
                if cwd == mod_a.resolve():
                    return "\n".join(json.dumps(item) for item in (
                        {"Dir": str(v1), "Module": {"Path": "example.com/lib", "Version": "v1.0.0", "Dir": str(v1)}},
                        {"Dir": str(same_a), "Module": {"Path": "example.com/same", "Version": "v1.0.0", "Dir": str(same_a)}},
                    ))
                return "\n".join(json.dumps(item) for item in (
                    {
                        "Dir": str(v2_rep),
                        "Module": {
                            "Path": "example.com/lib",
                            "Version": "v2.0.0",
                            "Dir": str(v2),
                            "Replace": {"Path": "example.com/lib", "Version": "v2.1.0", "Dir": str(v2_rep)},
                        },
                    },
                    {"Dir": str(same_b), "Module": {"Path": "example.com/same", "Version": "v1.1.0", "Dir": str(same_b)}},
                ))

            out = root / "out"
            with mock.patch.object(MODULE, "run_go", side_effect=fake_run_go):
                summary = MODULE.collect([(mod_a, ["."]), (mod_b, ["."])], out)
            self.assertEqual([item["destination"] for item in summary], [
                "example.com/lib@v1.0.0",
                "example.com/lib@v2.1.0",
                "example.com/same",
            ])
            self.assertEqual((out / "example.com/lib@v1.0.0/LICENSE").read_text(encoding="utf-8"), "v1 license\n")
            self.assertEqual((out / "example.com/lib@v2.1.0/LICENSE").read_text(encoding="utf-8"), "v2.1 replaced license\n")
            self.assertEqual((out / "example.com/same/LICENSE").read_text(encoding="utf-8"), "identical license\n")

    def test_find_runtime_licenses_checks_patents_next_to_fallback_license(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            fallback_dir = root / "distro-go"
            fallback_dir.mkdir()
            fallback_license = fallback_dir / "LICENSE"
            fallback_patents = fallback_dir / "PATENTS"
            fallback_license.write_text("Go license\n", encoding="utf-8")
            fallback_patents.write_text("Go patents\n", encoding="utf-8")

            files = MODULE.find_runtime_licenses(root / "missing-goroot", fallbacks=(fallback_license,))
            self.assertEqual(files, [("LICENSE", fallback_license), ("PATENTS", fallback_patents)])

    def test_collect_validates_missing_module_dir_before_running_go(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            with mock.patch.object(MODULE, "run_go") as run_go_mock:
                with self.assertRaisesRegex(ValueError, "working directory does not exist"):
                    MODULE.collect([(root / "missing", ["."])], root / "out")
            run_go_mock.assert_not_called()


if __name__ == "__main__":
    unittest.main()
