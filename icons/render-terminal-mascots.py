#!/usr/bin/env python3
"""Render the terminal mascots (`*.mascot.toml`) in this directory.

Interactive on a TTY: ↑/↓ cycle the mascot, ←/→ cycle its version, animated
versions play, a cycles a version's animations, TAB toggles a light page, e edits a pixel version, q quits. `--gallery` prints every
selected version side by side (first frame) and exits.

Mascot file format — one standalone TOML file per character, `<name>.mascot.toml`:

    name = "cappy"                  # must match the filename
    source = "..."                  # provenance, free text
    [palette]                       # single-character keys; "." is always transparent
    m = "#E45C10"

    [[version]]                     # the versions axis, in display order
    name = "pixel"
    kind = "pixels"                 # pixels | glyphs
    render = "block"                # pixels only: block | half | sextant | octant
    fps = 4                         # optional; animates when there are 2+ frames
    frames = [ ["..mm..", ...], ... ]   # a list of frames, each a list of rows
    # frames = "pixel"              # or reuse another version's frames (fps, sequence) by name
    sequence = [0, 0, 0, 1]         # optional playback order (frame indices), for holds and blinks

    [[version]]
    name = "dots"
    kind = "glyphs"                 # rows are literal characters
    default = "#EDFCDE"             # glyph colour, a palette key or #RRGGBB
    bold = false
    fg = { "✦" = "#8EDE3D", "⣠⣀" = "s" }   # characters -> colour, first match wins
    frame_fg = [ { "✦" = "#3E4742" }, ... ]  # optional per-frame fg, checked before fg

    [version.animation.enter]       # optional extra animations; fps/sequence above are "idle"
    fps = 12
    sequence = [1, 1, 0, 3]         # frame indices, as above
    dx = [-40, -20, -8, 0]          # optional per-step column offset from the rest position
    then = "idle"                   # optional: play once, then continue with that animation

Any top-level key except name/source (e.g. palette) may be overridden per version; a
version's palette is merged over the file's. Mascot colours are free; the page behind
them is always the Soilytix TUI page (dark, or light with TAB). Pixel renders: `block` draws each pixel
as two cells, `half` packs 1x2 pixels per cell (▀▄), `sextant` 2x3 and `octant` 2x4
(Symbols for Legacy Computing, needs a font such as Cascadia Mono or Iosevka).
Packed cells carry two colours: the two most common in the cell become foreground and
background (transparent counts as one), other pixels snap to the nearer of the two.
"""

from __future__ import annotations

import argparse
import os
import select
import shutil
import sys
import termios
import time
import tomllib
import tty
import unicodedata
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parent
# page and ink-muted per theme, as the seeded brand/term/2026-09-25 TUI.py draws them
PAGES = {False: ("#171916", "#CCCFCA"), True: ("#F3F7F2", "#6F716C")}


def _bits(digits: str) -> int:
    return sum(1 << (int(d) - 1) for d in digits)


def _glyph_tables() -> dict[str, dict[int, str]]:
    octant, sextant = {0: " ", 255: "█"}, {0: " ", 21: "▌", 42: "▐", 63: "█"}
    for cp in list(range(0x1CD00, 0x1CDE6)) + list(range(0x1FB00, 0x1FB3C)):
        name = unicodedata.name(chr(cp), "")
        for prefix, table in (("BLOCK OCTANT-", octant), ("BLOCK SEXTANT-", sextant)):
            if name.startswith(prefix):
                table[_bits(name[len(prefix):])] = chr(cp)
    # Octant patterns Unicode encodes as older block elements instead.
    for digits, ch in {"1": "𜺨", "2": "𜺫", "12": "🮂", "13": "▘", "24": "▝", "1234": "▀", "35": "🯦", "46": "🯧",
                       "123456": "🮅", "7": "𜺣", "57": "▖", "1357": "▌", "2457": "▞", "123457": "▛", "8": "𜺠",
                       "68": "▗", "1368": "▚", "2468": "▐", "123468": "▜", "78": "▂", "5678": "▄",
                       "135678": "▙", "245678": "▟", "345678": "▆"}.items():
        octant[_bits(digits)] = ch
    return {"half": {0: " ", 1: "▀", 2: "▄", 3: "█"}, "sextant": sextant, "octant": octant}


TABLES = _glyph_tables()
CELL = {"half": (1, 2), "sextant": (2, 3), "octant": (2, 4)}  # (width, height) in pixels


