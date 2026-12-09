#!/usr/bin/env python3
"""Collect Go runtime and linked third-party module licenses for packaging."""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess

LOCAL_MODULE_PREFIX = "github.com/AaronFeledy/claude-usage-widget"
PLATFORM_TO_GOOS = {
    "linux": "linux",
    "windows": "windows",
    "macos": "darwin",
}
ARCH_TO_GOARCH = {
    "x86_64": "amd64",
    "arm64": "arm64",
}
LICENSE_FILE_RE = re.compile(
    r"^(?:LICENSE|NOTICE|COPYING|COPYRIGHT|PATENTS)(?:[._-].*)?$|.+[._-]LICENSE(?:[._-].*)?$",
    re.IGNORECASE,
)
NON_LICENSE_SUFFIXES = frozenset({
    ".go", ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".s", ".m", ".mm",
    ".py", ".sh", ".ps1", ".js", ".ts", ".json", ".yaml", ".yml", ".toml",
    ".xml", ".proto", ".sql", ".mod", ".sum", ".tmpl", ".gotmpl",
    ".o", ".a", ".so", ".dll", ".dylib", ".exe", ".zip", ".gz", ".tar",
})


def copy_file(source: Path, target: Path) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(source, target)
    target.chmod(0o644)


def run_go(arguments: list[str], cwd: Path, env: dict[str, str] | None = None) -> str:
    completed = subprocess.run(
        ["go", *arguments],
        cwd=cwd,
        env=env,
        check=True,
        stdout=subprocess.PIPE,
        encoding="utf-8",
    )
    return completed.stdout


def parse_json_stream(text: str) -> list[dict]:
    decoder = json.JSONDecoder()
    items = []
    index = 0
    length = len(text)
    while index < length:
        while index < length and text[index].isspace():
            index += 1
        if index >= length:
            break
        value, index = decoder.raw_decode(text, index)
        if not isinstance(value, dict):
            raise ValueError("unexpected non-object record from go list")
        items.append(value)
    return items


def go_target_env(
    platform: str | None = None,
    arch: str | None = None,
    cgo_enabled: str | None = None,
    base_env: dict[str, str] | None = None,
) -> dict[str, str]:
    env = dict(os.environ if base_env is None else base_env)
    if platform is not None:
        if platform not in PLATFORM_TO_GOOS:
            raise ValueError(f"unsupported platform: {platform}")
        env["GOOS"] = PLATFORM_TO_GOOS[platform]
    if arch is not None:
        if arch not in ARCH_TO_GOARCH:
            raise ValueError(f"unsupported architecture: {arch}")
        env["GOARCH"] = ARCH_TO_GOARCH[arch]
    if cgo_enabled is not None:
        env["CGO_ENABLED"] = cgo_enabled
    return env


def is_local_module(module_path: str) -> bool:
    return module_path == LOCAL_MODULE_PREFIX or module_path.startswith(LOCAL_MODULE_PREFIX + "/")


def is_license_filename(name: str) -> bool:
    if Path(name).suffix.lower() in NON_LICENSE_SUFFIXES:
        return False
    return bool(LICENSE_FILE_RE.fullmatch(name))


def validate_relative_path(relative: str) -> str:
    if not relative or "\x00" in relative or "\\" in relative or relative.startswith("/"):
        raise ValueError(f"unsafe license destination path: {relative!r}")
    for segment in relative.split("/"):
        if not segment or segment in (".", ".."):
            raise ValueError(f"unsafe path segment in license destination: {relative!r}")
    return relative


def find_runtime_licenses(
    goroot: Path,
    fallbacks: tuple[Path, ...] = (Path("/usr/share/licenses/go/LICENSE"),),
) -> list[tuple[str, Path]]:
    candidates = [goroot / "LICENSE", *fallbacks]
    license_file = next((path for path in candidates if path.is_file()), None)
    if license_file is None:
        raise ValueError("the installed Go runtime LICENSE file could not be found")
    files = [("LICENSE", license_file)]
    patents = license_file.parent / "PATENTS"
    if patents.is_file():
        files.append(("PATENTS", patents))
    return files


def module_license_files(module_dir: Path, package_dirs: set[Path]) -> dict[str, Path]:
    scan_dirs = {module_dir}
    for pkg_dir in package_dirs:
        if pkg_dir != module_dir and module_dir not in pkg_dir.parents:
            raise ValueError(f"linked package directory {pkg_dir} escapes module root {module_dir}")
        current = pkg_dir
        while True:
            scan_dirs.add(current)
            if current == module_dir:
                break
            current = current.parent
    found: dict[str, Path] = {}
    for directory in sorted(scan_dirs):
        for entry in sorted(directory.iterdir(), key=lambda path: path.name):
            if entry.is_symlink() or not entry.is_file():
                continue
            if not is_license_filename(entry.name):
                continue
            relative = entry.relative_to(module_dir).as_posix()
            found[relative] = entry
    return found


