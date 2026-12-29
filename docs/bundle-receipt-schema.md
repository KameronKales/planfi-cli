# BundleReceipt/v1 JSON Schema

Installed offline Draft 2020-12 JSON Schema (`urn:planfi:schema:BundleReceipt:v1`) for the sanitized `apiVersion: 1` success and error envelopes emitted by `planfi --json packet continuity --bundle` and `planfi --json packet verify-bundle [--extract]`, and the corresponding Go types in `planning/continuity` (`Receipt` at `#/$defs/BundleReceipt` and `Error` at `#/$defs/BundleError`).

Path-bearing and passphrase-bearing continuity bundle commands run locally through the CLI or Go library (`planning/continuity`) and are intentionally excluded from `planfi ops catalog` and `planfi mcp`. Public receipts and error messages never disclose filenames, paths, URIs, DSNs, passphrases, record IDs, or financial balances.

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "urn:planfi:schema:BundleReceipt:v1",
  "title": "PlanFi Family Continuity Bundle Receipt Envelope (BundleReceipt/v1)",
  "description": "Sanitized apiVersion 1 success and error envelopes for planfi --json packet continuity --bundle and planfi --json packet verify-bundle [--extract], plus shared definitions for planning/continuity.Receipt and planning/continuity.Error.",
  "oneOf": [
    {
      "$ref": "#/$defs/SuccessEnvelope"
    },
    {
      "$ref": "#/$defs/ErrorEnvelope"
    }
  ],
  "$defs": {
    "SuccessEnvelope": {
      "type": "object",
      "description": "Sanitized apiVersion 1 success envelope carrying a BundleReceipt/v1 payload.",
      "additionalProperties": false,
      "required": [
        "apiVersion",
        "ok",
        "result"
      ],
      "properties": {
        "apiVersion": {
          "type": "integer",
          "const": 1
        },
        "ok": {
          "type": "boolean",
          "const": true
        },
        "result": {
          "$ref": "#/$defs/BundleReceipt"
        }
      }
    },
    "ErrorEnvelope": {
      "type": "object",
      "description": "Sanitized apiVersion 1 failure envelope carrying an enumerated BundleError payload.",
      "additionalProperties": false,
      "required": [
        "apiVersion",
        "ok",
        "error"
      ],
      "properties": {
        "apiVersion": {
          "type": "integer",
          "const": 1
        },
        "ok": {
          "type": "boolean",
          "const": false
        },
        "error": {
          "$ref": "#/$defs/BundleError"
        }
      }
    },
    "BundleReceipt": {
      "type": "object",
      "description": "Sanitized FamilyContinuityBundle/v1 receipt returned by Export, Verify, and Extract.",
      "additionalProperties": false,
      "required": [
        "format",
        "asOf",
        "encrypted",
        "portableRestore",
        "sqliteCheck"
      ],
      "properties": {
        "format": {
          "type": "string",
          "const": "FamilyContinuityBundle/v1"
        },
        "asOf": {
          "type": "string",
          "format": "date",
          "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$",
          "description": "Civil snapshot date YYYY-MM-DD."
        },
        "encrypted": {
          "type": "boolean",
          "const": true
        },
        "portableRestore": {
          "type": "string",
          "enum": [
            "verified"
          ],
          "description": "Verification status of the portable HouseholdSnapshot/v1 bundle member."
        },
        "sqliteCheck": {
          "type": "string",
          "enum": [
            "verified",
            "unsupported",
            "omitted"
          ],
          "description": "Verification status of the optional household.sqlite bundle member."
        }
      }
    },
    "BundleError": {
      "type": "object",
      "description": "Sanitized failure detail excluding filenames, paths, URIs, DSNs, passphrases, record IDs, and balances.",
      "additionalProperties": false,
      "required": [
        "code",
        "message"
      ],
      "properties": {
        "code": {
          "$ref": "#/$defs/ErrorCode"
        },
        "message": {
          "type": "string",
          "minLength": 1
        }
      }
    },
    "ErrorCode": {
      "type": "string",
      "description": "Closed enumeration of BundleReceipt/v1 failure codes.",
      "enum": [
        "invalid_input",
        "authentication_failed",
        "incompatible_version",
        "invalid_bundle",
        "limit_exceeded",
        "already_exists",
        "private_publish_unavailable",
        "canceled",
        "command_failed"
      ]
    }
  }
}
```
