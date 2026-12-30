package sqlstore

import (
	"strings"
	"testing"
)

func TestMatchKeyReadTakesTheRowLock(t *testing.T) {
	stmts := prepareStatements(Dialect{ForUpdate: " FOR UPDATE", Rebind: RebindDollar, Greatest: "greatest"})
	if !strings.HasSuffix(stmts.matchVersion, " FOR UPDATE") {
		t.Fatalf("the match key read lost its row lock: %q", stmts.matchVersion)
	}
}
