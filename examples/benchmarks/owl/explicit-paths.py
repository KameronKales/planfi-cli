"""Record seeded Owl return-vector order for an explicit-path adapter check."""
from importlib.metadata import version
import json
import numpy as np
from owlplanner.rate_models.historical_bootstrap import BootstrapSORRateModel
from owlplanner.rate_models._builtin_impl import load_historical_slice

assert version("owlplanner") == "2026.11.19"
data, years = load_historical_slice(1973, 1974)
observed = {"owlplanner": version("owlplanner"), "seed": 2026, "years": {}}
for method in ("iid", "block"):
    model = BootstrapSORRateModel(dict(frm=1973, to=1974, bootstrap_type=method, block_size=2), seed=2026)
    samples = model.generate(12)
    # Match complete sampled vectors against the two original annual rows.
    observed["years"][method] = [int(years[np.flatnonzero((data == row).all(axis=1))[0]]) for row in samples]
print(json.dumps(observed, indent=2))
