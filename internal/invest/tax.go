package invest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func taxCommand(args []string, out io.Writer) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if len(args) == 0 {
		return enc.Encode(specialist.TaxRulesInfo())
	}
	var pos []string
	var yearFlag string
	hasYearFlag := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--year" || arg == "-year":
			if hasYearFlag {
				return errors.New("duplicate --year flag")
			}
			if i+1 >= len(args) {
				return errors.New("missing value for --year")
			}
			yearFlag = args[i+1]
			hasYearFlag = true
			i++
		case strings.HasPrefix(arg, "--year=") || strings.HasPrefix(arg, "-year="):
			if hasYearFlag {
				return errors.New("duplicate --year flag")
			}
			yearFlag = strings.SplitN(arg, "=", 2)[1]
			hasYearFlag = true
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q", arg)
		default:
			pos = append(pos, arg)
		}
	}

	var figureName, yearArg, qualifier, incomeArg string
	if hasYearFlag {
		if len(pos) < 1 || len(pos) > 3 {
			return errors.New("usage: planfi data tax [FIGURE YEAR [QUALIFIER [INCOME]]]")
		}
		figureName = pos[0]
		yearArg = yearFlag
		if len(pos) > 1 {
			qualifier = pos[1]
		}
		if len(pos) == 3 {
			incomeArg = pos[2]
		}
	} else {
		if len(pos) < 2 || len(pos) > 4 {
			return errors.New("usage: planfi data tax [FIGURE YEAR [QUALIFIER [INCOME]]]")
		}
		figureName = pos[0]
		yearArg = pos[1]
		if len(pos) > 2 {
			qualifier = pos[2]
		}
		if len(pos) == 4 {
			incomeArg = pos[3]
		}
	}

	year, err := strconv.Atoi(yearArg)
	if err != nil {
		return errors.New("tax year must be an integer")
	}
	var income *float64
	if incomeArg != "" {
		v, err := strconv.ParseFloat(incomeArg, 64)
		if err != nil {
			return errors.New("income must be numeric")
		}
		income = &v
	}
	figure, err := specialist.TaxFigure(figureName, year, qualifier, income)
	if err != nil {
		return err
	}
	return enc.Encode(figure)
}
