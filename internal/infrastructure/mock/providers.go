package mock

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

func fixture(provider, board, id, title, published string) object {
	link := "https://orbit.example/jobs/" + url.PathEscape(board) + "/" + url.PathEscape(id)
	description := "Build navigation tools for Orbit Workshop."
	switch provider {
	case "greenhouse":
		n, _ := strconv.ParseInt(id, 10, 64)
		return object{
			"id":              n,
			"internal_job_id": n,
			"title":           title,
			"updated_at":      nil,
			"requisition_id":  nil,
			"location":        object{"name": "Remote"},
			"absolute_url":    link,
			"language":        "en",
			"metadata":        []object{},
			"content":         description,
			"departments":     []object{{"name": "Engineering"}},
			"offices":         []object{},
			"first_published": published,
		}
	case "lever":
		return object{
			"id":   id,
			"text": title,
			"categories": object{
				"allLocations": []string{"Remote"},
				"location":     "Remote",
				"commitment":   "Regular Full Time (Salary)",
				"department":   "Engineering",
				"team":         "Platform",
			},
			"country":          "US",
			"salaryRange":      object{"currency": "USD", "interval": "per-year-salary", "min": 90000, "max": 120000},
			"descriptionPlain": description,
			"description":      description,
			"lists":            []object{{"text": "What you will do", "content": "<ul><li>Build navigation tools.</li></ul>"}},
			"additionalPlain":  "Orbit Workshop welcomes every applicant.",
			"hostedUrl":        link,
			"applyUrl":         link + "/apply",
			"workplaceType":    "remote",
		}
	case "ashby":
		return object{
			"title":              title,
			"location":           "Remote",
			"secondaryLocations": []object{{"location": "Lyon, France", "address": nil}},
			"department":         "Engineering",
			"team":               "Platform",
			"isListed":           true,
			"isRemote":           true,
			"workplaceType":      "Remote",
			"descriptionHtml":    description,
			"descriptionPlain":   description,
			"publishedAt":        nil,
			"employmentType":     "FullTime",
			"address":            nil,
			"jobUrl":             link,
			"applyUrl":           link + "/apply",
			"compensation": object{
				"summaryComponents": []object{
					{"compensationType": "Salary", "currencyCode": "EUR", "interval": "1 YEAR", "minValue": 70000, "maxValue": 95000},
					{"compensationType": "Bonus", "currencyCode": "EUR", "interval": "1 YEAR", "minValue": nil, "maxValue": nil},
				},
			},
		}
	}
	return nil
}

func (s *server) change(w http.ResponseWriter, r *http.Request) {
	provider, board, id := r.PathValue("provider"), r.PathValue("board"), r.PathValue("id")
	job := fixture(provider, board, id, "Junior Engineer", s.published)
	if job == nil || provider == "greenhouse" && job["id"] == int64(0) {
		w.WriteHeader(400)
		return
	}
	var patch object
	if r.Method == "PUT" && (!read(r.Context(), r, &patch) || patch == nil) {
		w.WriteHeader(400)
		return
	}
	if status := s.applyChange(r.Method, provider, provider+"/"+board, id, job, patch); status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	reply(r.Context(), w, true)
}

func (s *server) applyChange(method, provider, key, id string, job, patch object) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := s.boards[key]
	if method == "DELETE" {
		if jobs[id] == nil {
			return http.StatusNotFound
		}
		delete(jobs, id)
		return http.StatusOK
	}
	if jobs == nil {
		jobs = make(map[string]object)
		s.boards[key] = jobs
	}
	if jobs[id] != nil {
		job = maps.Clone(jobs[id])
	}
	if provider != "ashby" {
		delete(patch, "id")
	}
	maps.Copy(job, patch)
	jobs[id] = job
	return http.StatusOK
}

func (s *server) provider(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	jobs := maps.Clone(s.boards[name+"/"+r.PathValue("board")])
	s.mu.Unlock()
	if jobs == nil {
		w.WriteHeader(404)
		return
	}
	result, status := providerResult(jobs, name, r.PathValue("id"), r.URL.Query())
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	body, err := json.Marshal(result)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", tag)
	if matchesETag(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(304)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func providerResult(jobs map[string]object, name, id string, q url.Values) (any, int) {
	if id != "" {
		if jobs[id] == nil {
			return nil, http.StatusNotFound
		}
		return jobs[id], http.StatusOK
	}
	list := providerList(jobs, name, q)
	switch name {
	case "greenhouse":
		return object{"jobs": list, "meta": object{"total": len(list)}}, http.StatusOK
	case "lever":
		skip, ok := page(q, "skip", 0)
		limit, valid := page(q, "limit", len(list))
		if !ok || !valid || q.Get("mode") != "json" {
			return nil, http.StatusBadRequest
		}
		list = list[min(skip, len(list)):]
		return list[:min(limit, len(list))], http.StatusOK
	case "ashby":
		return object{"jobs": list}, http.StatusOK
	}
	return nil, http.StatusOK
}

func providerList(jobs map[string]object, name string, q url.Values) []object {
	list := make([]object, 0, len(jobs))
	for _, id := range slices.Sorted(maps.Keys(jobs)) {
		job := maps.Clone(jobs[id])
		if name == "greenhouse" && q.Get("content") != "true" {
			delete(job, "content")
			delete(job, "departments")
			delete(job, "offices")
		}
		if name == "ashby" && q.Get("includeCompensation") != "true" {
			delete(job, "compensation")
		}
		list = append(list, job)
	}
	return list
}

func matchesETag(header, tag string) bool {
	for value := range strings.SplitSeq(header, ",") {
		v := strings.TrimSpace(value)
		if v == "*" || strings.TrimPrefix(v, "W/") == tag {
			return true
		}
	}
	return false
}

func page(q url.Values, key string, fallback int) (int, bool) {
	if !q.Has(key) {
		return fallback, true
	}
	n, err := strconv.Atoi(q.Get(key))
	return n, err == nil && n >= 0
}
