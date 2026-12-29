package mock

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func request(t *testing.T, h http.Handler, method, path, body, tag string, code int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.Header.Set("If-None-Match", tag)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code {
		t.Fatalf("%s %d %.150s", path, w.Code, w.Body.String())
	}
	return w
}

func TestProviders(t *testing.T) {
	h := New()
	for _, tc := range []struct{ path, want, absent string }{
		{"/v1/boards/orbit/jobs?content=true", "departments", "publishedAt"},
		{"/v1/boards/orbit/jobs?content=true", "first_published", "publishedAt"},
		{"/v1/boards/orbit/jobs", "absolute_url", "content"},
		{"/v1/boards/orbit/jobs/1", "first_published", "jobs\":["},
		{"/v0/postings/orbit?mode=json&skip=1&limit=1", "hostedUrl", "publishedAt"},
		{"/posting-api/job-board/orbit?includeCompensation=true", "compensation", `"id"`},
	} {
		w := request(t, h, "GET", tc.path, "", "", 200)
		tag := w.Header().Get("ETag")
		s := w.Body.String()
		if !json.Valid(w.Body.Bytes()) || tag == "" || !strings.Contains(s, tc.want) || strings.Contains(s, tc.absent) {
			t.Fatal(s)
		}
		request(t, h, "GET", tc.path, "", tag, 304)
	}
	for i, path := range []string{"?mode=json&limit=1", "?mode=json&skip=1&limit=1", "?mode=json&skip=2"} {
		var jobs []map[string]any
		w := request(t, h, "GET", "/v0/postings/orbit"+path, "", "", 200)
		if json.Unmarshal(w.Body.Bytes(), &jobs) != nil || len(jobs) != min(1, 2-i) || i < 2 && jobs[0]["id"] != string(rune('1'+i)) {
			t.Fatal(w.Body.String())
		}
	}
}

func TestControl(t *testing.T) {
	h := New()
	path := "/_mock/jobs/greenhouse/orbit/3"
	tag := ""
	for _, title := range []string{"Junior", "Senior"} {
		request(t, h, "PUT", path, `{"title":"`+title+`"}`, "", 200)
		w := request(t, h, "GET", "/v1/boards/orbit/jobs/3", "", tag, 200)
		tag = w.Header().Get("ETag")
		if tag == "" || !strings.Contains(w.Body.String(), title) {
			t.Fatal(title)
		}
	}
	request(t, h, "DELETE", path, "", "", 200)
	request(t, h, "GET", "/v1/boards/orbit/jobs/3", "", "", 404)
	request(t, h, "POST", "/_mock/failures", `{"path":"/v1/boards/orbit/jobs","status":429,"retry_after":"9"}`, "", 200)
	if request(t, h, "GET", "/v1/boards/orbit/jobs", "", "", 429).Header().Get("Retry-After") != "9" {
		t.Fatal("retry")
	}
	request(t, h, "POST", "/_mock/failures", `{"path":"/v1/boards/orbit/jobs","oversized":true}`, "", 200)
	if request(t, h, "GET", "/v1/boards/orbit/jobs", "", "", 200).Body.Len() <= 8<<20 {
		t.Fatal("size")
	}
	request(t, h, "POST", "/_mock/failures", `{"path":"/v1/boards/orbit/jobs","delay":"1ms"}`, "", 200)
	start := time.Now()
	request(t, h, "GET", "/v1/boards/orbit/jobs", "", "", 200)
	if time.Since(start) < time.Millisecond {
		t.Fatal("missing delay")
	}
}

func TestTelegram(t *testing.T) {
	h := New()
	for _, id := range []string{"7", "8"} {
		request(t, h, "POST", "/_mock/updates", `{"update_id":`+id+`}`, "", 200)
	}
	for _, tc := range []struct{ body, want string }{
		{"{}", `[{"update_id":7},{"update_id":8}]`}, {`{"limit":1}`, `[{"update_id":7}]`}, {`{"offset":8}`, `[{"update_id":8}]`}, {"{}", `[{"update_id":8}]`}, {`{"offset":9}`, "[]"},
	} {
		s := request(t, h, "POST", "/botabc/getUpdates", tc.body, "", 200).Body.String()
		if !strings.Contains(s, tc.want) || !strings.Contains(s, `"ok":true`) {
			t.Fatal(s)
		}
	}
	for _, tc := range []struct{ method, body, want string }{{"sendMessage", `{"chat_id":3,"text":"hello"}`, "message_id"}, {"answerCallbackQuery", `{"callback_query_id":"test"}`, `"result":true`}} {
		if !strings.Contains(request(t, h, "POST", "/botabc/"+tc.method, tc.body, "", 200).Body.String(), tc.want) {
			t.Fatal(tc)
		}
	}
	s := request(t, h, "GET", "/_mock/sent", "", "", 200).Body.String()
	if !strings.Contains(s, "hello") || !strings.Contains(s, "callback_query_id") || strings.Contains(s, "abc") {
		t.Fatal(s)
	}
}

func TestTelegramWebhook(t *testing.T) {
	h := New()
	request(t, h, "POST", "/botabc/setWebhook", `{"url":"https://bot.example.org/hook","secret_token":"s"}`, "", 200)
	request(t, h, "POST", "/botabc/setWebhook", `{}`, "", 400)
	if s := request(t, h, "POST", "/botabc/getWebhookInfo", "{}", "", 200).Body.String(); !strings.Contains(s, "https://bot.example.org/hook") {
		t.Fatal(s)
	}
	request(t, h, "POST", "/botabc/deleteWebhook", "{}", "", 200)
	if s := request(t, h, "POST", "/botabc/getWebhookInfo", "{}", "", 200).Body.String(); !strings.Contains(s, `"url":""`) {
		t.Fatal(s)
	}
	if s := request(t, h, "GET", "/_mock/sent", "", "", 200).Body.String(); !strings.Contains(s, "setWebhook") || !strings.Contains(s, "deleteWebhook") {
		t.Fatal(s)
	}
	if s := request(t, h, "GET", "/_mock/calls", "", "", 200).Body.String(); strings.TrimSpace(s) != `{"deleteWebhook":1,"getWebhookInfo":2,"setWebhook":2}` {
		t.Fatal(s)
	}
}
