# Single-frame QR capture test

Chunk 09's local implementation is available. **No real WoW JPG has been
captured or decoded with this addon yet.** Forever and Retail capture/API
behavior, combat/loading transitions, pixel alignment, screenshot settings,
and Linux/Windows runtime acceptance remain pending. Synthetic tests establish
encoder and lifecycle behavior, not in-game acceptance.
Chunk 11 also uses this controller for [multipart snapshot capture](../transport/README.md),
with a cooperatively prepared matrix and four-pixel/Q-correction geometry.
This guide's fixed test command retains its original payload and eight-pixel/H geometry.

Install the entire `NeedSim` directory as described in the [addon guide](README.md),
including `Libs/` and its license. All three TOCs load the QR modules. In game:

```text
/needsim qrtest
/needsim diagnostics
/needsim qrtest cancel
```

`qrtest` renders and captures one fixed test string, without a trailing newline:

```text
NEEDSIM:TEST:1:HELLO-WOW
```

`NEEDSIM:` is the application prefix; `TEST:1:` identifies this diagnostic only.
It is not a snapshot, simulation request, or the chunk 11 multipart envelope.
The command accepts no custom payload. Sim clicks and manual exports do not
invoke it. This chunk does not watch the screenshot directory or queue jobs.

The selected [pure Lua encoder](NeedSim/Libs/README.md) is pinned and carries
the upstream BSD-3-Clause license. It emits a version-3, 29×29 matrix at error
correction level H for this exact payload. The renderer uses opaque black runs
over white, a four-module quiet zone on every side, and eight physical pixels
per module: 296×296 pixels including the quiet zone. It centers the square at
integer physical coordinates. Pixel conversion follows Blizzard's
[PixelUtil](https://github.com/Gethe/wow-ui-source/blob/live/Interface/AddOns/Blizzard_SharedXML/PixelUtil.lua)
(`768 / physicalHeight / effectiveScale` UI units per pixel). Screens smaller
than the square plus a 16-pixel margin on each side are rejected.

Textures render at most four rows per `OnUpdate`; the completed overlay is
then shown. Capture waits at least two further game updates and 0.1 seconds
before calling the normal `Screenshot()` API. The overlay is noninteractive
and uses the tooltip strata. Its frame and textures are reused across tests.
The first small test encode is synchronous; multipart encoding uses its separate
cooperative sender. Unused textures from larger matrices are cleared in bounded
batches before the next overlay is shown.

Immediately before the call, NeedSim reads the original `screenshotFormat`
and `screenshotQuality`, temporarily sets `jpeg` and `10`, and checks their
readback. It restores each original value after success, failure, timeout,
cancel, logout/reload, or a callback error, including partially applied setters.
It uses `C_CVar` methods when present and global methods otherwise. A failed
restoration stays visible in diagnostics, blocks another capture, and automatically
retries at most once per second when capture conditions are safe. Other screenshot
CVars, including size overrides, are not changed: disable any screenshot size
override for the physical-resolution acceptance checks.

`SCREENSHOT_SUCCEEDED` means the client acknowledged the screenshot; it does
not prove that a JPG contains the QR, identify its path, or establish decoding.
Find the new ordinary screenshot in that client's `Screenshots` directory and
verify it independently. Keep the UI visible and avoid manual screenshots or
other screenshot addons during a pending test: native screenshot events carry
no request identifier, so another capture's event cannot be distinguished.
Idle screenshot events do not change state or CVars. A timeout, cancellation,
or interruption after issuing `Screenshot()` whose acknowledgement is still
unknown blocks further QR captures until `/reload`, preventing a late event
from completing the next capture in that addon session.

## Combat, loading, cancellation, and limits

The addon deliberately defers this diagnostic in combat, during loading or
world transitions, while logged out, when combat state is unreadable, or while
the UI is hidden (including Alt+Z). This is a conservative addon policy; it is
not evidence that Forever forbids screenshots in those states. A deferred test
captures the same fixed string once the client becomes safe. It does not read
or refresh a character snapshot.

Before issuance, entering one of those states hides the overlay and defers the
test. When safe again, rendering restarts. Resolution or UI-scale changes before
capture also restart rendering. Deferral expires after 30 seconds, rendering
after 10 seconds, and the entire test after 60 seconds; expired tests require
another command. The screenshot acknowledgement has its own 10-second timeout.
Frame stalls can delay cleanup until the next update/event, where elapsed time
is checked. Loading after issuance marks the test interrupted and cleans up;
it does not automatically take a second screenshot.

`/needsim qrtest cancel` hides a visible overlay, restores temporary settings,
and cancels a deferred test. It cannot retract an already issued screenshot.
Only one test may be active. If a native API/event is unavailable, settings
cannot be read/set, or rendering fails, the command reports a diagnostic and
does not report a successful QR transfer. Screenshot API calls rejected by a
client require investigation; the addon does not repeatedly invoke them.

The initial API evidence is the kit's
[measured Forever API surface](https://github.com/Thunderz96/forever-addon-kit/blob/8dc297689059dd204bf8663a05aaa36d6a628b76/data/forever_api.json),
which lists `Screenshot`, `GetPhysicalScreenSize`, `IsLoggedIn`, and global and
namespaced CVar functions. Function presence does not establish working calls,
event registration, CVar access, or behavior during combat/loading. These are
explicit live checks below.

## Local verification

From the repository root:

```sh
lua5.1 addon/tests/run.lua
luajit addon/tests/run.lua
python3 addon/tests/verify_qr.py
python3 addon/tests/verify_qr.py --lua luajit
go test ./...
go test -race ./...
go vet ./...
```

The independent image checks require Python Pillow and `zbarimg` (on Debian or
Ubuntu, `python3-pil` and `zbar-tools`). `qr_render.lua` loads the real encoder
and screenshot controller using the fixture UI, exports its actual texture
rectangles, and verifies integer coordinates. The Python script rasterizes
those rectangles onto synthetic full-screen images and saves temporary JPGs
with chroma subsampling at qualities 75 and 100. ZBar must decode exactly one
symbol containing the exact payload, with no unexpected bytes.

Verified locally: all addon fixtures under Lua 5.1 and LuaJIT; exact decoding of
18 synthetic JPGs per interpreter, at 1280×720, 1920×1080 and 2560×1440, each at
effective UI scales 0.64, 0.9 and 1.2, with both JPEG qualities. Effective frame
scale in the fixture is not a tested in-game UI-scale slider value. Temporary
images are deleted after testing. These are not screenshots from WoW, and JPEG
quality values here do not assert a mapping to the client's quality CVar.

Lifecycle fixtures cover row limits and settling updates, duplicate commands,
success/failure/synchronous acknowledgements, timeout/late events, cancellation,
combat/loading/hidden-UI deferral, world transitions, deferred/render timeouts,
partial/throwing/silent CVar failures, restoration retries, global CVar fallback,
unavailable APIs/events, restricted dimensions, changed screen/UI scale, and
logout cleanup. QR commands never cast a loot vote or create a Sim request.

## Live-client acceptance — pending

Run on both Linux/Wine and Windows. Record the date, OS, actual client
version/build/interface, loaded TOC, display mode, screenshot size override,
physical resolution, UI scale setting, and the effective frame scale.
Retail can check the capture UI, but does not certify Forever behavior.

1. Record the original values with
   `/dump GetCVar("screenshotFormat"), GetCVar("screenshotQuality")`.
   Leave the UI visible. Run `/needsim qrtest` outside combat and inspect Lua
   errors and diagnostics. Confirm exactly one normal JPG was created, the
   overlay disappears, and both original CVar values return.
2. Retain the untouched JPG. Decode it without cropping or re-encoding:

   ```sh
   python3 addon/tests/verify_qr.py --screenshot /path/to/WoWScrnShot.jpg
   ```

   The helper needs ZBar and compares exact bytes. A phone scan alone is not
   byte-for-byte evidence. Record the screenshot dimensions and checksum with
   the pass/fail result; retain screenshot artifacts privately as appropriate.
3. Repeat across the intended resolutions and UI scales, including the
   synthetic test combinations above where supported. Inspect the quiet zone,
   opaque background, integer module edges, and overlay placement. Set the
   original screenshot format to a different supported format and quality,
   then confirm those values are restored after the JPG test.
4. Queue in combat and during loading; check the deferred message, absence of
   premature screenshots/CVar changes, and one capture after safe resumption.
   Enter combat/loading before and after issuance. Pre-issue tests must hide
   and defer; issued tests must clean up and report interruption without an
   automatic second capture. Test deferral longer than 30 seconds.
5. Test Alt+Z, resolution/UI scale changes while pending, duplicate commands,
   cancellation while deferred and visible, acknowledgement failure/timeout
   where reproducible, and `/reload` while settings are temporarily changed.
   Verify gameplay and ordinary screenshots remain functional afterward.
   When an issued test has an uncertain outcome, confirm a new test requires
   `/reload`. Record unavailable APIs/events and rejected calls explicitly.

No client resolution/UI-scale combination or platform is marked accepted yet.
Chunks 10–11 can use local fixtures, but end-to-end screenshot transport still
needs the retained real-client evidence above.