def load(path: Path) -> dict:
    data = tomllib.loads(path.read_text())
    if data.get("name") != path.name.removesuffix(".mascot.toml"):
        raise ValueError(f"{path.name}: name must match the filename")
    raw, versions = {v["name"]: v for v in data["version"]}, []
    for r in data["version"]:
        v = {k: val for k, val in data.items() if k not in ("name", "source", "version")} | r
        v["palette"] = data.get("palette", {}) | r.get("palette", {})
        if isinstance(r["frames"], str):
            ref = raw[r["frames"]]
            v = {k: ref[k] for k in ("fps", "sequence", "frame_fg", "animation") if k in ref} | v | {"frames": ref["frames"]}
        v["frame_fg"] = v.get("frame_fg") or [{}] * len(v["frames"])
        idle = {"fps": v.get("fps"), "sequence": v.get("sequence") or list(range(len(v["frames"])))}
        v["animations"] = {}
        for name, a in ({"idle": idle} | v.get("animation", {})).items():
            dx = a.get("dx", [])
            v["animations"][name] = {"fps": a.get("fps"), "then": a.get("then"),
                                     "steps": [(i, dx[s] if s < len(dx) else 0) for s, i in enumerate(a["sequence"])]}
        if v["kind"] == "pixels":
            for frame in v["frames"]:
                if len({len(r) for r in frame}) != 1 or set("".join(frame)) - set(v["palette"]) - {"."}:
                    raise ValueError(f"{path.name}:{v['name']}: pixel rows must be equal width and use palette keys")
        versions.append(v)
    return {"name": data["name"], "path": path, "versions": versions}


def hexrgb(value: str) -> tuple[int, ...]:
    return tuple(int(value[i : i + 2], 16) for i in (1, 3, 5))


def sgr(fg: str | None, bg: str | None, bold: bool = False) -> str:
    codes = ["0"] + (["1"] if bold else [])
    codes.append("38;2;%d;%d;%d" % hexrgb(fg) if fg else "39")
    codes.append("48;2;%d;%d;%d" % hexrgb(bg) if bg else "49")
    return f"\033[{';'.join(codes)}m"


def colour(v: dict, ref: str) -> str:
    return v["palette"].get(ref, ref)


def render_frame(v: dict, index: int, page: str | None, use_colour: bool = True) -> list[str]:
    """Return frame `index` as terminal lines (with SGR codes when use_colour)."""
    frame = v["frames"][index]
    reset = sgr(None, page) if use_colour else ""
    if v["kind"] == "glyphs":
        lines = []
        for row in frame:
            out = ""
            for ch in row:
                fg = list(v["frame_fg"][index].items()) + list(v.get("fg", {}).items())
                col = next((c for chars, c in fg if ch in chars), v["default"])
                out += ch if ch == " " or not use_colour else sgr(colour(v, col), page, v.get("bold", False)) + ch
            lines.append(out + reset)
        return lines
    pal = v["palette"]
    if v["render"] == "block":
        shade = dict(zip(pal, "█▓░▒"))
        return ["".join(("  " if k == "." else shade.get(k, "█") * 2) if not use_colour
                        else sgr(None, page if k == "." else pal[k]) + "  " for k in row) + reset for row in frame]
    cw, ch = CELL[v["render"]]
    table, lines = TABLES[v["render"]], []
    for y in range(0, len(frame), ch):
        out = ""
        for x in range(0, len(frame[0]), cw):
            px = [frame[y + dy][x + dx] if y + dy < len(frame) and x + dx < len(frame[0]) else "."
                  for dy in range(ch) for dx in range(cw)]
            top = [k for k, _ in Counter(px).most_common(2)]
            fg = next((k for k in top if k != "."), ".")
            bg = next((k for k in top if k != fg), ".")
            def near(k):  # snap a third colour to the nearer of fg/bg (never to transparent)
                if k in (fg, bg) or "." in (fg, bg):
                    return k if k in (fg, bg) else fg
                d = lambda a: sum((p - q) ** 2 for p, q in zip(hexrgb(pal[k]), hexrgb(pal[a])))
                return fg if d(fg) <= d(bg) else bg
            glyph = table[sum(1 << i for i, k in enumerate(px) if k != "." and near(k) == fg)]
            if not use_colour:
                out += glyph
            else:
                out += sgr(pal.get(fg), pal.get(bg, page) if bg != "." else page) + glyph
        lines.append(out + reset)
    return lines


def visible_width(line: str) -> int:
    width, i = 0, 0
    while i < len(line):
        if line[i] == "\033":
            i = line.index("m", i) + 1
            continue
        width, i = width + 1, i + 1
    return width


def crop(line: str, n: int) -> str:
    """Drop the first n visible cells of an SGR-coded line, keeping its escape codes."""
    out, i = "", 0
    while i < len(line):
        if line[i] == "\033":
            j = line.index("m", i) + 1
            out, i = out + line[i:j], j
        else:
            out, i, n = out + (line[i] if n <= 0 else ""), i + 1, n - 1
    return out


