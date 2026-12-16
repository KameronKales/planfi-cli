package cli

import (
	"errors"
	"io"

	"github.com/KameronKales/planfi-cli/docs"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func runGuide(jsonMode bool, args []string, out io.Writer) error {
	var err error
	if jsonMode {
		err = docs.ShowJSON(args, out)
	} else {
		err = docs.Show(args, out)
	}
	if err != nil && (errors.Is(err, docs.ErrInvalidTopic) || errors.Is(err, docs.ErrGuideNotFound) || errors.Is(err, docs.ErrInvalidArgs)) {
		return contractjson.Invalid(err)
	}
	return err
}
