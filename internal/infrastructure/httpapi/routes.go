package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/LESdylan/automate/internal/application/automation"
)

const missingIdempotencyKeyMessage = "the Idempotency-Key header is required"

type operation struct {
	id      string
	method  string
	path    string
	success int
}

var operations = []operation{
	{"getHealth", "GET", "/v1/health", 200},
	{"listEvents", "GET", "/v1/events", 200},
	{"acknowledgeEvents", "POST", "/v1/events/ack", 200},
	{"listMatches", "GET", "/v1/matches", 200},
	{"listApplications", "GET", "/v1/applications", 200},
	{"recordApplicationStatus", "POST", "/v1/applications/status", 200},
	{"ingestJobs", "POST", "/v1/jobs", 200},
	{"proposeSourceCandidates", "POST", "/v1/sources/candidates", 202},
	{"getStatus", "GET", "/v1/status", 200},
	{"submitEnrichment", "POST", "/v1/enrichment", 200},
	{"requestRun", "POST", "/v1/run", 202},
}

func (a *API) buildMux() *http.ServeMux {
	handlers := map[string]http.HandlerFunc{
		"getHealth":               a.getHealth,
		"listEvents":              a.listEvents,
		"acknowledgeEvents":       a.acknowledgeEvents,
		"listMatches":             a.listMatches,
		"listApplications":        a.listApplications,
		"recordApplicationStatus": a.recordApplicationStatus,
		"ingestJobs":              a.ingestJobs,
		"proposeSourceCandidates": a.proposeSourceCandidates,
		"getStatus":               a.getStatus,
		"submitEnrichment":        a.submitEnrichment,
		"requestRun":              a.requestRun,
	}
	mux := http.NewServeMux()
	for _, op := range operations {
		mux.HandleFunc(op.method+" "+op.path, handlers[op.id])
	}
	mux.HandleFunc("/", a.fallback)
	return mux
}

func (a *API) fallback(w http.ResponseWriter, r *http.Request) {
	for _, op := range operations {
		if r.URL.Path == op.path {
			var allow []string
			for _, other := range operations {
				if other.path == op.path {
					allow = append(allow, other.method)
				}
			}
			w.Header().Set("Allow", strings.Join(allow, ", "))
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed", nil)
			return
		}
	}
	writeError(w, http.StatusNotFound, automation.CodeNotFound, "not found", nil)
}

func statusOf(code string) int {
	switch code {
	case automation.CodeInvalidRequest:
		return http.StatusBadRequest
	case automation.CodeUnauthorized:
		return http.StatusUnauthorized
	case automation.CodeForbidden:
		return http.StatusForbidden
	case automation.CodeNotFound, automation.CodeSourceNotFound:
		return http.StatusNotFound
	case automation.CodeCursorGap, automation.CodeCursorRegression, automation.CodeForbiddenTransition,
		automation.CodeLeaseBusy, automation.CodeIdempotencyConflict, automation.CodeAlreadyEnriched:
		return http.StatusConflict
	case automation.CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge
	case automation.CodeQuotaExceeded, automation.CodeRateLimited:
		return http.StatusTooManyRequests
	default:
		return http.StatusServiceUnavailable
	}
}

type errorDetail struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message, Details: details}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (a *API) fail(w http.ResponseWriter, err error) {
	var e *automation.Error
	if errors.As(err, &e) {
		status := statusOf(e.Code)
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", strconv.Itoa(a.cfg.RetryAfterSeconds))
		}
		writeError(w, status, e.Code, e.Message, e.Details)
		return
	}
	w.Header().Set("Retry-After", strconv.Itoa(a.cfg.RetryAfterSeconds))
	writeError(w, http.StatusServiceUnavailable, automation.CodeUnavailable, "the request could not be completed", nil)
}

func (a *API) respond(w http.ResponseWriter, status int, value any, err error) {
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, status, value)
}

func queryLimit(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 100, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, errors.New("limit must be an integer")
	}
	return limit, nil
}

func queryBool(r *http.Request, name string) (*bool, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil, nil
	}
	switch raw {
	case "true":
		return new(true), nil
	case "false":
		return new(false), nil
	default:
		return nil, errors.New(name + " must be true or false")
	}
}