def discover_modules(
    targets: list[tuple[Path, list[str]]],
    env: dict[str, str] | None = None,
) -> list[dict]:
    if not targets:
        raise ValueError("at least one Go module target is required")
    discovered: dict[tuple[str, str, Path], set[Path]] = {}
    for module_dir, packages in targets:
        resolved_cwd = module_dir.resolve()
        if not resolved_cwd.is_dir():
            raise ValueError(f"Go module working directory does not exist: {module_dir}")
        if not packages:
            raise ValueError(f"at least one Go package pattern is required for {module_dir}")
        output = run_go(["list", "-deps", "-json=Dir,Module", *packages], cwd=resolved_cwd, env=env)
        for package in parse_json_stream(output):
            module = package.get("Module")
            if not isinstance(module, dict) or module.get("Main"):
                continue
            module_path = str(module.get("Path") or "")
            if not module_path or is_local_module(module_path):
                continue
            replace = module.get("Replace")
            replace_version = str(replace.get("Version") or "") if isinstance(replace, dict) else ""
            replace_dir = str(replace.get("Dir") or "") if isinstance(replace, dict) else ""
            version = replace_version or str(module.get("Version") or "")
            directory_text = replace_dir or str(module.get("Dir") or "")
            if not directory_text:
                raise ValueError(f"Go module directory is missing for {module_path}@{version}")
            resolved_dir = Path(directory_text).resolve()
            if not resolved_dir.is_dir():
                raise ValueError(f"Go module directory does not exist for {module_path}@{version}: {resolved_dir}")
            key = (module_path, version, resolved_dir)
            pkg_dirs = discovered.setdefault(key, set())
            pkg_dir_text = package.get("Dir")
            if pkg_dir_text:
                resolved_pkg = Path(str(pkg_dir_text)).resolve()
                if resolved_pkg.is_dir():
                    pkg_dirs.add(resolved_pkg)

    by_path: dict[str, list[dict]] = {}
    for (module_path, version, resolved_dir), pkg_dirs in sorted(discovered.items()):
        files = module_license_files(resolved_dir, pkg_dirs)
        if not files:
            raise ValueError(f"no license or notice files found for Go module {module_path}@{version} in {resolved_dir}")
        by_path.setdefault(module_path, []).append({
            "path": module_path,
            "version": version,
            "files": files,
        })

    resolved_modules = []
    for module_path, variants in sorted(by_path.items()):
        if len(variants) == 1:
            variant = variants[0]
            resolved_modules.append({
                "path": module_path,
                "destination": module_path,
                "files": variant["files"],
            })
            continue
        snapshots = [
            {rel: src.read_bytes() for rel, src in sorted(variant["files"].items())}
            for variant in variants
        ]
        if all(snapshot == snapshots[0] for snapshot in snapshots[1:]):
            variant = variants[0]
            resolved_modules.append({
                "path": module_path,
                "destination": module_path,
                "files": variant["files"],
            })
            continue
        for variant in variants:
            if not variant["version"]:
                raise ValueError(f"conflicting unversioned Go module entries for {module_path}")
            resolved_modules.append({
                "path": module_path,
                "destination": f"{module_path}@{variant['version']}",
                "files": variant["files"],
            })
    return resolved_modules


def collect(
    targets: list[tuple[Path, list[str]]],
    output_dir: Path,
    platform: str | None = None,
    arch: str | None = None,
    cgo_enabled: str | None = None,
) -> list[dict]:
    env = go_target_env(platform=platform, arch=arch, cgo_enabled=cgo_enabled)
    modules = discover_modules(targets, env=env)
    goroot = Path(run_go(["env", "GOROOT"], cwd=targets[0][0].resolve(), env=env).strip())
    runtime_files = find_runtime_licenses(goroot)

    planned: list[tuple[str, Path]] = []
    seen_folded: dict[str, str] = {}

    def register(relative: str, source: Path) -> None:
        canonical = validate_relative_path(relative)
        folded = canonical.lower()
        if folded in seen_folded:
            raise ValueError(f"colliding license destination path: {canonical} vs {seen_folded[folded]}")
        seen_folded[folded] = canonical
        planned.append((canonical, source))

    for name, source in runtime_files:
        register(f"runtime/{name}", source)

    summary = []
    for module in modules:
        destination = module["destination"]
        if destination.lower() == "runtime" or destination.lower().startswith("runtime/"):
            raise ValueError(f"Go module path collides with reserved runtime directory: {destination}")
        for rel, source in sorted(module["files"].items()):
            register(f"{destination}/{rel}", source)
        summary.append({
            "path": module["path"],
            "destination": destination,
        })

    output_dir.mkdir(parents=True, exist_ok=True)
    for relative, source in planned:
        copy_file(source, output_dir / relative)
    return summary


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True, help="Destination directory (e.g. bundle/share/licenses/go).")
    parser.add_argument("--platform", choices=tuple(PLATFORM_TO_GOOS), help="Target package platform for GOOS.")
    parser.add_argument("--arch", choices=tuple(ARCH_TO_GOARCH), help="Target package architecture for GOARCH.")
    parser.add_argument("--cgo-enabled", choices=("0", "1"), help="Explicit CGO_ENABLED value for go list.")
    parser.add_argument(
        "--module",
        action="append",
        nargs="+",
        required=True,
        metavar=("DIR", "PKG"),
        help="Go module directory followed by one or more package patterns to inspect.",
    )
    args = parser.parse_args(argv)
    targets: list[tuple[Path, list[str]]] = []
    for spec in args.module:
        if len(spec) < 2:
            parser.error("--module requires a module directory and at least one package pattern")
        targets.append((Path(spec[0]), spec[1:]))
    collect(
        targets,
        args.output,
        platform=args.platform,
        arch=args.arch,
        cgo_enabled=args.cgo_enabled,
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
