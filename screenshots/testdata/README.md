# Synthetic QR screenshot fixture

`needsim-test.jpg` is a **synthetic** 1280×720 image of the actual addon
renderer from chunk 09, at effective scale 0.9. It has an eight-pixel module,
four-module quiet zone and the exact payload `NEEDSIM:TEST:1:HELLO-WOW`.
The image is encoded with Pillow at JPEG quality 75 and chroma subsampling 2.
It contains no real character, client UI or personal screenshot data.

SHA-256:

```text
f3a0210eade77d5245dcc4e4b2bb1e8292155af7fadf7753a5cdb189026bddd1  needsim-test.jpg
```

The Go tests decode this committed fixture without requiring Lua, Pillow,
ZBar, or WoW. It was independently encoded by the vendored Lua library and
rendered by `addon/NeedSim/QR.lua`, not by the Go decoder's QR writer.
Tests for foreign/unsupported QR strings separately use gozxing's QR writer.

To reproduce the fixture from the repository root with Lua 5.1 and Pillow:

```sh
python3 - <<'PY'
import json, subprocess
from PIL import Image, ImageDraw
render = json.loads(subprocess.check_output([
    'lua5.1', 'addon/tests/qr_render.lua', '1280', '720', '0.9']))
image = Image.new('RGB', (render['width'], render['height']), (32, 53, 79))
draw = ImageDraw.Draw(image)
for rectangle, color in [(render['white'], 'white')] + [
        (rectangle, 'black') for rectangle in render['black']]:
    x, y, w, h = (rectangle[key] for key in ['x', 'y', 'width', 'height'])
    draw.rectangle((x, y, x+w-1, y+h-1), fill=color)
image.save('screenshots/testdata/needsim-test.jpg', quality=75, subsampling=2)
PY
```

JPEG bytes/checksum may vary with Pillow/libjpeg versions. The exact decoded
payload and geometry are the interoperability checks. No real WoW JPG has
been added; live capture acceptance remains pending in [the addon guide](../../addon/QR.md).