def gallery(mascots: list[dict], names: list[str], use_colour: bool) -> str:
    blocks = []
    for m in mascots:
        for v in m["versions"]:
            label = f"{m['name']}/{v['name']}"
            if names and m["name"] not in names and label not in names:
                continue
            blocks.append([label] + render_frame(v, v["animations"]["idle"]["steps"][0][0], None, use_colour))
    width, gap, bands, band, used = shutil.get_terminal_size().columns, 4, [], [], 0
    for lines in blocks:
        w = max(map(visible_width, lines))
        if band and used + gap + w > width:
            bands.append(band)
            band, used = [], 0
        used += (gap if band else 0) + w
        band.append((lines, w))
    bands += [band] if band else []
    out = []
    for band in bands:
        for i in range(max(len(lines) for lines, _ in band)):
            cells = [(lines[i] if i < len(lines) else "") for lines, _ in band]
            out.append((" " * gap).join(c + " " * (w - visible_width(c)) for c, (_, w) in zip(cells, band)).rstrip())
        out.append("")
    return "\n".join(out)


def save_frames(path: Path, version: str, frames: list[list[str]]) -> None:
    """Rewrite one version's `frames = [...]` block in place, leaving the rest of the file untouched."""
    lines = path.read_text().splitlines()
    starts = [i for i, line in enumerate(lines) if line == "[[version]]"] + [len(lines)]
    for a, b in zip(starts, starts[1:]):
        if f'name = "{version}"' in lines[a:b]:
            first = next(i for i in range(a, b) if lines[i] == "frames = [")
            last = next(i for i in range(first, b) if lines[i] == "]")
            block = ["frames = ["] + [x for f in frames for x in ["  ["] + [f'    "{r}",' for r in f] + ["  ],"]] + ["]"]
            path.write_text("\n".join(lines[:first] + block + lines[last + 1:]) + "\n")
            return
    raise ValueError(f"{path.name}: no [[version]] named {version}")


def edit(fd: int, m: dict, v: dict, light: bool) -> None:
    """Paint pixels of a version's frames (or the version its frames come from), with the live render beside."""
    raw = {r["name"]: r for r in tomllib.loads(m["path"].read_text())["version"]}
    owner = raw[v["name"]]["frames"] if isinstance(raw[v["name"]]["frames"], str) else v["name"]
    frames = [[list(r) for r in f] for f in raw[owner]["frames"]]
    keys = ["."] + list(v["palette"])
    x = y = fi = 0
    dirty, note, armed = False, "", False
    while True:
        page, muted = PAGES[light]
        frame = frames[fi]
        grid = []
        for yy, row in enumerate(frame):
            out = ""
            for xx, k in enumerate(row):
                colour_ = page if k == "." else v["palette"][k]
                mark = "[]" if (xx, yy) == (x, y) else "  "
                ink = "#000000" if sum(hexrgb(colour_)) > 382 else "#FFFFFF"
                out += sgr(ink, colour_) + mark
            grid.append(out + sgr(None, page))
        preview = render_frame(v | {"frames": [["".join(r) for r in frame]], "frame_fg": [{}]}, 0, page)
        legend = "  ".join(f"{sgr(muted, page)}{i} {k} " + sgr(None, page if k == "." else v["palette"][k]) + "  " + sgr(None, page)
                           for i, k in enumerate(keys[:10]))
        title = (f"edit {m['name']}/{v['name']}" + (f" (frames of {owner})" if owner != v["name"] else "")
                 + f" · frame {fi + 1}/{len(frames)} · {x},{y} = {frame[y][x]}{' · unsaved' if dirty else ''}{' · ' + note if note else ''}")
        help_ = "←↑↓→ move  0-9 paint  [ ] frame  w write  q back"
        out = [sgr(None, page), "\033[2J", f"\033[2;3H{sgr(muted, page)}{title}"]
        out += [f"\033[{4 + i};3H{line}" for i, line in enumerate(grid)]
        gx = 3 + 2 * len(frame[0]) + 4
        out += [f"\033[{4 + i};{gx}H{line}" for i, line in enumerate(preview)]
        out += [f"\033[{5 + len(frame)};3H{legend}", f"\033[{6 + len(frame)};3H{sgr(muted, page)}{help_}"]
        sys.stdout.write("".join(out))
        sys.stdout.flush()
        key, note = os.read(fd, 8).decode(errors="ignore"), ""
        moves = {"\033[A": (0, -1), "\033[B": (0, 1), "\033[C": (1, 0), "\033[D": (-1, 0)}
        if key in moves:
            x, y = (x + moves[key][0]) % len(frame[0]), (y + moves[key][1]) % len(frame)
        elif key.isdigit() and int(key) < len(keys):
            frame[y][x], dirty = keys[int(key)], True
        elif key in ("[", "]"):
            fi = (fi + (1 if key == "]" else -1)) % len(frames)
        elif key == "w":
            save_frames(m["path"], owner, [["".join(r) for r in f] for f in frames])
            dirty, note = False, "written"
        elif key in ("q", "\033"):
            if not dirty or armed:
                return
            note = "unsaved: q again to discard"
        armed = note.startswith("unsaved")


