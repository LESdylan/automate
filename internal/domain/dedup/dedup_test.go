package dedup

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"reflect"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
)

func now() time.Time { return time.Unix(1700000000, 0).UTC() }

type jobSpec struct {
	id, source, external, company, title, location, canonical, hash, excerpt string
}

func mkJob(s jobSpec) jobs.Job {
	j := jobs.Job{JobID: s.id, SourceID: s.source, ExternalID: s.external, CompanyID: s.company, ContentHash: s.hash, Status: jobs.Active}
	if s.title != "" {
		j.Title = new(s.title)
	}
	if s.location != "" {
		j.Location = &[]string{s.location}
	}
	if s.canonical != "" {
		j.CanonicalURL = new(s.canonical)
	}
	if s.excerpt != "" {
		j.Excerpt = new(s.excerpt)
	}
	return j
}

func knownOf(j jobs.Job) Known {
	k := Known{JobID: j.JobID, SourceID: j.SourceID, ExternalID: j.ExternalID, Keys: KeysOf(j), ContentHash: j.ContentHash, Status: j.Status, CompanyID: j.CompanyID, FirstObservedAt: j.FirstObservedAt, ExpiredAt: j.ExpiredAt}
	if j.Title != nil {
		k.Title = *j.Title
	}
	if j.Excerpt != nil {
		k.Excerpt = *j.Excerpt
	}
	return k
}

func encoded(parts ...string) string {
	var b []byte
	for _, p := range parts {
		b = binary.AppendUvarint(b, uint64(len(p))+1)
		b = append(b, p...)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestKeys(t *testing.T) {
	j := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "senior go developer", "paris", "https://example.org/jobs", "h", "text"})
	urlSum := sha256.Sum256([]byte("https://example.org/jobs"))
	for range 2 {
		k := KeysOf(j)
		if k.URLKey != hex.EncodeToString(urlSum[:]) {
			t.Errorf("url key: %s", k.URLKey)
		}
		if k.IdentityKey != encoded("co-1", "senior go developer", "paris") {
			t.Errorf("identity key: %s", k.IdentityKey)
		}
	}
	raw := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", " Senior  Go Developer ", " Paris ", "https://example.org/jobs", "h", "text"})
	if KeysOf(raw) != KeysOf(j) {
		t.Error("normalization differs")
	}
	checkMissingKeyCases(t, j)
	checkChangedIdentityCases(t, j)
	multi := j
	multi.Location = &[]string{"paris", "france"}
	reordered := j
	reordered.Location = &[]string{"france", "paris"}
	if KeysOf(multi).IdentityKey == KeysOf(reordered).IdentityKey {
		t.Error("location order must matter")
	}
}

func checkMissingKeyCases(t *testing.T, j jobs.Job) {
	t.Helper()
	for name, edit := range map[string]func(*jobs.Job){
		"url":      func(j *jobs.Job) { j.CanonicalURL = nil },
		"title":    func(j *jobs.Job) { j.Title = nil },
		"location": func(j *jobs.Job) { j.Location = nil },
		"company":  func(j *jobs.Job) { j.CompanyID = "" },
	} {
		m := j
		edit(&m)
		k := KeysOf(m)
		if name == "url" && k.URLKey != "" {
			t.Errorf("%s: URLKey must be empty", name)
		}
		if name != "url" && k.IdentityKey != "" {
			t.Errorf("%s: IdentityKey must be empty", name)
		}
	}
}

func checkChangedIdentityCases(t *testing.T, j jobs.Job) {
	t.Helper()
	for name, edit := range map[string]func(*jobs.Job){
		"company":  func(j *jobs.Job) { j.CompanyID = "co-2" },
		"title":    func(j *jobs.Job) { j.Title = new("rust developer") },
		"location": func(j *jobs.Job) { j.Location = &[]string{"lyon"} },
	} {
		m := j
		edit(&m)
		if KeysOf(m).IdentityKey == KeysOf(j).IdentityKey {
			t.Errorf("%s: identity must differ", name)
		}
	}
}

func TestKindValues(t *testing.T) {
	for kind, want := range map[Kind]string{New: "new", Unchanged: "unchanged", Updated: "updated", Alias: "alias", Repost: "repost", Duplicate: "duplicate", Distinct: "distinct"} {
		if string(kind) != want {
			t.Errorf("kind %q want %q", kind, want)
		}
	}
}

