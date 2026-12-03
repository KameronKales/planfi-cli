# Discover operations and project monthly savings

Run beside the PlanFi executable in a POSIX shell. Read month 0 and month 12 in the result. Net worth rises from $30,000 to $36,187.26.

```sh
work=$(mktemp -d)
./planfi --json ops list
./planfi --json ops schema quote-envelope-target
./planfi --json ops schema compare-retirement-spending
./planfi --json ops schema forecast
# An unregistered name returns an error.
if ./planfi --json ops schema made-up-forecast; then
  echo 'Expected an unknown-operation error' >&2
  exit 1
fi
./planfi ops example monthly-saving > "$work/monthly-saving.json"
./planfi --json ops validate-forecast < "$work/monthly-saving.json"
./planfi --json ops forecast < "$work/monthly-saving.json"
```
