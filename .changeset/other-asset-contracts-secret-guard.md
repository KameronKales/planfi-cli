---
"planfi-cli": minor
---

Add validated C3 `OtherAsset` domain contracts (`OtherAssetKind`, `OtherAsset`, `SaveOtherAssetRequest`, `ListOtherAssetsRequest`, `ArchiveOtherAssetRequest`, `ValidateOtherAssetID`) and the shared offline `ValidateNoSecretMaterial` private-key and English BIP-39 2,048-word seed-phrase rejection guard in `planning/` under both default and `-tags planfi_nosqlite` builds (`#805`, slice 1 of `#774`).

Calculation impact: None. These additive Go domain contracts and offline secret-material validators do not alter any existing financial calculation, tax/RMD formula, storage schema, or CLI operation.
