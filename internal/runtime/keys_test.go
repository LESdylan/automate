package runtime

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func TestSearchKeysReevaluatesUnchangedBoard(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	c.Candidate.Titles = []string{"Backend Engineer"}
	c.Candidate.AcceptedSeniorityLevels = []string{"junior"}
	r := newWiredRuntime(t, c)

	runCompletedTick(t, r)
	assertBaselineSilent(t, r, srv.URL)

	publishTitledJob(t, srv.URL, "3", "Junior QA Automation Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runCompletedTick(t, r)
	if got := len(mockSentMessages(t, srv.URL)); got != 0 {
		t.Fatalf("rejected job sent %d messages, want 0", got)
	}

	enqueueUpdate(t, srv.URL, 1, "/keys titles add QA Automation Engineer")
	runCompletedTick(t, r)
	runCompletedTick(t, r)

	messages := mockSentMessages(t, srv.URL)
	var alerts int
	for _, m := range messages {
		if strings.Contains(strings.ToLower(fmt.Sprint(m["text"])), "junior qa automation engineer") {
			alerts++
		}
	}
	if alerts != 1 {
		t.Fatalf("alerts for newly matched job = %d, want 1 (messages=%+v)", alerts, messages)
	}
}
