---
"planfi-cli": minor
---

Factor single-reader capture seams (`storage.ExportSnapshotFromReader`, `planning.ExportPacketFromReader`, and `planning.DocumentRefsAsOfFromReader`) and extract deterministic offline HTML renderers and templates for `continuity.html` and `spouse.html` into `internal/packethtml` while preserving `storage.ExportSnapshot`, `(*planning.Household).ExportPacket`, `cli.RenderContinuityPacketHTML`, `cli.RenderSpousePacketHTML`, and `cli.RenderExportPacketHTML` as backward-compatible delegates (`#1183`, slice of `#804`).

Calculation impact: None for existing operations (0-cent replay delta; exact byte-for-byte parity on snapshot exports, structured packet exports, and rendered HTML packets).