def interactive(mascots: list[dict], mi: int) -> None:
    vi, ai, fi, light, note = [0] * len(mascots), 0, 0, False, ""
    fd, saved = sys.stdin.fileno(), termios.tcgetattr(sys.stdin.fileno())
    sys.stdout.write("\033[?1049h\033[?25l")
    try:
        tty.setcbreak(fd)
        while True:
            m = mascots[mi]
            v = m["versions"][vi[mi]]
            frames, names = v["frames"], list(v["animations"])
            anim = v["animations"][names[ai % len(names)]]
            if fi >= len(anim["steps"]) and anim["then"] in v["animations"]:
                ai, fi = names.index(anim["then"]), 0
                anim = v["animations"][anim["then"]]
            index, dx = anim["steps"][fi % len(anim["steps"])]
            page, muted = PAGES[light]
            lines = render_frame(v, index, page)
            height = max(len(render_frame(v, i, page)) for i in range(len(frames)))
            width = max(visible_width(line) for i in range(len(frames)) for line in render_frame(v, i, page))
            cols, rows = shutil.get_terminal_size()
            top, left = max(1, (rows - height - 2) // 2 + 1), max(1, (cols - width) // 2 + 1)
            animated = len(anim["steps"]) > 1 and anim["fps"]
            label = (f"{mi + 1}/{len(mascots)} {m['name']} · {vi[mi] + 1}/{len(m['versions'])} {v['name']}"
                     f" ({v.get('render', v['kind'])}{', %d frames' % len(frames) if animated else ''})"
                     + (f" · {ai % len(names) + 1}/{len(names)} {names[ai % len(names)]}" if len(names) > 1 else "")
                     + "   ↑↓ mascot  ←→ version  a animation  e edit  tab page  q quit" + (f"   {note}" if note else ""))
            out = [sgr(None, page), "\033[2J"]
            x = left + dx
            out += [f"\033[{top + i};{max(1, x)}H{crop(line, 1 - x)}" for i, line in enumerate(lines)]
            out.append(f"\033[{top + height + 1};{max(1, (cols - len(label)) // 2 + 1)}H{sgr(muted, page)}{label}")
            sys.stdout.write("".join(out))
            sys.stdout.flush()
            if not select.select([fd], [], [], 1 / anim["fps"] if animated else None)[0]:
                fi += 1
                continue
            key, note = os.read(fd, 8).decode(errors="ignore"), ""
            if key in ("q", "Q", "\x03"):
                break
            if key == "e":
                if v["kind"] != "pixels":
                    note = "glyph versions are edited in the file"
                    continue
                edit(fd, m, v, light)
                try:
                    mascots[mi] = load(m["path"])
                except (ValueError, KeyError, IndexError) as err:
                    note = f"reload failed: {err}"
                fi = 0
            if key == "\t":
                light = not light
            elif key == "a":
                ai, fi = (ai + 1) % len(names), 0
            elif key in ("\033[A", "\033[B"):
                mi, ai, fi = (mi + (1 if key == "\033[B" else -1)) % len(mascots), 0, 0
            elif key in ("\033[C", "\033[D"):
                vi[mi], ai, fi = (vi[mi] + (1 if key == "\033[C" else -1)) % len(m["versions"]), 0, 0
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, saved)
        sys.stdout.write("\033[0m\033[?25h\033[?1049l")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("mascots", nargs="*", help="mascot or mascot/version names; interactive starts on the first")
    parser.add_argument("--gallery", action="store_true", help="print the versions side by side and exit")
    parser.add_argument("--no-color", action="store_true", help="gallery without ANSI colour")
    parser.add_argument("--list", action="store_true", help="list mascots and versions")
    args = parser.parse_args()

    mascots = [load(p) for p in sorted(ROOT.glob("*.mascot.toml"))]
    known = {m["name"] for m in mascots} | {f"{m['name']}/{v['name']}" for m in mascots for v in m["versions"]}
    if missing := [n for n in args.mascots if n not in known]:
        parser.error("unknown mascot(s): " + ", ".join(missing))
    if args.list:
        for m in mascots:
            print(f"{m['name']:16} " + "  ".join(v["name"] + "".join(f"+{a}" for a in list(v["animations"])[1:])
                                                 for v in m["versions"]))
        return 0
    if args.gallery or args.no_color or not sys.stdout.isatty():
        print(gallery(mascots, args.mascots, not args.no_color))
        return 0
    start = next((i for i, m in enumerate(mascots) if args.mascots and m["name"] == args.mascots[0].split("/")[0]), 0)
    interactive(mascots, start)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
