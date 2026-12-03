"""Use a peer's sampled order and independent real-dollar ledger to check PlanFi paid and unpaid spending."""
import json
from pathlib import Path
import subprocess
from decimal import Decimal, ROUND_HALF_UP
from tempfile import TemporaryDirectory

def verify(binary, observed):
    source = json.loads(Path(observed).read_text())
    assert source["owlplanner"] == "2026.11.19" and source["seed"] == 2026
    usd = lambda value: {"currency": "USD", "amount": str(value.quantize(Decimal(".01"), rounding=ROUND_HALF_UP))}
    # Use Owl's ordering alone. Assign the household's declared two synthetic monthly
    # shocks to those row IDs; they are not 1973/1974 annual market returns.
    shocks = {1973: Decimal("-.20"), 1974: Decimal(".25")}
    with TemporaryDirectory() as temp:
        for method, years in source["years"].items():
            assert len(years) == 12
            paths, totals = [], []
            for i in range(0, len(years), 2):
                returns = [shocks[y] for y in years[i:i+2]]
                paths.append({"id": f"{method}-{i//2+1}", "equityReturns": [float(r) for r in returns]})
                cash, unpaid = Decimal(200), Decimal(0)
                for rate in returns:
                    cash *= 1+rate
                    paid = min(cash, Decimal(90))
                    cash -= paid
                    unpaid += 90-paid
                totals.append(unpaid)
            request = {"startingBalance": usd(Decimal(200)), "withdrawals": [usd(Decimal(90))]*2, "paths": paths}
            proc = subprocess.run([binary, "--db", str(Path(temp)/"unused.sqlite"), "--json", "ops", "assess-spending-paths"],
                                  input=json.dumps(request), text=True, capture_output=True, check=True)
            got = json.loads(proc.stdout)["result"]
            failed = [loss for loss in totals if loss > 0]
            assert got["failedCount"] == len(failed)
            assert got["meanUnpaidAll"] == usd(sum(totals)/len(totals))
            assert got["meanUnpaidFailed"] == usd(sum(failed)/len(failed))
            assert [row["totalUnpaid"] for row in got["outcomes"]] == [usd(v) for v in totals]
            assert got["worstUnpaid"] == usd(max(totals))
    print("PASS Owl 2026.11.19 sampled order and independent dollar severity for twelve supplied paths")
