package dedup

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/normalize"
)

const (
	repostWindow        = 30 * 24 * time.Hour
	similarityThreshold = 0.9
)

type Keys struct {
	URLKey, IdentityKey string
}

func KeysOf(j jobs.Job) Keys {
	var k Keys
	if j.CanonicalURL != nil && *j.CanonicalURL != "" {
		sum := sha256.Sum256([]byte(*j.CanonicalURL))
		k.URLKey = hex.EncodeToString(sum[:])
	}
	title := ""
	if j.Title != nil {
		title = normalize.Text(*j.Title)
	}
	location := ""
	if j.Location != nil {
		parts := make([]string, 0, len(*j.Location))
		for _, value := range *j.Location {
			if t := normalize.Text(value); t != "" {
				parts = append(parts, t)
			}
		}
		location = strings.Join(parts, ", ")
	}
	if j.CompanyID != "" && title != "" && location != "" {
		var b []byte
		for _, part := range []string{j.CompanyID, title, location} {
			b = binary.AppendUvarint(b, uint64(len(part))+1)
			b = append(b, part...)
		}
		sum := sha256.Sum256(b)
		k.IdentityKey = hex.EncodeToString(sum[:])
	}
	return k
}

type Known struct {
	JobID, SourceID, ExternalID string
	Keys                        Keys
	ContentHash                 string
	Status                      jobs.Status
	CompanyID, Title            string
	Excerpt                     string
	FirstObservedAt             time.Time
	ExpiredAt                   *time.Time
}

type Kind string

const (
	New       Kind = "new"
	Unchanged Kind = "unchanged"
	Updated   Kind = "updated"
	Alias     Kind = "alias"
	Repost    Kind = "repost"
	Duplicate Kind = "duplicate"
	Distinct  Kind = "distinct"
)

type Outcome struct {
	Kind                Kind
	Of                  string
	PossibleDuplicateOf string
}

func Classify(candidate jobs.Job, known []Known, now time.Time) Outcome {
	sorted := sortKnown(known)
	keys := KeysOf(candidate)
	if out, ok := classifyByExternalID(candidate, sorted); ok {
		return out
	}
	if out, ok := classifyByURL(candidate, keys, sorted); ok {
		return out
	}
	if out, ok := classifyByIdentity(keys, sorted, now); ok {
		return out
	}
	if out, ok := classifyByContentHash(candidate, keys, sorted); ok {
		return out
	}
	return Outcome{Kind: New, PossibleDuplicateOf: possibleDuplicate(candidate, sorted)}
}

func sortKnown(known []Known) []Known {
	sorted := append([]Known(nil), known...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if !a.FirstObservedAt.Equal(b.FirstObservedAt) {
			return a.FirstObservedAt.Before(b.FirstObservedAt)
		}
		return a.JobID < b.JobID
	})
	return sorted
}

func classifyByExternalID(candidate jobs.Job, sorted []Known) (Outcome, bool) {
	if candidate.ExternalID == "" {
		return Outcome{}, false
	}
	for _, k := range sorted {
		if k.SourceID == candidate.SourceID && k.ExternalID == candidate.ExternalID {
			if k.ContentHash == candidate.ContentHash {
				return Outcome{Kind: Unchanged, Of: k.JobID}, true
			}
			return Outcome{Kind: Updated, Of: k.JobID}, true
		}
	}
	return Outcome{}, false
}

func classifyByURL(candidate jobs.Job, keys Keys, sorted []Known) (Outcome, bool) {
	if keys.URLKey == "" {
		return Outcome{}, false
	}
	for _, k := range sorted {
		if k.SourceID != candidate.SourceID && k.Keys.URLKey == keys.URLKey {
			return Outcome{Kind: Alias, Of: k.JobID}, true
		}
	}
	return Outcome{}, false
}

func classifyByIdentity(keys Keys, sorted []Known, now time.Time) (Outcome, bool) {
	if keys.IdentityKey == "" {
		return Outcome{}, false
	}
	for _, k := range sorted {
		if k.Keys.IdentityKey != keys.IdentityKey {
			continue
		}
		if k.Status == jobs.Active {
			return Outcome{Kind: Distinct, Of: k.JobID}, true
		}
		if k.ExpiredAt != nil {
			if age := now.Sub(*k.ExpiredAt); age >= 0 && age <= repostWindow {
				return Outcome{Kind: Repost, Of: k.JobID}, true
			}
		}
	}
	return Outcome{}, false
}

func classifyByContentHash(candidate jobs.Job, keys Keys, sorted []Known) (Outcome, bool) {
	if candidate.CompanyID == "" || candidate.ContentHash == "" || candidate.Excerpt == nil || *candidate.Excerpt == "" {
		return Outcome{}, false
	}
	for _, k := range sorted {
		if k.CompanyID != candidate.CompanyID || k.ContentHash != candidate.ContentHash || k.Excerpt == "" {
			continue
		}
		if k.Status == jobs.Active && keys.URLKey != "" && k.Keys.URLKey != "" && k.Keys.URLKey != keys.URLKey {
			continue
		}
		return Outcome{Kind: Duplicate, Of: k.JobID}, true
	}
	return Outcome{}, false
}

func possibleDuplicate(candidate jobs.Job, sorted []Known) string {
	if candidate.CompanyID == "" || candidate.Title == nil || *candidate.Title == "" || candidate.Excerpt == nil {
		return ""
	}
	title := normalize.Text(*candidate.Title)
	candidateTokens := tokens(*candidate.Excerpt)
	for _, k := range sorted {
		if k.CompanyID != candidate.CompanyID || k.Title != title || k.Excerpt == "" {
			continue
		}
		if similarity(candidateTokens, tokens(k.Excerpt)) >= similarityThreshold {
			return k.JobID
		}
	}
	return ""
}

func tokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(normalize.Text(s)) {
		out[w] = true
	}
	return out
}

func similarity(a, b map[string]bool) float64 {
	intersection := 0
	for w := range a {
		if b[w] {
			intersection++
		}
	}
	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}
