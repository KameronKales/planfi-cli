package memory_test

import (
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/household/storetest"
)

func TestStore(t *testing.T) { s := memory.New(); defer s.Close(); storetest.Run(t, s) }