func TestBaseline(t *testing.T) {
	cand := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "build things"})
	for _, known := range [][]Known{nil, {}} {
		if got := Classify(cand, known, now()); got != (Outcome{Kind: New}) {
			t.Errorf("baseline: %+v", got)
		}
	}
}

func TestUnchangedOrEdited(t *testing.T) {
	stored := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "build things"})
	same := stored
	if got := Classify(same, []Known{knownOf(stored)}, now()); got != (Outcome{Kind: Unchanged, Of: "j1"}) {
		t.Errorf("unchanged: %+v", got)
	}
	edited := stored
	edited.ContentHash = "h2"
	edited.Excerpt = new("build better things")
	if got := Classify(edited, []Known{knownOf(stored)}, now()); got != (Outcome{Kind: Updated, Of: "j1"}) {
		t.Errorf("updated: %+v", got)
	}
	if jobs.NewID(stored.SourceID, stored.ExternalID) != jobs.NewID(edited.SourceID, edited.ExternalID) {
		t.Error("job ID must be stable across edits")
	}
	moved := stored
	moved.CanonicalURL = new("https://example.org/2")
	if got := Classify(moved, []Known{knownOf(stored)}, now()); got.Kind != Unchanged {
		t.Errorf("layer 1 must win over URL change: %+v", got)
	}
}

func TestAggregator(t *testing.T) {
	owner := mkJob(jobSpec{"a1", "greenhouse:acme", "g1", "co-1", "go developer", "paris", "https://example.org/jobs", "h1", "build things"})
	cand := mkJob(jobSpec{"b1", "lever:acme", "l1", "co-1", "go developer", "paris", "https://example.org/jobs", "h2", "build things now"})
	if got := Classify(cand, []Known{knownOf(owner)}, now()); got != (Outcome{Kind: Alias, Of: "a1"}) {
		t.Errorf("alias: %+v", got)
	}
	second := mkJob(jobSpec{"c1", "ashby:acme", "a1", "co-1", "go developer", "paris", "https://example.org/jobs", "h3", "build things again"})
	if got := Classify(cand, []Known{knownOf(second), knownOf(owner)}, now()); got != (Outcome{Kind: Alias, Of: "a1"}) {
		t.Errorf("alias tie break: %+v", got)
	}
}

func TestRealURLDifference(t *testing.T) {
	known := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/jobs?id=1", "h1", "build things"})
	cand := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", "rust developer", "paris", "https://example.org/jobs?id=2", "h2", "build other things"})
	if got := Classify(cand, []Known{knownOf(known)}, now()); got != (Outcome{Kind: New}) {
		t.Errorf("vacancy parameter must not merge: %+v", got)
	}
}

func TestSeparateVacancies(t *testing.T) {
	known := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "identical template text"})
	cand := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", "go developer", "paris", "https://example.org/2", "h1", "identical template text"})
	if got := Classify(cand, []Known{knownOf(known)}, now()); got != (Outcome{Kind: Distinct, Of: "j1"}) {
		t.Errorf("separate vacancies: %+v", got)
	}
}

func TestRepostBoundary(t *testing.T) {
	day := 24 * time.Hour
	for _, c := range []struct {
		name   string
		age    time.Duration
		status jobs.Status
		expiry bool
		want   Kind
	}{
		{"exactly 30 days", 30 * day, jobs.Expired, true, Repost},
		{"29 days", 29 * day, jobs.Expired, true, Repost},
		{"30 days plus second", 30*day + time.Second, jobs.Expired, true, New},
		{"60 days", 60 * day, jobs.Expired, true, New},
		{"unknown expiry", 0, jobs.Expired, false, New},
		{"future expiry", -day, jobs.Expired, true, New},
		{"still active", 0, jobs.Active, false, Distinct},
	} {
		known := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "build things"})
		known.Status = c.status
		if c.expiry {
			known.ExpiredAt = new(now().Add(-c.age))
		}
		cand := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", "go developer", "paris", "https://example.org/2", "h2", "build things again"})
		got := Classify(cand, []Known{knownOf(known)}, now())
		if got.Kind != c.want || (c.want != New && got.Of != "j1") {
			t.Errorf("%s: %+v want %s", c.name, got, c.want)
		}
	}
	older := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "text"})
	older.Status, older.ExpiredAt = jobs.Expired, new(now().Add(-20*day))
	recent := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", "go developer", "paris", "https://example.org/2", "h2", "text"})
	recent.Status, recent.ExpiredAt = jobs.Expired, new(now().Add(-10*day))
	cand := mkJob(jobSpec{"j3", "lever:acme", "e3", "co-1", "go developer", "paris", "https://example.org/3", "h3", "text"})
	if got := Classify(cand, []Known{knownOf(older), knownOf(recent)}, now()); got != (Outcome{Kind: Repost, Of: "j1"}) {
		t.Errorf("lowest ID on equal observation times wins: %+v", got)
	}
	active := mkJob(jobSpec{"j0", "lever:acme", "e0", "co-1", "go developer", "paris", "https://example.org/0", "h0", "text"})
	if got := Classify(cand, []Known{knownOf(recent), knownOf(active)}, now()); got != (Outcome{Kind: Distinct, Of: "j0"}) {
		t.Errorf("active wins over expired: %+v", got)
	}
}

