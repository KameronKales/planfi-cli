"""Thin, zero-dependency typed Python client for `planfi --json ops`."""
from __future__ import annotations

import json
from pathlib import Path
import subprocess
from typing import Any, Literal, TypedDict, TypeVar

T = TypeVar("T")


class USD(TypedDict):
    currency: Literal["USD"]
    amount: str


class CurrencyAmount(TypedDict):
    currency: str
    amount: str


class UnitPrice(TypedDict):
    currency: Literal["USD"]
    amount: str


class PlanFiError(RuntimeError):
    """Structured error returned by `planfi --json`."""

    def __init__(
        self,
        code: str,
        message: str,
        pointer: str | None = None,
        path: str | None = None,
        exit_code: int = 1,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.message = message
        self.pointer = pointer
        self.path = path
        self.exit_code = exit_code


def usd(amount: str) -> USD:
    return {"currency": "USD", "amount": amount}


def is_known(observation: dict[str, Any]) -> bool:
    return observation.get("status") == "known"


def unwrap_observation(observation: dict[str, Any]) -> Any | None:
    if observation.get("status") == "known":
        return observation.get("value")
    return None


class PlanFiClient:
    """Subprocess client wrapping `planfi --json ops` with envelope v1 validation.

    Combine with `planfi ops python <NAME>` for per-operation Request/Result
    TypedDict declarations compatible with USD, CurrencyAmount, and UnitPrice.
    """

    def __init__(
        self,
        binary: str | Path = "planfi",
        db: str | Path | None = None,
        timeout: float = 30.0,
    ) -> None:
        self.binary = str(binary)
        self.db = str(db) if db is not None else None
        self.timeout = timeout

    def run_raw(self, args: list[str], body: Any | None = None) -> Any:
        cmd = [self.binary, "--json"]
        if self.db is not None:
            cmd.extend(["--db", self.db])
        cmd.extend(args)
        try:
            proc = subprocess.run(
                cmd,
                input="" if body is None else json.dumps(body),
                capture_output=True,
                text=True,
                encoding="utf-8",
                timeout=self.timeout,
            )
        except (subprocess.TimeoutExpired, OSError) as exc:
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
            )
        return reply.get("result")

    @staticmethod
    def _assert_op_name(name: str) -> None:
        if not name or name.startswith("-"):
            raise PlanFiError("invalid_input", f"Invalid operation name: {name!r}")

    def call(self, op: str, body: Any | None = None) -> Any:
        self._assert_op_name(op)
        return self.run_raw(["ops", op], {} if body is None else body)

    def catalog(self, domain: str | None = None, search: str | None = None) -> list[dict[str, Any]]:
        args = ["ops", "catalog"]
        if domain:
            args.extend(["-domain", domain])
        if search:
            args.extend(["-search", search])
        return self.run_raw(args)

    def schema(self, name: str, compact: bool = False, example: bool = False) -> dict[str, Any]:
        self._assert_op_name(name)
        args = ["ops", "schema"]
        if compact:
            args.append("-compact")
        if example:
            args.append("-example")
        args.append(name)
        return self.run_raw(args)

    def sample(self, name: str) -> Any:
        self._assert_op_name(name)
        return self.run_raw(["ops", "sample", name])

    def forecast(self, plan_or_request: dict[str, Any]) -> list[dict[str, Any]]:
        return self.call("forecast", plan_or_request)

    def household_state(self) -> dict[str, Any]:
        return self.call("household-state", {})

    def backtest(self, request: dict[str, Any]) -> dict[str, Any]:
        return self.call("backtest", request)

    def calculate(self, calculator: str, input_obj: dict[str, Any]) -> dict[str, Any]:
        return self.call("calculate", {"calculator": calculator, "input": input_obj})
