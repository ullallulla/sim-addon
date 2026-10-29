"""Independently decode synthetic renderer JPGs or an untouched WoW screenshot.

Requires zbarimg (Debian/Ubuntu: zbar-tools). Synthetic checks also need Pillow.
"""

import argparse
import json
from pathlib import Path
import shutil
import subprocess
import tempfile


PAYLOAD = b"NEEDSIM:TEST:1:HELLO-WOW"


def decode(path):
    result = subprocess.run(
        ["zbarimg", "--quiet", "--raw", str(path)], capture_output=True, check=False
    )
    if result.returncode != 0 or result.stdout != PAYLOAD + b"\n":
        raise AssertionError(f"Exact QR payload not decoded from {path}: {result.stdout!r} {result.stderr!r}")


def synthetic(lua):
    from PIL import Image, ImageDraw

    renderer = Path(__file__).with_name("qr_render.lua")
    count = 0
    with tempfile.TemporaryDirectory(prefix="needsim-qr-") as directory:
        for width, height in [(1280, 720), (1920, 1080), (2560, 1440)]:
            for scale in [0.64, 0.9, 1.2]:
                result = subprocess.run(
                    [lua, str(renderer), str(width), str(height), str(scale)],
                    capture_output=True, check=True, text=True,
                )
                render = json.loads(result.stdout)
                assert render["payload"].encode() == PAYLOAD
                image = Image.new("RGB", (width, height), (32, 53, 79))
                draw = ImageDraw.Draw(image)
                for rectangle, color in [(render["white"], "white")] + [
                    (rectangle, "black") for rectangle in render["black"]
                ]:
                    x, y, w, h = (rectangle[key] for key in ["x", "y", "width", "height"])
                    draw.rectangle((x, y, x + w - 1, y + h - 1), fill=color)
                for quality in [75, 100]:
                    path = Path(directory) / f"synthetic-{width}x{height}-{scale}-{quality}.jpg"
                    image.save(path, quality=quality, subsampling=2)
                    decode(path)
                    count += 1
    print(f"Decoded exact payload from {count} synthetic full-screen JPGs ({lua}); live WoW capture remains unverified.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--lua", default="lua5.1", help="Lua interpreter for synthetic renderer checks")
    parser.add_argument("--screenshot", type=Path, help="Decode an existing WoW JPG instead of synthetic fixtures")
    args = parser.parse_args()
    if not shutil.which("zbarimg"):
        parser.error("zbarimg is required (install zbar-tools)")
    if args.screenshot:
        decode(args.screenshot)
        print(f"Exact test payload decoded from {args.screenshot}")
    else:
        synthetic(args.lua)


if __name__ == "__main__":
    main()