func TestEqualText(t *testing.T) {
	known := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "", "", "h1", "full content text"})
	cand := mkJob(jobSpec{"j2", "ashby:acme", "e2", "co-1", "go developer", "", "https://example.org/2", "h1", "full content text"})
	if got := Classify(cand, []Known{knownOf(known)}, now()); got != (Outcome{Kind: Duplicate, Of: "j1"}) {
		t.Errorf("equal text: %+v", got)
	}
	for name, edit := range map[string]func(*jobs.Job, *jobs.Job){
		"conflicting destinations": func(c, k *jobs.Job) { k.CanonicalURL = new("https://example.org/1") },
		"empty candidate text":     func(c, k *jobs.Job) { c.Excerpt = new("") },
		"empty known text":         func(c, k *jobs.Job) { k.Excerpt = new("") },
		"other company":            func(c, k *jobs.Job) { k.CompanyID = "co-2" },
		"other hash":               func(c, k *jobs.Job) { k.ContentHash = "h2" },
	} {
		k := known
		c := cand
		edit(&c, &k)
		if got := Classify(c, []Known{knownOf(k)}, now()); got.Kind == Duplicate {
			t.Errorf("%s: must not duplicate: %+v", name, got)
		}
	}
}

func TestFuzzyOnly(t *testing.T) {
	base := "t1 t2 t3 t4 t5 t6 t7 t8 t9"
	known := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", base})
	cand := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", "go developer", "lyon", "https://example.org/2", "h2", base + " t10"})
	if got := Classify(cand, []Known{knownOf(known)}, now()); got != (Outcome{Kind: New, PossibleDuplicateOf: "j1"}) {
		t.Errorf("threshold 0.9: %+v", got)
	}
	cand.Excerpt = new("t1 t2 t3 t4 t5 t6 t7 t8 t10 t11")
	if got := Classify(cand, []Known{knownOf(known)}, now()); got != (Outcome{Kind: New}) {
		t.Errorf("below threshold: %+v", got)
	}
	cand.Excerpt = new(base + " t10")
	twin := mkJob(jobSpec{"j0", "lever:acme", "e0", "co-1", "go developer", "berlin", "https://example.org/0", "h0", base})
	if got := Classify(cand, []Known{knownOf(known), knownOf(twin)}, now()); got.PossibleDuplicateOf != "j0" {
		t.Errorf("fuzzy tie break: %+v", got)
	}
	for name, edit := range map[string]func(*jobs.Job, *jobs.Job){
		"other company": func(c, k *jobs.Job) { k.CompanyID = "co-2" },
		"other title":   func(c, k *jobs.Job) { k.Title = new("rust developer") },
		"empty known":   func(c, k *jobs.Job) { k.Excerpt = new("") },
		"empty cand":    func(c, k *jobs.Job) { c.Excerpt = new("") },
	} {
		k := known
		c := cand
		edit(&c, &k)
		if got := Classify(c, []Known{knownOf(k)}, now()); got.PossibleDuplicateOf != "" {
			t.Errorf("%s: must not flag: %+v", name, got)
		}
	}
	dupKnown := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "", "", "h1", base})
	dupCand := mkJob(jobSpec{"j2", "ashby:acme", "e2", "co-1", "go developer", "", "https://example.org/2", "h1", base + " t10"})
	if got := Classify(dupCand, []Known{knownOf(dupKnown)}, now()); got.Kind != Duplicate || got.PossibleDuplicateOf != "" {
		t.Errorf("fuzzy must not alter exact layers: %+v", got)
	}
}

func TestMissingKeys(t *testing.T) {
	known := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "build things"})
	cand := mkJob(jobSpec{"j2", "lever:acme", "e2", "co-1", "go developer", "", "", "h2", "other words here"})
	if got := Classify(cand, []Known{knownOf(known)}, now()); got != (Outcome{Kind: New}) {
		t.Errorf("missing keys skip unsupported layers: %+v", got)
	}
}

