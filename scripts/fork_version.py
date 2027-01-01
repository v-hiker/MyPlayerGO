#!/usr/bin/env python3
"""Version calculation and VERSION file helpers for the MyPlayerGO fork.

Fork versioning scheme:
    MAJOR.MINOR.(UPSTREAM_PATCH * 100 + N)   (N >= 1)

Examples:
    upstream 0.2.5, fork 0.2.5    -> 0.2.501
    upstream 0.2.5, fork 0.2.501  -> 0.2.502
    upstream 0.2.6, fork 0.2.502  -> 0.2.601
    upstream 0.3.0, fork 0.2.601  -> 0.3.1
    upstream 0.3.1, fork 0.3.1    -> 0.3.101

Because fork releases always carry strictly higher patch numbers than the
corresponding upstream release (and never exceed the Windows u16 PE limit of
65535), the in-app SemVer updater always treats them as newer stable releases
without colliding with upstream tags.
"""

from __future__ import annotations

import argparse
from pathlib import Path
import subprocess
import sys

VERSION_FILE = Path("VERSION")
MAX_PATCH = 65535


def parse_semver(raw: str) -> tuple[int, int, int]:
    cleaned = raw.strip().lstrip("vV").split("+", 1)[0].split("-", 1)[0]
    parts = cleaned.split(".")
    if len(parts) < 2:
        raise ValueError(f"Invalid semantic version: {raw!r}")
    major = int(parts[0])
    minor = int(parts[1])
    patch = int(parts[2]) if len(parts) >= 3 else 0
    if major < 0 or minor < 0 or patch < 0:
        raise ValueError(f"Negative component in version: {raw!r}")
    return (major, minor, patch)


def compute_next_version(
    upstream_ver: str,
    current_ver: str,
    existing_tags: set[str],
) -> str:
    u_maj, u_min, u_pat = parse_semver(upstream_ver)
    c_maj, c_min, c_pat = parse_semver(current_ver)
    base = (u_maj, u_min, u_pat * 100 + 1)

    if (c_maj, c_min, c_pat) >= base:
        maj, minor, pat = c_maj, c_min, c_pat + 1
    else:
        maj, minor, pat = base

    normalized_tags = {t.strip() for t in existing_tags if t.strip()}
    while f"v{maj}.{minor}.{pat}" in normalized_tags or f"{maj}.{minor}.{pat}" in normalized_tags:
        pat += 1

    if pat > MAX_PATCH:
        raise ValueError(
            f"Computed patch version {pat} exceeds Windows PE u16 limit ({MAX_PATCH})"
        )
    return f"{maj}.{minor}.{pat}"


def read_version(git_ref: str | None = None) -> str:
    if git_ref:
        raw = subprocess.check_output(
            ["git", "show", f"{git_ref}:{VERSION_FILE.as_posix()}"],
            text=True,
            encoding="utf-8",
        )
    else:
        raw = VERSION_FILE.read_text(encoding="utf-8")
    ver = raw.strip()
    parse_semver(ver)
    return ver


def list_git_tags() -> set[str]:
    out = subprocess.check_output(["git", "tag", "-l"], text=True, encoding="utf-8")
    return {line.strip() for line in out.splitlines() if line.strip()}


def apply_version(new_version: str) -> None:
    cleaned = new_version.strip().lstrip("vV")
    parse_semver(cleaned)
    VERSION_FILE.write_text(cleaned, encoding="utf-8", newline="")


def resolve_version_conflict(new_version: str) -> None:
    apply_version(new_version)
    subprocess.check_call(["git", "add", VERSION_FILE.as_posix()])


def run_self_test() -> None:
    assert parse_semver("v0.2.5") == (0, 2, 5)
    assert parse_semver("0.2.501-beta.1+build.5") == (0, 2, 501)

    assert compute_next_version("0.2.5", "0.2.5", set()) == "0.2.501"
    assert compute_next_version("0.2.5", "0.2.501", {"v0.2.501"}) == "0.2.502"
    assert compute_next_version("0.2.6", "0.2.502", {"v0.2.501", "v0.2.502"}) == "0.2.601"
    assert compute_next_version("0.3.0", "0.2.601", {"v0.2.601"}) == "0.3.1"
    assert compute_next_version("0.3.0", "0.3.1", {"v0.3.1"}) == "0.3.2"
    assert compute_next_version("0.3.1", "0.3.2", {"v0.3.2"}) == "0.3.101"
    assert compute_next_version("0.2.5", "0.2.5", {"v0.2.501", "v0.2.502"}) == "0.2.503"

    print("fork_version.py self-test: OK")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="MyPlayerGO fork versioning helper")
    parser.add_argument("--self-test", action="store_true", help="Run built-in unit tests")
    sub = parser.add_subparsers(dest="cmd")

    p_read = sub.add_parser("read-version", help="Read version from VERSION file")
    p_read.add_argument("--ref", dest="git_ref", default=None, help="Optional git ref")

    p_next = sub.add_parser("next-version", help="Compute the next non-colliding fork version")
    p_next.add_argument("--upstream", required=True, help="Upstream VERSION")
    p_next.add_argument("--current", required=True, help="Current fork VERSION")
    p_next.add_argument("--tags-cmd", action="store_true", help="Read existing tags via git tag -l")
    p_next.add_argument("--existing-tags", default="", help="Comma-separated existing tags")

    p_apply = sub.add_parser("apply-version", help="Write VERSION in place")
    p_apply.add_argument("--version", required=True, help="New version string (without leading v)")

    p_res = sub.add_parser(
        "resolve-version-conflict",
        help="Resolve VERSION merge conflict using the computed fork version",
    )
    p_res.add_argument("--version", required=True, help="New fork version string")
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)

    if args.self_test:
        run_self_test()
        return 0

    if args.cmd == "read-version":
        print(read_version(args.git_ref))
        return 0

    if args.cmd == "next-version":
        tags: set[str] = set()
        if args.tags_cmd:
            tags |= list_git_tags()
        if args.existing_tags:
            tags |= {t.strip() for t in args.existing_tags.split(",") if t.strip()}
        print(compute_next_version(args.upstream, args.current, tags))
        return 0

    if args.cmd == "apply-version":
        apply_version(args.version)
        return 0

    if args.cmd == "resolve-version-conflict":
        resolve_version_conflict(args.version)
        return 0

    parser.print_help()
    return 2


if __name__ == "__main__":
    sys.exit(main())
