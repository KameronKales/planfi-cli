---
name: planfi-onboarding-trial
description: Reproduce a developer’s first PlanFi result from the supplied downloads and commands. Use when changing the README, offline guides, website examples or installation instructions.
---

# Rehearse a PlanFi developer journey

Start where the reader starts, whether that is a standalone binary, an extracted ZIP, a Go module, a private preview invitation or a public page. Record OS, shell, version and starting URL or document. Place the selected artifact in a fresh directory. A checkout, private credentials, example files or a binary on PATH can mask missing instructions. Use a temporary household database for any saved operation.

For an open-ended developer trial, use the CLI checkout’s `docs/developer-trial.md` as the brief. For a particular change, give the reader a decision such as “increase monthly investing and explain the extra ending balance.” Let them discover the route, file and command from the material under test. Record the first point of friction, workaround and final observed result. If independent trials are requested, give reviewers the same entry conditions, withhold the expected output, and label agent simulations as such.

For a binary-and-files trial, run the supplied input and compare the full response. Change one assumption and explain the difference. Use the steps below when the requested journey includes the corresponding surface.

1. Enter from the homepage or README. Change one assumption. Download the actual input **and** displayed response when offered. Run the downloaded input with the selected binary in an empty directory. Compare the complete JSON result as well as the amount the page displays.
2. For an integration trial, follow the documented integration path. Run the documented CLI commands with the downloaded inputs and advertised binary. For the Go integration, use the documented module tag. Test a shell-specific command in the named shell. Record the host OS separately.
3. For a website trial, check the changed journey in a real browser at desktop and phone widths. Exercise keyboard selection, copy feedback, downloads and deep links. For a prerendered example, check what a visitor can still read and download before JavaScript runs. Use an available browser automation tool such as Playwright.
4. For a website maintenance change, find the matching generator in the website checkout under `scripts/`. For example, run `python3 scripts/sync-first-forecast.py /path/to/planfi --check` to compare the first forecast fixtures with the binary. Run a generator in write mode only when updating the fixtures is part of the task.

Keep a public visitor’s path usable during private preview. Separate the public sample from any install step requiring repository access. Report what worked from the documented starting point, with the input change and observed result. A local preview, CI build and live deployment are distinct observations. Repeat the original failing step after a fix.