func TestLayerOrder(t *testing.T) {
	owner := mkJob(jobSpec{"j1", "lever:acme", "e1", "co-1", "go developer", "paris", "https://example.org/1", "h1", "text"})
	same := owner
	if got := Classify(same, []Known{knownOf(owner)}, now()); got.Kind != Unchanged {
		t.Errorf("layer 1 over 2: %+v", got)
	}
	other := mkJob(jobSpec{"j2", "ashby:acme", "e2", "co-1", "go developer", "paris", "https://example.org/1", "h2", "text"})
	if got := Classify(other, []Known{knownOf(owner)}, now()); got.Kind != Alias {
		t.Errorf("layer 2 over 3: %+v", got)
	}
	active := mkJob(jobSpec{"j3", "lever:acme", "e3", "co-1", "go developer", "paris", "https://example.org/3", "h1", "text"})
	if got := Classify(active, []Known{knownOf(owner)}, now()); got.Kind != Distinct {
		t.Errorf("layer 3 over 4: %+v", got)
	}
}

func TestReplayAndNoMutation(t *testing.T) {
	cand := mkJob(jobSpec{"j9", "lever:acme", "e9", "co-1", "go developer", "paris", "https://example.org/9", "h9", "t1 t2 t3 t4 t5 t6 t7 t8 t9 t10"})
	known := []Known{
		knownOf(mkJob(jobSpec{"j2", "ashby:acme", "e2", "co-1", "go developer", "lyon", "https://example.org/2", "h2", "t1 t2 t3 t4 t5 t6 t7 t8 t9"})),
		knownOf(mkJob(jobSpec{"j1", "greenhouse:acme", "e1", "co-1", "go developer", "paris", "https://example.org/9", "h1", "text"})),
	}
	snapshot := append([]Known(nil), known...)
	first := Classify(cand, known, now())
	for range 5 {
		if got := Classify(cand, known, now()); got != first {
			t.Fatalf("replay differs: %+v vs %+v", got, first)
		}
	}
	if !reflect.DeepEqual(known, snapshot) {
		t.Error("Classify mutated known")
	}
	reversed := []Known{known[1], known[0]}
	if got := Classify(cand, reversed, now()); got != first {
		t.Errorf("order dependence: %+v vs %+v", got, first)
	}
}

func TestFirstObservedTieBreak(t *testing.T) {
	j := mkJob(jobSpec{"new", "s", "e", "c", "developer", "paris", "https://example.org/job", "hash", "a b c d e f g h i j"})
	keys := KeysOf(j)
	for _, tc := range []struct {
		name string
		base Known
		want Outcome
	}{
		{"provider", Known{SourceID: "s", ExternalID: "e"}, Outcome{Kind: Updated, Of: "b"}},
		{"url", Known{Keys: Keys{URLKey: keys.URLKey}}, Outcome{Kind: Alias, Of: "b"}},
		{"active", Known{Keys: Keys{IdentityKey: keys.IdentityKey}, Status: jobs.Active}, Outcome{Kind: Distinct, Of: "b"}},
		{"expired", Known{Keys: Keys{IdentityKey: keys.IdentityKey}, Status: jobs.Expired, ExpiredAt: new(now().Add(-time.Hour))}, Outcome{Kind: Repost, Of: "b"}},
		{"hash", Known{CompanyID: "c", ContentHash: "hash", Excerpt: "text"}, Outcome{Kind: Duplicate, Of: "b"}},
		{"fuzzy", Known{CompanyID: "c", Title: "developer", Excerpt: "a b c d e f g h i"}, Outcome{Kind: New, PossibleDuplicateOf: "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, c := tc.base, tc.base, tc.base
			a.JobID, b.JobID, c.JobID = "a", "b", "c"
			a.FirstObservedAt = now().Add(-2 * time.Hour)
			b.FirstObservedAt = now().Add(-3 * time.Hour)
			c.FirstObservedAt = b.FirstObservedAt
			if a.ExpiredAt != nil {
				a.ExpiredAt = new(now())
			}
			if tc.name == "fuzzy" {
				a.Excerpt = *j.Excerpt
			}
			for _, order := range [][]Known{{a, c, b}, {b, c, a}, {c, b, a}} {
				if got := Classify(j, order, now()); got != tc.want {
					t.Fatalf("got %+v, want %+v", got, tc.want)
				}
			}
		})
	}
}
