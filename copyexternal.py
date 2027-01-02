#!/usr/bin/env python3
"""Bundle cmd/ and internal/ text files to the clipboard for AI Studio.

Copies every .go and other text file recursively (including JSON themes and
ide_file_icons.go), skips binary files, and trims ui_text*.csv to only the
'id' and 'en' columns.
"""

import csv
import io
import os
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
DEFAULT_DIRS = ("cmd", "internal")
SKIP_DIRS = {".git", "third_party", "node_modules", "__pycache__", "build"}
BINARY_EXTS = {
    ".ttf", ".otf", ".woff", ".woff2", ".t1", ".pfb", ".zip", ".gz", ".tar",
    ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf",
    ".mp4", ".webm", ".mp3", ".wav", ".ogg", ".flac",
    ".exe", ".so", ".dll", ".dylib", ".a", ".o", ".bin",
}
KEEP_CSV_COLS = ("id", "en")


def strip_ui_csv(text: str) -> tuple[str, int, list[str]]:
    bom = "\ufeff" if text.startswith("\ufeff") else ""
    trailing_nl = "\n" if text.endswith("\n") else ""
    rows = list(csv.reader(io.StringIO(text.lstrip("\ufeff"))))
    if not rows:
        return text, 0, []

    header = rows[0]
    lower = [h.strip().lower() for h in header]
    if not all(col in lower for col in KEEP_CSV_COLS):
        return text, 0, []

    keep_idx = [lower.index(col) for col in KEEP_CSV_COLS]
    dropped = [h for i, h in enumerate(header) if i not in keep_idx]
    if not dropped:
        return text, len(rows) - 1, []

    buf = io.StringIO()
    writer = csv.writer(buf, quoting=csv.QUOTE_MINIMAL, lineterminator="\n")
    for row in rows:
        writer.writerow([row[i] if i < len(row) else "" for i in keep_idx])
    return bom + buf.getvalue().rstrip("\n") + trailing_nl, len(rows) - 1, dropped


def is_ui_text_csv(path: Path) -> bool:
    name = path.name.lower()
    return name.startswith("ui_text") and name.endswith(".csv")


def read_text_file(path: Path) -> str | None:
    if path.suffix.lower() in BINARY_EXTS:
        return None
    raw = path.read_bytes()
    if b"\x00" in raw:
        return None
    try:
        return raw.decode("utf-8")
    except UnicodeDecodeError:
        return None


def collect_files(targets: list[str]) -> list[Path]:
    files: list[Path] = []
    for target in targets:
        p = (ROOT / target).resolve()
        if not p.exists():
            sys.exit(f"error: path not found: {target}")
        if p.is_file():
            files.append(p)
            continue
        for dp, dns, fns in os.walk(p):
            dns[:] = sorted(d for d in dns if d not in SKIP_DIRS)
            for fn in sorted(fns):
                files.append(Path(dp) / fn)
    return files


def write_clipboard(text: str) -> None:
    if shutil.which("pbcopy"):
        cmd = ["pbcopy"]
    elif shutil.which("wl-copy"):
        cmd = ["wl-copy"]
    elif shutil.which("xclip"):
        cmd = ["xclip", "-selection", "clipboard", "-i"]
    elif shutil.which("xsel"):
        cmd = ["xsel", "--clipboard", "--input"]
    else:
        sys.exit(
            "error: no clipboard tool found "
            "(macOS: pbcopy; Linux: wl-copy, xclip, or xsel)"
        )

    subprocess.run(cmd, input=text.encode("utf-8"), check=True)


def main() -> None:
    args = sys.argv[1:]
    to_stdout = "--stdout" in args
    targets = [a for a in args if a != "--stdout"] or list(DEFAULT_DIRS)

    chunks: list[str] = []
    skipped_bins: list[str] = []
    csv_notes: list[str] = []

    for path in collect_files(targets):
        rel = path.relative_to(ROOT).as_posix()
        text = read_text_file(path)
        if text is None:
            skipped_bins.append(rel)
            continue
        if is_ui_text_csv(path):
            trimmed, rows, dropped = strip_ui_csv(text)
            if dropped:
                saved = len(text.encode("utf-8")) - len(trimmed.encode("utf-8"))
                csv_notes.append(f"{rel}: dropped {','.join(dropped)} ({rows} rows, -{saved:,} B)")
                text = trimmed
        chunks.append(f"--- {rel} ---\n{text}")

    bundle = "\n\n".join(chunks)
    if to_stdout:
        sys.stdout.write(bundle)
    else:
        write_clipboard(bundle)

    print(
        f"copied {len(chunks)} files ({len(bundle.encode('utf-8')):,} bytes), "
        f"skipped {len(skipped_bins)} binary files",
        file=sys.stderr,
    )
    for note in csv_notes:
        print(f"  {note}", file=sys.stderr)


if __name__ == "__main__":
    main()