func idempotencyKey(r *http.Request) (string, bool) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > 256 {
		return "", false
	}
	return key, true
}

func (a *API) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, "Content-Type must be application/json", nil)
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, a.cfg.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, automation.CodePayloadTooLarge, "request body exceeds the size limit", nil)
			return false
		}
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, "could not read the request body", nil)
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, "invalid JSON body", nil)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, "body must contain a single JSON value", nil)
		return false
	}
	return true
}

func (a *API) getHealth(w http.ResponseWriter, r *http.Request) {
	health, err := a.svc.Health(r.Context())
	a.respond(w, http.StatusOK, health, err)
}

func (a *API) listEvents(w http.ResponseWriter, r *http.Request) {
	limit, err := queryLimit(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, err.Error(), nil)
		return
	}
	page, err := a.svc.Events(r.Context(), r.URL.Query().Get("after"), limit)
	a.respond(w, http.StatusOK, page, err)
}

func (a *API) acknowledgeEvents(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, missingIdempotencyKeyMessage, nil)
		return
	}
	var req automation.AckRequest
	if !a.decode(w, r, &req) {
		return
	}
	result, err := a.svc.Acknowledge(r.Context(), key, req)
	a.respond(w, http.StatusOK, result, err)
}

func (a *API) listMatches(w http.ResponseWriter, r *http.Request) {
	limit, err := queryLimit(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, err.Error(), nil)
		return
	}
	query := r.URL.Query()
	page, err := a.svc.Matches(r.Context(), query.Get("user_id"), query.Get("after"), limit)
	a.respond(w, http.StatusOK, page, err)
}

func (a *API) listApplications(w http.ResponseWriter, r *http.Request) {
	limit, err := queryLimit(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, err.Error(), nil)
		return
	}
	attention, err := queryBool(r, "needs_attention")
	if err != nil {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, err.Error(), nil)
		return
	}
	query := r.URL.Query()
	page, err := a.svc.Applications(r.Context(), automation.ApplicationQuery{
		UserID: query.Get("user_id"), State: query.Get("state"), NeedsAttention: attention, After: query.Get("after"), Limit: limit,
	})
	a.respond(w, http.StatusOK, page, err)
}

func (a *API) recordApplicationStatus(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, missingIdempotencyKeyMessage, nil)
		return
	}
	var req automation.ApplicationStatusRequest
	if !a.decode(w, r, &req) {
		return
	}
	result, err := a.svc.RecordApplicationStatus(r.Context(), key, req)
	a.respond(w, http.StatusOK, result, err)
}

func (a *API) ingestJobs(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, missingIdempotencyKeyMessage, nil)
		return
	}
	var req automation.IngestRequest
	if !a.decode(w, r, &req) {
		return
	}
	result, err := a.svc.IngestJobs(r.Context(), key, req)
	a.respond(w, http.StatusOK, result, err)
}

func (a *API) proposeSourceCandidates(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, missingIdempotencyKeyMessage, nil)
		return
	}
	var req automation.SourceCandidatesRequest
	if !a.decode(w, r, &req) {
		return
	}
	result, err := a.svc.ProposeSourceCandidates(r.Context(), key, req)
	a.respond(w, http.StatusAccepted, result, err)
}

func (a *API) getStatus(w http.ResponseWriter, r *http.Request) {
	report, err := a.svc.Status(r.Context())
	a.respond(w, http.StatusOK, report, err)
}

func (a *API) submitEnrichment(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, missingIdempotencyKeyMessage, nil)
		return
	}
	var req automation.EnrichmentRequest
	if !a.decode(w, r, &req) {
		return
	}
	result, err := a.svc.SubmitEnrichment(r.Context(), key, req)
	a.respond(w, http.StatusOK, result, err)
}

func (a *API) requestRun(w http.ResponseWriter, r *http.Request) {
	key, ok := idempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, automation.CodeInvalidRequest, missingIdempotencyKeyMessage, nil)
		return
	}
	var req automation.RunRequest
	if !a.decode(w, r, &req) {
		return
	}
	result, err := a.svc.RequestRun(r.Context(), key, req)
	a.respond(w, http.StatusAccepted, result, err)
}
