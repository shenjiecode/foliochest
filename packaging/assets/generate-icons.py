"""Regenerate app/web icons from the user-provided RGBA logo (requires Pillow)."""
import io
import struct
from pathlib import Path
from PIL import Image

# PNG-in-ICNS chunk sizes (standard macOS icon types), rendered purely with
# struct.pack so generation never depends on Pillow's optional ICNS encoder.
ICNS_CHUNKS = (("icp4", 16), ("icp5", 32), ("icp6", 64), ("ic07", 128), ("ic08", 256), ("ic09", 512))


def png_bytes(canvas: Image.Image, size: int) -> bytes:
    buffer = io.BytesIO()
    canvas.resize((size, size), Image.Resampling.LANCZOS).save(buffer, format="PNG")
    return buffer.getvalue()


def write_icns(path: Path, canvas: Image.Image) -> None:
    chunks = []
    for type_, size in ICNS_CHUNKS:
        png = png_bytes(canvas, size)
        chunks.append(type_.encode("ascii") + struct.pack(">I", len(png) + 8) + png)
    body = b"".join(chunks)
    path.write_bytes(b"icns" + struct.pack(">I", len(body) + 8) + body)


assets = Path(__file__).resolve().parent
source = Image.open(assets / "logo-original.png").convert("RGBA")
bounds = source.getchannel("A").getbbox()
if bounds is None:
    raise ValueError("Logo is fully transparent")
mark = source.crop(bounds)
mark.thumbnail((448, 448), Image.Resampling.LANCZOS)
canvas = Image.new("RGBA", (512, 512))
canvas.alpha_composite(mark, ((512 - mark.width) // 2, (512 - mark.height) // 2))
canvas.save(assets / "logo.png", optimize=True)
for name, size in (("foliochest.png", 256), ("favicon-32.png", 32), ("apple-touch-icon.png", 180)):
    canvas.resize((size, size), Image.Resampling.LANCZOS).save(assets / name, optimize=True)
canvas.save(assets / "foliochest.ico", sizes=[(n, n) for n in (16, 24, 32, 48, 64, 128, 256)])
write_icns(assets / "foliochest.icns", canvas)
