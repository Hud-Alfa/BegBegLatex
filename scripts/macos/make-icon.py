"""Draws the BB monogram with PIL and writes AppIcon.icns (PNG chunks).

Output is committed; rerun only when the artwork changes:
    python scripts/macos/make-icon.py
"""
import io
import struct
from pathlib import Path

from PIL import Image, ImageDraw

BG = (24, 33, 51, 255)
FG = (240, 244, 250, 255)
ACCENT = (86, 156, 214, 255)
S = 4096  # supersampled master, downscaled with LANCZOS


def draw_b(d, x, y, w, h, t, fg, bg):
    """Geometric capital B: stem + two bowls, counters cut out in bg."""
    mid = y + h * 0.5
    wt, wb = w * 0.88, w
    r = t * 1.5
    d.rounded_rectangle([x, y, x + wt, mid + t * 0.25], r, fill=fg, corners=(False, True, False, False))
    d.rounded_rectangle([x, mid - t * 0.25, x + wb, y + h], r, fill=fg, corners=(False, True, True, False))
    cr = max(r - t, 1)
    d.rounded_rectangle([x + t, y + t, x + wt - t, mid - t * 0.5], cr, fill=bg)
    d.rounded_rectangle([x + t, mid + t * 0.5, x + wb - t, y + h - t], cr, fill=bg)


def master():
    img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    m = int(S * 100 / 1024)  # macOS icon grid margin
    d.rounded_rectangle([m, m, S - m, S - m], int(S * 0.2237 * 0.805), fill=BG)
    h = S * 0.40
    w = S * 0.235
    t = S * 0.062
    gap = S * 0.045
    x0 = (S - (2 * w + gap)) / 2
    y0 = (S - h) / 2
    draw_b(d, x0, y0, w, h, t, FG, BG)
    draw_b(d, x0 + w + gap, y0, w, h, t, ACCENT, BG)
    return img


CHUNKS = [  # type, pixel size
    ("ic07", 128), ("ic08", 256), ("ic09", 512), ("ic10", 1024),
    ("ic11", 32), ("ic12", 64), ("ic13", 256), ("ic14", 512),
]


def png(img, size):
    buf = io.BytesIO()
    img.resize((size, size), Image.LANCZOS).save(buf, "PNG", optimize=True)
    return buf.getvalue()


def main():
    m = master()
    body = b""
    for tag, size in CHUNKS:
        data = png(m, size)
        body += tag.encode() + struct.pack(">I", 8 + len(data)) + data
    out = Path(__file__).with_name("AppIcon.icns")
    out.write_bytes(b"icns" + struct.pack(">I", 8 + len(body)) + body)
    print("wrote", out, out.stat().st_size, "bytes")


if __name__ == "__main__":
    main()
