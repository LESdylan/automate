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

func fixture(provider, board, id, title string) object {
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
			"first_published": "2026-01-05T08:00:00Z",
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
	key := provider + "/" + board
	job := fixture(provider, board, id, "Junior Engineer")
	if job == nil || provider == "greenhouse" && job["id"] == int64(0) {
		w.WriteHeader(400)
		return
	}
	var patch object
	if r.Method == "PUT" && (!read(r.Context(), r, &patch) || patch == nil) {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := s.boards[key]
	if r.Method == "DELETE" {
		if jobs[id] == nil {
			w.WriteHeader(404)
			return
		}
		delete(jobs, id)
	} else {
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
	}
	reply(r.Context(), w, true)
}

func (s *server) provider(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	jobs := maps.Clone(s.boards[name+"/"+r.PathValue("board")])
	s.mu.Unlock()
	if jobs == nil {
		w.WriteHeader(404)
		return
	}
	q := r.URL.Query()
	var result any
	if id := r.PathValue("id"); id != "" {
		if jobs[id] == nil {
			w.WriteHeader(404)
			return
		}
		result = jobs[id]
	} else {
		list := make([]object, 0, len(jobs))
		for _, id := range slices.Sorted(maps.Keys(jobs)) {
			job := maps.Clone(jobs[id])
			if name == "greenhouse" {
				if q.Get("content") != "true" {
					delete(job, "content")
					delete(job, "departments")
					delete(job, "offices")
				}
			}
			if name == "ashby" && q.Get("includeCompensation") != "true" {
				delete(job, "compensation")
			}
			list = append(list, job)
		}
		switch name {
		case "greenhouse":
			result = object{"jobs": list, "meta": object{"total": len(list)}}
		case "lever":
			skip, ok := page(q, "skip", 0)
			limit, valid := page(q, "limit", len(list))
			if !ok || !valid || q.Get("mode") != "json" {
				w.WriteHeader(400)
				return
			}
			list = list[min(skip, len(list)):]
			result = list[:min(limit, len(list))]
		case "ashby":
			result = object{"jobs": list}
		}
	}
	body, err := json.Marshal(result)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", tag)
	for value := range strings.SplitSeq(r.Header.Get("If-None-Match"), ",") {
		v := strings.TrimSpace(value)
		if v == "*" || strings.TrimPrefix(v, "W/") == tag {
			w.WriteHeader(304)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func page(q url.Values, key string, fallback int) (int, bool) {
	if !q.Has(key) {
		return fallback, true
	}
	n, err := strconv.Atoi(q.Get(key))
	return n, err == nil && n >= 0
}
