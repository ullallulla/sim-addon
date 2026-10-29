# Lua QR encoder

`qrencode.lua` is vendored from
[speedata/luaqrcode](https://github.com/speedata/luaqrcode/tree/5a9c34bc04d5113048df8528af72ef31d25b7300),
commit `5a9c34bc04d5113048df8528af72ef31d25b7300`. It is pure Lua and uses no
filesystem, module loader, or external bit library. Its BSD-3-Clause copyright
and terms remain in the source and in `luaqrcode-LICENSE.txt`; distribute both.

Local changes include a TOC adapter: bind the addon namespace from `...`,
shadow the upstream global `testing` flag with `local testing = false`, and
assign `NeedSim.QREncode = qrcode` before the final module return. Chunk 11 adds
an optional fourth `qrcode` argument, a work callback for an opted-in coroutine.
Weak per-coroutine task records isolate yield counters; instrumented inner loops
yield after 1024 iterations. Synchronous callers retain identical matrices and
the upstream API; fixture checks compare every cell. The normal upstream return
remains usable by standalone Lua tools. Upstream matrices are
column-major (`matrix[x][y]`), with positive cells black and negative cells white.

SHA-256 of the **unmodified upstream** files:

```text
c5afe1f5026208e59e5bae9b1ec617725aaba37c5a1aeaf5ac8c4d4b68d96d85  qrencode.lua
589ed758767cd7bad07510a9bcae16a1b482c022845db1b8dca2838ff33af378  License.md
```

The encoder precomputes a fixed 256×256 XOR lookup when loaded. NeedSim caches
the small diagnostic matrix; multipart frames are encoded on demand by the
[cooperative sender](../../../transport/README.md). The work hook does not alter
upstream data tables, mask selection, error correction or matrix orientation.
