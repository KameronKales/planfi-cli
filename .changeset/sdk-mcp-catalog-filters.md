---
"planfi-cli": patch
---

Expose `access` (`none`, `read`, `write`, `action-dependent`) and `excludeDeprecated` (`exclude_deprecated` in Python) catalog filters across the TypeScript SDK (`sdk/typescript/client.ts`), Python SDK (`sdk/python/planfi_client.py`), and offline MCP server `planfi_ops_catalog` tool (`cli/mcp.go`), matching `planfi ops catalog` with fail-closed `invalid_input` validation and full backward compatibility.
