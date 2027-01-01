package runtime

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func enqueueTelegramUpdate(t *testing.T, base string, updateID int64, userID int64, text string) {
	t.Helper()
	body := fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"from":{"id":%d},"chat":{"id":%d},"text":%q}}`,
		updateID, updateID, userID, userID, text)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/_mock/updates", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue update: status %d", resp.StatusCode)
	}
}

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

	enqueueTelegramUpdate(t, srv.URL, 1, 1001, "/keys titles add QA Automation Engineer")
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
