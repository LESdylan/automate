package memstore_test

import (
	"testing"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) rg.Store { return memstore.New() })
}
