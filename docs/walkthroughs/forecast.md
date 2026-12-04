# Project monthly savings

Run beside the PlanFi executable in a POSIX shell. Read month 0 and month 12 in the result. Net worth rises from $30,000 to $36,187.26.

```sh
work=$(mktemp -d)
./planfi ops example monthly-saving > "$work/monthly-saving.json"
./planfi --json ops validate-forecast < "$work/monthly-saving.json"
./planfi --json ops forecast < "$work/monthly-saving.json"
```
