---
"planfi-cli": patch
---

Prioritize draining open `stage:review` PRs (`merge_pr` -> `review_pr` -> `fix_pr`, FIFO) ahead of dispatching new `stage:ready` work in `factory-control`, scan issue comments for domain and contention locks, add `cli/ops.go` to contention files, and fall back to `gh auth token` for local live control-plane queries.
