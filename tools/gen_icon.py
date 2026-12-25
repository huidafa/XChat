"""Generate the XChat brand icon (assets/app.ico, assets/app.png and the
in-package appicon.png used for the window / tray icon).

The mark is geometric: a VS Code blue rounded tile with a white X drawn with
rounded stroke caps — the same X as drawBrandTile / drawXLogo in the app.
Run with Python + Pillow:  python tools\\gen_icon.py
"""
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parent.parent
OUT_ICO = ROOT / "assets" / "app.ico"
OUT_PNG = ROOT / "assets" / "app.png"
OUT_PKG = ROOT / "internal" / "ui" / "appicon.png"

BLUE = (0, 122, 204, 255)  # VS Code accent #007ACC (colAccent)
WHITE = (255, 255, 255, 255)


def render(size: int) -> Image.Image:
    """Render the 64-unit design at `size` with 4x supersampling."""
    scale = 4
    s = size * scale
    u = s / 64.0
    img = Image.new("RGBA", (s, s), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)

    # Flat rounded VS Code blue tile — no gradients, no outline.
    radius = int(15 * u)
    d.rounded_rectangle([0, 0, s - 1, s - 1], radius=radius, fill=BLUE)

    # Geometric X: arms span 22%..78%, stroke 12% of the tile, round caps.
    p0 = int(22 * u)
    p1 = s - 1 - int(22 * u)
    stroke = int(12 * u)
    r = stroke // 2
    d.line([(p0, p0), (p1, p1)], fill=WHITE, width=stroke)
    d.line([(p1, p0), (p0, p1)], fill=WHITE, width=stroke)
    for cx, cy in ((p0, p0), (p1, p1), (p1, p0), (p0, p1)):
        d.ellipse([cx - r, cy - r, cx + r, cy + r], fill=WHITE)
    return img.resize((size, size), Image.Resampling.LANCZOS)


def main() -> None:
    OUT_ICO.parent.mkdir(parents=True, exist_ok=True)
    OUT_PKG.parent.mkdir(parents=True, exist_ok=True)
    master = render(256)
    sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
    master.save(OUT_ICO, format="ICO", sizes=[(s, s) for s in sizes])
    master.save(OUT_PNG, format="PNG")
    master.save(OUT_PKG, format="PNG")
    print(f"wrote {OUT_ICO} ({OUT_ICO.stat().st_size} bytes)")
    print(f"wrote {OUT_PNG} and {OUT_PKG}")


if __name__ == "__main__":
    main()
