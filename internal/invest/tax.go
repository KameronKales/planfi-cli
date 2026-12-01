package invest

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func taxCommand(args []string, out io.Writer) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if len(args) == 0 {
		return enc.Encode(specialist.TaxRulesInfo())
	}
	if len(args) < 2 || len(args) > 4 {
		return errors.New("usage: planfi data tax [FIGURE YEAR [QUALIFIER [INCOME]]]")
	}
	year, err := strconv.Atoi(args[1])
	if err != nil {
		return errors.New("tax year must be an integer")
	}
	var qualifier string
	var income *float64
	if len(args) > 2 {
		qualifier = args[2]
	}
	if len(args) == 4 {
		v, err := strconv.ParseFloat(args[3], 64)
		if err != nil {
			return errors.New("income must be numeric")
		}
		income = &v
	}
	figure, err := specialist.TaxFigure(args[0], year, qualifier, income)
	if err != nil {
		return err
	}
	return enc.Encode(figure)
}
