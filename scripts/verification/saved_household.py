"""Run with: python3 saved_household.py ./planfi"""
import json
from pathlib import Path
import secrets
import subprocess
import sys
from tempfile import TemporaryDirectory


class Rejected(Exception):
    """A request the host can explain to the caller."""


class CashApp:
    def __init__(self, binary, sessions, memberships, stores):
        self.binary = binary
        self.sessions = sessions          # verified session token -> user ID
        self.memberships = memberships    # user ID -> allowed household IDs
        self.stores = stores              # household ID -> server-configured database

    def _run(self, token, household, operation, request):
        user = self.sessions.get(token)
        if user is None:
            raise Rejected("unauthenticated")
        if household not in self.memberships.get(user, ()):
            raise Rejected("forbidden")
        database = self.stores[household]
        proc = subprocess.run(
            [self.binary, "--db", database, "--json", "ops", operation],
            input=json.dumps(request), text=True, capture_output=True, timeout=30,
        )
        reply = json.loads(proc.stdout)
        if reply["apiVersion"] != 1:
            raise RuntimeError("Unsupported PlanFi response version")
        if proc.returncode or not reply["ok"]:
            code = reply["error"]["code"]
            if code in ("invalid_input", "revision_conflict"):
                raise Rejected(code)
            raise RuntimeError(f"PlanFi operation failed: {code}")
        return reply["result"]

    def read_cash(self, token, household):
        result = self._run(token, household, "budget-records", {})
        return result["openingCash"]

    def save_cash(self, token, household, amount, revision):
        request = {"date": "2030-01-01", "amount": {"currency": "USD", "amount": amount},
                   "revision": revision}
        return self._run(token, household, "set-opening-cash", request)["revision"]


def run_demo(binary, directory):
    # These opaque sessions stand in for sessions issued by the host after login.
    alice, ben = secrets.token_urlsafe(32), secrets.token_urlsafe(32)
    app = CashApp(binary, {alice: "alice", ben: "ben"},
                  {"alice": {"maple"}, "ben": {"cedar"}},
                  {"maple": directory / "maple.sqlite", "cedar": directory / "cedar.sqlite"})

    def snapshot():
        return app.read_cash(alice, "maple")["value"], app.read_cash(ben, "cedar")["value"]

    def expect_rejection(code, action):
        before = snapshot()
        try:
            action()
        except Rejected as error:
            if str(error) != code:
                raise
        else:
            raise AssertionError(f"Expected {code}")
        if snapshot() != before:
            raise AssertionError("Rejected request changed a saved record")

    app.save_cash(alice, "maple", "1000.00", "")
    cedar_revision = app.save_cash(ben, "cedar", "800.00", "")
    editor_one = app.read_cash(alice, "maple")["value"]
    editor_two = app.read_cash(alice, "maple")["value"]
    expect_rejection("unauthenticated", lambda: app.read_cash("", "maple"))
    expect_rejection("forbidden", lambda: app.read_cash(alice, "cedar"))
    expect_rejection("forbidden", lambda: app.save_cash(alice, "cedar", "25.00", cedar_revision))
    expect_rejection("invalid_input", lambda: app.save_cash(alice, "maple", "12.345", editor_one["revision"]))
    print("Session, membership and amount checks passed. Maple $1,000.00, Cedar $800.00.")

    # Two editors started with the same revision. Only the first save succeeds.
    app.save_cash(alice, "maple", "1100.00", editor_one["revision"])
    expect_rejection("revision_conflict", lambda: app.save_cash(alice, "maple", "1050.00", editor_two["revision"]))
    current, cedar = snapshot()
    if current["amount"]["amount"] != "1100.00" or cedar["amount"]["amount"] != "800.00":
        raise AssertionError("Unexpected balances after conflict")
    print("Stale edit rejected. Maple $1,100.00, Cedar $800.00.")

    # The editor sees the current $1,100 and explicitly confirms a new amount.
    app.save_cash(alice, "maple", "1150.00", current["revision"])
    final, unchanged = snapshot()
    if final["amount"]["amount"] != "1150.00" or unchanged != cedar:
        raise AssertionError("Unexpected records after confirmed edit")
    print("Confirmed edit saved. Maple $1,150.00, Cedar $800.00.")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("Usage: python3 saved_household.py PATH_TO_PLANFI")
    with TemporaryDirectory() as directory:
        run_demo(Path(sys.argv[1]).resolve(), Path(directory))
