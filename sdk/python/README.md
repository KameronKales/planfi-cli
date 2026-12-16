# PlanFi Python Client

Thin, zero-dependency Python 3.11+ subprocess client for `planfi --json ops`.

## Offline package installation

`sdk/python` ships with a PEP 621 `pyproject.toml` (`planfi-client`, zero runtime dependencies, `setuptools.build_meta`) whose PEP 440 version stays synchronized with `cmd/planfi/VERSION`. Install it offline from a local checkout or extracted source archive, or import `planfi_client.py` directly via `PYTHONPATH`:

```sh
# Editable or standard offline install (requires setuptools in the target environment)
pip install --no-build-isolation --no-deps ./path/to/planfi-cli/sdk/python

# Or import directly without pip
PYTHONPATH=./path/to/planfi-cli/sdk/python python3 -c "import planfi_client; print(planfi_client.PlanFiClient)"
```

Run the SDK test suite against a built `planfi` binary:

```sh
python3 sdk/python/test_planfi_client.py ./planfi
```

## Quickstart

Install `planfi-client` offline, copy `planfi_client.py` into your project, or add `sdk/python` to `PYTHONPATH`, then call operations against a temporary or application-managed SQLite database:

```python
from planfi_client import PlanFiClient, PlanFiError, is_known, unwrap_observation, usd

client = PlanFiClient(binary="planfi", db="./household.sqlite")

# Standalone forecast (does not open the household database)
sample = client.sample("forecast")
rows = client.forecast(sample)
print("Month 12 net worth:", rows[12]["netWorth"]["amount"])

# Household reads and writes with explicit unknown vs. known zero handling
records = client.call("list-budget-records")
if not is_known(records["openingCash"]):
    client.call("set-opening-cash", {"date": "2026-01-01", "amount": usd("1500.00")})

month = client.call("budget-month", {"month": "2026-01"})
closing = unwrap_observation(month["closing"])
if closing is not None:
    print("January closing cash:", closing["amount"])
```

## Handle structured errors

Non-zero exits, envelope errors, and malformed responses raise `PlanFiError` with the structured `code`, `message`, optional RFC 6901 `pointer`, optional `path`, and `exit_code`:

```python
try:
    client.call("set-opening-cash", {"date": "2026-01-01", "amount": usd("10.007")})
except PlanFiError as err:
    print(err.code, err.pointer, err.message)
```

## Generate per-operation `TypedDict` declarations

Emit dependency-free Python 3.11+ `Request`, `Result`, and `Response` `TypedDict` declarations for any operation directly from the installed binary:

```sh
planfi ops python forecast > forecast_types.py
planfi ops python set-opening-cash > set_opening_cash_types.py
```

The generated `USD`, `CurrencyAmount`, and `UnitPrice` types match `planfi_client.py`:

```python
from typing import cast
import forecast_types
from planfi_client import PlanFiClient

client = PlanFiClient(binary="planfi")
sample = cast(forecast_types.Request, client.sample("forecast"))
rows = cast(forecast_types.Result, client.call("forecast", sample))
print("Month 12 net worth:", rows[12]["netWorth"]["amount"])
```

## Client methods and helpers

- `PlanFiClient(binary="planfi", db=None, timeout=30.0)`: wraps `planfi --json ops` with `apiVersion: 1` envelope validation and UTF-8 stdin/stdout.
- `call(op, body=None)`, `catalog(domain=None, search=None, *, access=None, exclude_deprecated=False, timeout=None)`, `schema(name, compact=False, example=False)`, `sample(name)`, `run_raw(args, body=None)`.
- Convenience wrappers: `forecast(plan_or_request)`, `household_state()`, `backtest(request)`, `calculate(calculator, input_obj)`.
- Helpers and types: `usd(amount)`, `is_known(observation)`, `unwrap_observation(observation)`, `USD`, `CurrencyAmount`, `UnitPrice`, `OperationAccess`, `PlanFiError`.
- **Unified string revisions & `deprecatedFor` metadata:** All `revision` tokens returned across every domain are opaque JSON strings (`planning.Revision`, with pre-`v1.0.0` CLI decoding for legacy non-negative JSON integers). Legacy read-op aliases returned by `client.catalog()` include a `"deprecatedFor"` key naming their canonical `list-*` / `get-*` operation (omitted on canonical operations); pass `exclude_deprecated=True` (optionally combined with `access="read" | "none" | "write" | "action-dependent"`) to filter them out server-side.
