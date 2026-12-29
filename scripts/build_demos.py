"""Build crawlable replay pages from selected frames of the published terminal casts."""
import re
from functools import lru_cache
from html import escape, unescape
from pathlib import Path
from textwrap import dedent
from string import Template
from xml.etree import ElementTree

SITE = Path(__file__).resolve().parents[1] / "landing"
BASE = "https://federaide.rocklab.in/"
# Segment, percent through segment, inclusive screen row range (zero based),
# and expected text. Fail on changed recordings rather than publishing unrelated rows.
DEMOS = {
    "hero": (
        "One question for four agents",
        "Nick asks the team how everyone is feeling. Watch Leila pass the question to Nora, Rita and Theo, then follow the replies back through the queue.",
        [
            (1, 100, 3, 19, "@Theo"),
            (2, 100, 8, 17, "@Leila"),
            (4, 100, 3, 21, "Curiosity across the board"),
        ],
    ),
    "coding": (
        "Building and debugging a terminal recording converter",
        "Follow a Python converter from its first failed run to a working HTML export. The team then investigates overlapping text and tests a fix against the recording.",
        [
            (1, 100, 4, 6, "@Rita"),
            (2, 100, 17, 18, "TypeError"),
            (4, 100, 13, 19, "880 events"),
            (14, 100, 12, 21, "Exported"),
            (16, 100, 3, 7, "@Nora"),
            (19, 55, 8, 21, "regression test passed"),
        ],
    ),
    "skills": (
        "Saving and reusing a terminal replay skill",
        "Theo checks browser behavior while Nora builds a static player for GitHub Pages. See the team save the procedure as a skill, revisit it and test new segment lengths.",
        [
            (4, 100, 3, 7, "@@Theo"),
            (4, 100, 13, 16, "301 requests"),
            (7, 100, 20, 21, "static_cast_pages"),
            (10, 100, 4, 20, "GitHub Pages"),
            (13, 100, 17, 21, "Playbook"),
            (14, 100, 5, 21, "regression tests passed"),
            (18, 100, 8, 19, "Commit Message"),
        ],
    ),
    "ide": (
        "Running Mandelbrot programs in the terminal IDE",
        "Watch Rita write Python, Go and C programs, fix a build error and run a Mandelbrot renderer. Compare the source, ASCII output and timings from this session.",
        [
            (1, 100, 3, 4, "python"),
            (2, 100, 11, 20, "mandelbrot.c"),
            (4, 100, 3, 7, "Makefile"),
            (5, 100, 4, 15, "def mandel"),
            (7, 100, 3, 21, "@@@"),
            (8, 100, 4, 21, "Observed"),
        ],
    ),
    "drilling": (
        "Deep research on dual gradient drilling",
        "Follow Luna’s research into dual density mud systems, from four parallel investigations to a report in Markdown and PDF. See the sources and the limits of the evidence.",
        [
            (1, 100, 3, 4, "dual gradient drilling"),
            (1, 100, 18, 22, "4 research workers"),
            (12, 100, 7, 15, "[D2]"),
            (13, 55, 11, 21, "Completed the deep research report"),
        ],
    ),
}


@lru_cache(maxsize=1)
def segment(demo, number):
    raw = (SITE / "casts" / demo / f"{number:03}.html").read_text(encoding="utf-8")
    return raw.split('class="strip"')[1:], raw.split("@keyframes r")[1:]


def excerpt(demo, number, percent, start, end, expected):
    strips, tracks = segment(demo, number)
    lines = []
    for row in range(start, end + 1):
        # Use the cast's step-end keyframes. Each offset selects one HTML line.
        track = tracks[row].split("}}", 1)[0]
        keys = re.findall(r"([\d.]+)%\{transform:translateY\(calc\(-(\d+)", track)
        index = [int(i) for offset, i in keys if float(offset) <= percent][-1]
        line = strips[row].split('class="line">')[index + 1].split("</div>", 1)[0]
        text = unescape(re.sub(r"<[^>]+>", "", line)).rstrip()
        text = re.sub(r"^┃ ?", "", text).rstrip(" ┃")
        if "────" in text and "┃" in line:
            text = re.sub(r" *[⠁-⣿]? *─{4,}.*$", "", text).strip()
        text = re.sub(r"[█░]{5,} +", "", text)
        if "◇ done in" not in text:
            lines.append(text)
    block = dedent("\n".join(lines)).strip("\n")
    if expected not in block:
        raise ValueError(f"Review {demo}/{number:03} rows {start}-{end}, expected {expected!r}")
    return '<pre>' + escape(block, quote=False) + '</pre>'


def main():
    template = Template(Path(__file__).with_name("demo.html").read_text(encoding="utf-8"))
    urls = {node.text for node in ElementTree.parse(SITE / "sitemap.xml").iterfind(".//{*}loc")}
    for demo, (title, description, selections) in DEMOS.items():
        name = f"demo-{demo}.html"
        if BASE + name not in urls:
            raise ValueError(f"Missing {name} in sitemap")
        transcript = "\n".join(excerpt(demo, *selection) for selection in selections)
        page = template.substitute(demo=demo, title=escape(title), description=escape(description),
                                   canonical=BASE + name, transcript=transcript)
        (SITE / name).write_text(page, encoding="utf-8")


if __name__ == "__main__":
    main()
