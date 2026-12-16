"""Thin, zero-dependency typed Python client for `planfi --json ops`."""
from __future__ import annotations

import json
import os
from pathlib import Path
import subprocess
from typing import Any, Generic, Literal, NotRequired, TypeAlias, TypedDict, TypeGuard, TypeVar, overload

T = TypeVar("T")

PlanFiErrorCode: TypeAlias = (
    Literal[
        "invalid_input",
        "revision_conflict",
        "not_found",
        "already_exists",
        "incompatible_version",
        "canceled",
        "timeout",
        "interactive_required",
        "input_required",
        "command_failed",
        "invalid_response",
    ]
    | str
)


OperationAccess: TypeAlias = Literal["none", "read", "write", "action-dependent"] | str


class USD(TypedDict):
    currency: Literal["USD"]
    amount: str


class CurrencyAmount(TypedDict):
    currency: str
    amount: str


class UnitPrice(TypedDict):
    currency: Literal["USD"]
    amount: str


class StatementQuote(TypedDict):
    baseCurrency: str
    quoteCurrency: str
    rate: str
    date: str
    source: str


class KnownObservation(TypedDict, Generic[T]):
    status: Literal["known"]
    value: T


class UnknownObservation(TypedDict):
    status: Literal["unknown"]


Observation: TypeAlias = KnownObservation[T] | UnknownObservation


class KnownCurrencyValue(TypedDict):
    status: Literal["known"]
    value: CurrencyAmount
    rates: NotRequired[list[StatementQuote]]


class UnknownCurrencyValue(TypedDict):
    status: Literal["unknown"]
    reason: str


CurrencyValue: TypeAlias = KnownCurrencyValue | UnknownCurrencyValue


