"""Write synthetic full-screen JPGs of the real multipart addon renderer.

Usage: python3 addon/tests/transfer_images.py .cache/transfer-fixtures [--lua luajit]
Requires Pillow and Lua 5.1/LuaJIT; no real WoW screenshot is claimed.
"""

import argparse
import json
from pathlib import Path
import subprocess

from PIL import Image, ImageDraw


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--lua", default="lua5.1")
    args = parser.parse_args()
    args.directory.mkdir(parents=True, exist_ok=True)
    result = subprocess.run(
        [args.lua, str(Path(__file__).with_name("transfer_render.lua"))],
        capture_output=True, check=True, text=True,
    )
    count = 0
    for line in result.stdout.splitlines():
        record = json.loads(line)
        if record["kind"] == "snapshot":
            (args.directory / "request.json").write_text(record["json"], encoding="utf-8")
        elif record["kind"] == "frame":
            count += 1
            image = Image.new("RGB", (record["width"], record["height"]), (32, 53, 79))
            draw = ImageDraw.Draw(image)
            for rectangle, color in [(record["white"], "white")] + [(rectangle, "black") for rectangle in record["black"]]:
                x, y, width, height = rectangle
                draw.rectangle((x, y, x + width - 1, y + height - 1), fill=color)
            image.save(args.directory / f"frame-{count:03}.jpg", quality=75, subsampling=2)
        else:
            print(f"Rendered {count} synthetic JPG frames in {record['updates']} fixture updates; max {record['max_resumes']} task resumes per update.")


if __name__ == "__main__":
    main()
