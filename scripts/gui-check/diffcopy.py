#!/usr/bin/env python3
"""Checks that the files copied from the approved mockups are what the mockups hold, apart from the removals listed here.

    python scripts/gui-check/diffcopy.py --mockups PATH_TO_MOCKUPS

The mockups are not in this repository. PATH_TO_MOCKUPS is the folder that holds tokens.css, components.css, theme.js,
fonts/ and kit.js (only its first 9,000 characters are read: the icon sprite). The exit code is not zero when a copy
differs in any way that is not listed in REMOVALS, or when a file is missing.
"""
import argparse
import difflib
import hashlib
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
WEB = ROOT / "web" / "assets"

# File to copy, its source in the mockups, and the lines that are allowed to be missing from the copy (nothing else
# may differ). The copy is not changed in any other way.
TEXT_COPIES = [
    ("css/tokens.css", "tokens.css", ['@import url("fonts/fonts.css");']),
    (
        "css/components.css",
        "components.css",
        [
            "  /* On a phone the tab bar carries the main navigation; a top bar nav (B's Settings link) stays a short line. */",
            ".ui-field-slot { font-size: var(--fs-dense); line-height: var(--lh-dense); }",
            ".ui-field-slot:empty { display: none; }",
            ".ui-rows .ui-set-row .ui-field-slot:empty { display: none; }",
        ],
    ),
    ("js/theme.js", "theme.js", []),
    ("fonts/fonts.css", "fonts/fonts.css", []),
    ("fonts/OFL-Atkinson-Hyperlegible-Next.txt", "fonts/OFL-Atkinson-Hyperlegible-Next.txt", []),
    ("fonts/OFL-Atkinson-Hyperlegible-Mono.txt", "fonts/OFL-Atkinson-Hyperlegible-Mono.txt", []),
]
BINARY_COPIES = [
    "fonts/atkinson-hyperlegible-next-latin.woff2",
    "fonts/atkinson-hyperlegible-next-latin-ext.woff2",
    "fonts/atkinson-hyperlegible-mono-latin.woff2",
    "fonts/atkinson-hyperlegible-mono-latin-ext.woff2",
]


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def compare_text(copy, source, removals):
    a = source.read_text(encoding="utf-8").replace("\r\n", "\n").split("\n")
    b = copy.read_text(encoding="utf-8").replace("\r\n", "\n").split("\n")
    problems, removed = [], []
    for tag, i1, i2, j1, j2 in difflib.SequenceMatcher(None, a, b, autojunk=False).get_opcodes():
        if tag == "equal":
            continue
        if tag == "delete" and all(line in removals for line in a[i1:i2]):
            removed.extend(a[i1:i2])
            continue
        problems.append(f"{tag} mockup lines {i1 + 1}-{i2}: {a[i1:i2]!r} -> copy {b[j1:j2]!r}")
    for line in sorted(set(removals)):
        if removed.count(line) != removals.count(line):
            problems.append(f"the listed removal was not made, or was made twice: {line!r} ({removed.count(line)} of {removals.count(line)} made)")
    return problems, len(removed)


def sprite(kit):
    """The icon sprite as icons.svg writes it, from the first 9,000 characters of kit.js and nothing after."""
    with open(kit, encoding="utf-8") as f:
        head = f.read(9000)
    matches = list(re.finditer(r"S\(\"([a-z-]+)\", ('.*?')\),\n", head))
    symbols = [(m.group(1), m.group(2)) for m in matches]
    # A symbol that starts after the last one read (or is cut by the 9,000-character limit) would be missing from icons.svg.
    rest = head[matches[-1].end():] if matches else head
    if not matches or 'S("' in rest:
        sys.exit("kit.js: the icon sprite is not complete within the first 9,000 characters (symbols read: %d)" % len(matches))
    body = [f'  <symbol id="i-{name}" viewBox="0 0 16 16">{text[1:-1]}</symbol>' for name, text in symbols]
    return "\n".join(['<svg xmlns="http://www.w3.org/2000/svg" aria-hidden="true">', *body, "</svg>"]) + "\n", len(symbols)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--mockups", required=True, help="the folder of the approved mockups")
    args = parser.parse_args()
    mock = Path(args.mockups)
    failed = False
    for rel, src, removals in TEXT_COPIES:
        copy, source = WEB / rel, mock / src
        if not copy.exists() or not source.exists():
            print(f"MISSING  {rel}")
            failed = True
            continue
        problems, removed = compare_text(copy, source, removals)
        if problems:
            failed = True
            print(f"DIFFERS  {rel}")
            for p in problems:
                print("         " + p)
        else:
            print(f"equal    {rel}" + (f" ({removed} listed line(s) removed)" if removed else "") + f"  sha256 {sha(copy)[:16]}")
    for rel in BINARY_COPIES:
        copy, source = WEB / rel, mock / rel
        if not copy.exists() or not source.exists():
            print(f"MISSING  {rel}")
            failed = True
        elif sha(copy) != sha(source):
            print(f"DIFFERS  {rel}  copy {sha(copy)[:16]} mockup {sha(source)[:16]}")
            failed = True
        else:
            print(f"equal    {rel}  sha256 {sha(copy)[:16]}")
    icons = WEB / "icons.svg"
    want, count = sprite(mock / "kit.js")
    if not icons.exists() or icons.read_text(encoding="utf-8").replace("\r\n", "\n") != want:
        print("DIFFERS  icons.svg is not the sprite of the mockups")
        failed = True
    else:
        print(f"equal    icons.svg ({count} symbols)  sha256 {sha(icons)[:16]}")
    print("copies differ from the mockups" if failed else "all copies equal the mockups, apart from the listed removals")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