class PlanFiError(RuntimeError):
    """Structured error returned by `planfi --json`."""

    def __init__(
        self,
        code: PlanFiErrorCode,
        message: str,
        pointer: str | None = None,
        path: str | None = None,
        exit_code: int = 1,
        source: str | None = None,
        line: int | None = None,
        column: int | None = None,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.message = message
        self.pointer = pointer
        self.path = path
        self.source = source
        self.line = line
        self.column = column
        self.exit_code = exit_code


def usd(amount: str) -> USD:
    return {"currency": "USD", "amount": amount}


def currency_amount(currency: str, amount: str) -> CurrencyAmount:
    return {"currency": currency, "amount": amount}


def unit_price(amount: str) -> UnitPrice:
    return {"currency": "USD", "amount": amount}


@overload
def is_known(observation: CurrencyValue) -> TypeGuard[KnownCurrencyValue]: ...


@overload
def is_known(observation: Observation[T]) -> TypeGuard[KnownObservation[T]]: ...


@overload
def is_known(observation: dict[str, Any]) -> TypeGuard[KnownObservation[Any]]: ...


def is_known(observation: Any) -> TypeGuard[KnownObservation[Any]]:
    return isinstance(observation, dict) and observation.get("status") == "known"


@overload
def unwrap_observation(observation: CurrencyValue) -> CurrencyAmount | None: ...


@overload
def unwrap_observation(observation: Observation[T]) -> T | None: ...


@overload
def unwrap_observation(observation: dict[str, Any]) -> Any | None: ...


def unwrap_observation(observation: Any) -> Any | None:
    if is_known(observation):
        return observation.get("value")
    return None


class PlanFiClient:
    """Subprocess client wrapping `planfi --json ops` with envelope v1 validation.

    Combine with `planfi ops python <NAME>` (or `-all` / `-domain DOMAIN`) for
    Request/Result TypedDict declarations compatible with USD, CurrencyAmount,
    UnitPrice, and CurrencyValue.
    """

    def __init__(
        self,
        binary: str | Path | None = None,
        db: str | Path | None = None,
        timeout: float = 30.0,
    ) -> None:
        if binary is not None:
            self.binary = str(binary)
        else:
            env_bin = os.environ.get("PLANFI_BIN", "").strip()
            self.binary = env_bin if env_bin else "planfi"
        self.db = str(db) if db is not None else None
        self.timeout = timeout

    def run_raw(
        self,
        args: list[str],
        body: Any | None = None,
        *,
        timeout: float | None = None,
    ) -> Any:
        cmd = [self.binary, "--json"]
        if self.db is not None:
            cmd.extend(["--db", self.db])
        cmd.extend(args)
        effective_timeout = self.timeout if timeout is None else timeout
        try:
            proc = subprocess.run(
                cmd,
                input="" if body is None else json.dumps(body),
                capture_output=True,
                text=True,
                encoding="utf-8",
                timeout=effective_timeout,
            )
        except subprocess.TimeoutExpired as exc:
            raise PlanFiError(
                "timeout",
                f"planfi command timed out after {effective_timeout}s",
                exit_code=1,
            ) from exc
        except OSError as exc:
            raise PlanFiError("command_failed", str(exc), exit_code=1) from exc
        if not proc.stdout:
            raise PlanFiError("command_failed", proc.stderr.strip() or "planfi produced no output", exit_code=proc.returncode)
        try:
            reply = json.loads(proc.stdout)
        except json.JSONDecodeError as exc:
            raise PlanFiError("invalid_response", f"PlanFi returned non-JSON output: {proc.stdout[:200]}", exit_code=proc.returncode or 1) from exc
        if reply.get("apiVersion") != 1:
            raise PlanFiError("incompatible_version", f"Unsupported PlanFi apiVersion: {reply.get('apiVersion')}", exit_code=proc.returncode)
        if proc.returncode != 0 or not reply.get("ok"):
            err = reply.get("error") or {}
            raise PlanFiError(
                code=err.get("code", "command_failed"),
                message=err.get("message", "planfi operation failed"),
                pointer=err.get("pointer"),
                path=err.get("path"),
                exit_code=proc.returncode,
                source=err.get("source"),
                line=err.get("line"),
                column=err.get("column"),
            )
        return reply.get("result")

    @staticmethod
    def _assert_op_name(name: str) -> None:
        if not name or name.startswith("-"):
            raise PlanFiError("invalid_input", f"Invalid operation name: {name!r}")

    def version(self, *, timeout: float | None = None) -> str:
        res = self.run_raw(["version"], timeout=timeout)
        if isinstance(res, dict) and isinstance(res.get("version"), str):
            return res["version"]
        raise PlanFiError("invalid_response", f"PlanFi returned an unexpected version payload: {res!r}", exit_code=1)

    def has_operation(self, name: str, *, timeout: float | None = None) -> bool:
        if not name or name.startswith("-"):
            return False
        return any(op.get("name") == name for op in self.catalog(timeout=timeout))

    def call(
        self,
        op: str,
        body: Any | None = None,
        *,
        timeout: float | None = None,
    ) -> Any:
        self._assert_op_name(op)
        return self.run_raw(["ops", op], {} if body is None else body, timeout=timeout)

    def catalog(
        self,
        domain: str | None = None,
        search: str | None = None,
        *,
        access: OperationAccess | None = None,
        exclude_deprecated: bool = False,
        timeout: float | None = None,
    ) -> list[dict[str, Any]]:
        args = ["ops", "catalog"]
        if domain:
            args.extend(["-domain", domain])
        if access:
            args.extend(["-access", access])
        if search:
            args.extend(["-search", search])
        if exclude_deprecated:
            args.append("-exclude-deprecated")
        return self.run_raw(args, timeout=timeout)

    def schema(
        self,
        name: str,
        compact: bool = False,
        example: bool = False,
        result: bool = False,
        *,
        timeout: float | None = None,
    ) -> dict[str, Any]:
        self._assert_op_name(name)
        args = ["ops", "schema"]
        if result:
            args.append("-result")
        if compact:
            args.append("-compact")
        if example:
            args.append("-example")
        args.append(name)
        return self.run_raw(args, timeout=timeout)

    def sample(self, name: str, *, timeout: float | None = None) -> Any:
        self._assert_op_name(name)
        return self.run_raw(["ops", "sample", name], timeout=timeout)

    def forecast(
        self,
        plan_or_request: dict[str, Any],
        *,
        timeout: float | None = None,
    ) -> list[dict[str, Any]]:
        return self.call("forecast", plan_or_request, timeout=timeout)

    def household_state(self, *, timeout: float | None = None) -> dict[str, Any]:
        return self.call("household-state", {}, timeout=timeout)

    def backtest(
        self,
        request: dict[str, Any],
        *,
        timeout: float | None = None,
    ) -> dict[str, Any]:
        return self.call("backtest", request, timeout=timeout)

    def calculate(
        self,
        calculator: str,
        input_obj: dict[str, Any],
        *,
        timeout: float | None = None,
    ) -> dict[str, Any]:
        return self.call("calculate", {"calculator": calculator, "input": input_obj}, timeout=timeout)
