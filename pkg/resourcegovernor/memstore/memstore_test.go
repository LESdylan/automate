package memstore_test

import (
	"testing"

	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) rg.Store { return memstore.New() })
}
