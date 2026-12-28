// Package osv provides a minimal OSV.dev query client for the one question the
// analysis pipeline asks it: which advisories exist for a package, in a shape
// the domain can classify.
//
// The client decodes and sanitises records. The domain decides which markers
// cover the package or its selected release in analysis.ClassifyUnmaintainedForRelease.
// See ADR-0025 and ADR-0041.
//
// DDD Layer: Infrastructure
// Responsibility: External HTTP calls to https://api.osv.dev/v1/query,
// mapping the OSV wire format onto analysis.AdvisoryRecord.
package osv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	"github.com/future-architect/uzomuzo-oss/internal/common/ttlcache"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/httpclient"
	gocvss40 "github.com/pandatix/go-cvss/40"
)

// osvUserAgent identifies uzomuzo to OSV.dev.
const osvUserAgent = "uzomuzo-osv-client/1.0 (+https://github.com/future-architect/uzomuzo-oss)"

// maxJSONResponseSize caps one OSV query response page (4 MB). A widely-used
// package's page of advisories is typically well under 1 MB.
const maxJSONResponseSize = 4 << 20

// maxPages bounds the next_page_token walk. Exhausting it is an error, never an
// empty answer: a package whose advisories did not fit is unknown, not clean.
const maxPages = 10

// advisoryReferenceType is the OSV reference type naming the advisory's own
// page. RustSec records it as the rustsec.org advisory URL; the type is read
// rather than the host pattern assumed, so a different curator still resolves.
const advisoryReferenceType = "ADVISORY"

// Client queries OSV.dev for a package's advisories.
type Client struct {
	http    *httpclient.Client
	baseURL string
	cache   ttlcache.Cache[cachedAnswer]
	// batchHTTP sends /v1/querybatch without retries: the batch is an
	// optimisation, and a retried timeout would only delay the fallback.
	batchHTTP *httpclient.Client
	// storeMu serialises the ticket counter and every write to cache, so that
	// "compare tickets, then store" is one step.
	storeMu sync.Mutex
	// lastTicket numbers requests in the order they are sent. Guarded by storeMu.
	lastTicket uint64
	// ttlTicket is lastTicket at the last SetCacheTTL. An answer to a request
	// numbered at or below it is not stored. Guarded by storeMu.
	ttlTicket uint64
	// vulnCache holds /v1/vulns/{id} answers keyed by advisory ID: an advisory
	// record does not depend on which package asked for it. It follows the
	// same TTL as cache, so a long-lived client sees a later withdrawal or a
	// record OSV publishes after a 404.
	vulnCache ttlcache.Cache[vulnAnswer]
	// vulnGen counts SetCacheTTL calls. GetVuln stores an answer only if no
	// call happened while it was in flight, so a reset is never undone by a
	// request sent before it. Guarded by storeMu.
	vulnGen uint64
}

// vulnAnswer is one cached /v1/vulns/{id} answer, reduced to the fields
// GetVuln callers read. found is false for a 404.
type vulnAnswer struct {
	rec   domain.AdvisoryRecord
	found bool
}

// cachedAnswer is one stored OSV answer for a package, numbered by the request
// that produced it. needsQuery marks a querybatch result that named an
// advisory: the records must come from /v1/query, and until they do no
// "no advisory" answer may be stored for the package. See replaces.
type cachedAnswer struct {
	recs       []domain.AdvisoryRecord
	ticket     uint64
	needsQuery bool
	fromBatch  bool
}

// noRetry is the retry policy for the querybatch prime.
var noRetry = httpclient.RetryConfig{}

// NewClient returns an OSV.dev client with sensible HTTP defaults.
func NewClient() *Client {
	return newClient(5 * time.Second)
}

// newClient takes the per-request timeout of /v1/query so tests can shorten it.
func newClient(queryTimeout time.Duration) *Client {
	c := &Client{
		http: httpclient.NewClient(&http.Client{Timeout: queryTimeout}, httpclient.RegistryRetryConfig()),
		// No http.Client timeout here: batchTimeout bounds the batch through its
		// context. Sharing the /v1/query client would cut a batch off at that
		// client's shorter timeout, below OSV.dev's stated querybatch latency.
		batchHTTP: httpclient.NewClient(&http.Client{}, noRetry),
		baseURL:   "https://api.osv.dev",
	}
	c.SetCacheTTL(10 * time.Minute)
	return c
}

// SetHTTPClient overrides the underlying http.Client (tests).
func (c *Client) SetHTTPClient(h *http.Client) {
	if h == nil {
		return
	}
	c.http = httpclient.NewClient(h, httpclient.RegistryRetryConfig())
	c.batchHTTP = httpclient.NewClient(h, noRetry)
}

// SetBaseURL overrides the base host (tests).
func (c *Client) SetBaseURL(u string) { c.baseURL = strings.TrimRight(u, "/") }

// SetCacheTTL sets the in-memory cache TTL (<=0 disables caching).
func (c *Client) SetCacheTTL(d time.Duration) {
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	// Advisories found while caching was off were never stored, so an older
	// clean answer must not come back when caching is turned on again.
	c.cache.Clear()
	c.cache.SetTTL(d)
	c.vulnCache.Clear()
	c.vulnCache.SetTTL(d)
	c.vulnGen++
	c.ttlTicket = c.lastTicket
}

// nextTicket numbers a request about to be sent, and the time it is sent.
func (c *Client) nextTicket() (uint64, time.Time) {
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	c.lastTicket++
	return c.lastTicket, time.Now()
}

// storeAnswer caches ans for key unless replaces refuses it, or its request
// predates the last SetCacheTTL. The entry's lifetime is counted from asked,
// the time the request was sent.
func (c *Client) storeAnswer(key string, ans cachedAnswer, asked time.Time, fromBatch bool) bool {
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	if ans.ticket <= c.ttlTicket {
		return false
	}
	ans.fromBatch = fromBatch
	if old, has := c.cache.Get(key); has && !replaces(ans, old) {
		return false
	}
	c.cache.SetAt(key, ans, asked)
	return true
}

// replaces decides whether ans may overwrite the cached old for one package.
//
// The rule is "an answer naming an advisory is never replaced by one that
// does not", because request order cannot tell which of two overlapping
// answers is current: a ticket is taken before the request is built, so it
// does not prove which request reached OSV.dev first. The cost: when an
// advisory is withdrawn (OSV.dev then leaves it out of query answers) or its
// affected list drops the package, the cached records keep reporting it until
// the entry expires. That errs toward reporting an advisory, never toward
// hiding one, and a new process starts with an empty cache.
func replaces(ans, old cachedAnswer) bool {
	oldHasRecords := !old.needsQuery && len(old.recs) > 0
	switch {
	case oldHasRecords:
		// Only newer query records refresh query records.
		return !ans.needsQuery && len(ans.recs) > 0 && ans.ticket > old.ticket
	case ans.needsQuery:
		// A batch named an advisory: the package must get its own query. An older
		// mark must not lower a newer mark's ticket: an empty query sent between
		// the two could then clear it.
		return !old.needsQuery || ans.ticket > old.ticket
	case ans.fromBatch:
		// A batch "no advisory" only refreshes another empty answer, and never
		// clears a needs-query mark.
		return !old.needsQuery
	case old.needsQuery && len(ans.recs) == 0:
		// An empty query clears a mark only if it was asked after the batch
		// that set it; an older one may predate the advisory. Kept, the mark
		// sends the next lookup to a fresh query.
		return ans.ticket > old.ticket
	default:
		// Query records settle a mark; a query answer refreshes an empty one.
		return true
	}
}

// QueryPackage returns every advisory OSV.dev holds for one package, reduced to
// the fields the domain classifies.
//
// An error means unknown, never "no advisories": callers must not read a failed
// lookup as a clean package. A successful lookup that found nothing returns an
// empty slice and a nil error, and is cached as such — most packages have no
// advisories, and re-asking for each of them would dominate a batch.
func (c *Client) QueryPackage(ctx context.Context, ecosystem, name string) ([]domain.AdvisoryRecord, error) {
	eco := strings.TrimSpace(ecosystem)
	n := strings.TrimSpace(name)
	if eco == "" || n == "" {
		return nil, nil
	}
	// The key keeps the exact spelling: api.osv.dev matches crates.io names
	// case-sensitively, so a folded key would serve one package's advisories
	// for another's name.
	key := eco + "/" + n
	if ans, ok := c.cache.Get(key); ok && !ans.needsQuery {
		slog.Debug("osv_cache_hit", "ecosystem", eco, "name", n)
		return ans.recs, nil
	}

	ticket, started := c.nextTicket()
	var out []domain.AdvisoryRecord
	seenTokens := map[string]bool{}
	pageToken := ""
	for page := 0; page < maxPages; page++ {
		resp, err := c.queryPage(ctx, eco, n, pageToken)
		if err != nil {
			return nil, err
		}
		for i := range resp.Vulns {
			rec, ok := toRecord(&resp.Vulns[i])
			if !ok {
				// A vuln carrying no ID is not an advisory we can attribute.
				continue
			}
			out = append(out, rec)
		}
		next := strings.TrimSpace(resp.NextPageToken)
		if next == "" {
			stored := c.storeAnswer(key, cachedAnswer{recs: out, ticket: ticket}, started, false)
			if !stored && len(out) == 0 {
				// An overlapping request may have seen an advisory: use its
				// records, or ask again when only a batch named one.
				if ans, ok := c.cache.Get(key); ok {
					if ans.needsQuery {
						return c.QueryPackage(ctx, eco, n)
					}
					return ans.recs, nil
				}
			}
			return out, nil
		}
		// A repeated token means the server is not advancing. Continuing would
		// loop until the page cap and then report a partial walk anyway.
		if seenTokens[next] {
			return nil, fmt.Errorf("osv query for %s/%s repeated a page token", eco, n)
		}
		seenTokens[next] = true
		pageToken = next
	}
	return nil, fmt.Errorf("osv query for %s/%s exceeded %d pages", eco, n, maxPages)
}

// queryPage issues one POST against the query endpoint.
func (c *Client) queryPage(ctx context.Context, ecosystem, name, pageToken string) (*queryResponse, error) {
	body, err := json.Marshal(queryRequest{
		Package:   queryPackageRef{Name: name, Ecosystem: ecosystem},
		PageToken: pageToken,
	})
	if err != nil {
		return nil, fmt.Errorf("osv query body encode failed: %w", err)
	}
	apiURL := c.resolvedBaseURL() + "/v1/query"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("osv query request build failed: %w", err)
	}
	req.Header.Set("User-Agent", osvUserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("osv query http failed: %w", err)
	}
	// best-effort cleanup; the body is fully read below and any close error
	// would only mask the decode error this function returns.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("osv query http status %d", resp.StatusCode)
	}

	// Read one byte past the cap so an oversized body is detected rather than
	// silently truncated: a truncated body can still decode as a valid JSON
	// prefix, which would under-report advisories without any error.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("osv query read failed: %w", err)
	}
	if len(raw) > maxJSONResponseSize {
		return nil, fmt.Errorf("osv query response exceeded %d bytes", maxJSONResponseSize)
	}
	// A top-level `null` or a JSON scalar decodes into a zero queryResponse
	// without error, which would be cached as "this package has no advisories".
	// Only an object is an answer.
	if trimmed := bytes.TrimLeft(raw, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("osv query response was not a JSON object")
	}
	// The struct decode below folds key case, lets a repeated key replace the
	// first and turns null into an empty value, so such a body could read as
	// fewer advisories than OSV.dev sent ({"vulns":null}, {"id":null}, a range
	// key spelled "TYPE"). It is an error, not an answer. A package with no
	// advisories answers `{}`, so an absent vulns field stays a clean answer.
	if err := checkUnambiguousKeys(raw); err != nil {
		return nil, fmt.Errorf("osv query decode failed: %w", err)
	}
	var out queryResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("osv query decode failed: %w", err)
	}
	return &out, nil
}

// readField is one key this package reads from a /v1/query body. nonNull marks
// the keys whose null value would silently drop an advisory or a match (a
// record without its ID, a range without its events, an unmaintained marker
// turned into an empty string).
type readField struct {
	name    string
	nonNull bool
}

// readFields lists every key queryPage and the range checks read, by parent
// path (canonical key names joined by "/", arrays transparent) and folded key.
// Only these keys are held to exact spelling, uniqueness and the null rule:
// the OSV schema leaves database_specific and ecosystem_specific contents
// open, so a key there that this package does not read must not fail a lookup.
var readFields = func() map[string]readField {
	byParent := map[string][]readField{
		"":                             {{"vulns", true}, {"next_page_token", false}},
		"vulns":                        {{"id", true}, {"aliases", false}, {"summary", false}, {"published", true}, {"withdrawn", false}, {"references", false}, {"database_specific", true}, {"affected", true}},
		"vulns/references":             {{"type", false}, {"url", false}},
		"vulns/database_specific":      {{"cwe_ids", true}},
		"vulns/affected":               {{"package", true}, {"ranges", true}, {"versions", true}, {"database_specific", true}},
		"vulns/affected/package":       {{"name", true}, {"ecosystem", true}},
		"vulns/affected/ranges":        {{"type", true}, {"events", true}},
		"vulns/affected/ranges/events": {{"introduced", true}, {"fixed", true}, {"last_affected", true}, {"limit", true}},
		// RustSec sends "informational": null on every advisory that is not
		// informational (RUSTSEC-2022-0042 does), so null here means "no marker".
		"vulns/affected/database_specific": {{"informational", false}},
	}
	out := map[string]readField{}
	for parent, fields := range byParent {
		for _, f := range fields {
			out[parent+"\x00"+foldKey(f.name)] = f
		}
	}
	return out
}()

// checkUnambiguousKeys fails when the JSON document could decode to less than
// OSV.dev sent. For each key in readFields, that is when its object holds it
// twice or under two spellings encoding/json would fold together (the Kelvin
// sign and the long s included), when it is spelled other than exactly (the
// struct decode would accept it, the exact-key range checks would not), or
// when a nonNull key is null. Keys this package does not read are not checked.
// It walks tokens rather than decoding, so its cost is linear in the body size.
func checkUnambiguousKeys(raw []byte) error {
	type frame struct {
		object    bool
		expectKey bool
		path      string
		unread    bool // inside a value this package does not read: no checks
		seen      map[string]bool
		lastKey   string
		lastField *readField
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var stack []*frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read JSON token: %w", err)
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if key, isKey := tok.(string); isKey && top != nil && top.object && top.expectKey {
			top.expectKey = false
			top.lastKey = key
			top.lastField = nil
			if top.unread {
				continue
			}
			folded := foldKey(key)
			f, read := readFields[top.path+"\x00"+folded]
			if !read {
				continue
			}
			if key != f.name {
				return fmt.Errorf("object key %q is a variant spelling of %q", key, f.name)
			}
			if top.seen[folded] {
				return fmt.Errorf("object key %q is repeated", key)
			}
			top.seen[folded] = true
			top.lastField = &f
			continue
		}
		if tok == nil && top != nil && top.object && top.lastField != nil && top.lastField.nonNull {
			return fmt.Errorf("object key %q is null", top.lastKey)
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			// The child's path is built from readFields names only, never from
			// raw keys, so a key such as "vulns/affected" cannot pose as a path.
			child := &frame{object: tok == json.Delim('{'), expectKey: tok == json.Delim('{'), seen: map[string]bool{}}
			switch {
			case top == nil:
			case top.unread || (top.object && top.lastField == nil):
				child.unread = true
			case top.object:
				child.path = strings.TrimPrefix(top.path+"/"+top.lastField.name, "/")
			default:
				child.path = top.path // array elements share the array's path
			}
			stack = append(stack, child)
			continue
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
		// A value (scalar, or a container just closed) ends a key/value pair.
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].expectKey = true
		}
	}
}

// checkUnambiguousByIDKeys checks only the top-level identity and withdrawal
// fields used to confirm a by-ID retraction. Package queries keep their
// existing broader key checks. See ADR-0036.
func checkUnambiguousByIDKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("by-ID response is not a JSON object")
	}
	seen := make(map[string]bool, 2)
	watched := map[string]string{foldKey("id"): "id", foldKey("withdrawn"): "withdrawn"}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("read by-ID key: %w", err)
		}
		key, ok := tok.(string)
		if !ok {
			return fmt.Errorf("by-ID object has a non-string key")
		}
		folded := foldKey(key)
		expected, watchedKey := watched[folded]
		if watchedKey {
			if key != expected {
				return fmt.Errorf("object key %q is a variant spelling of %q", key, expected)
			}
			if seen[folded] {
				return fmt.Errorf("object key %q is repeated", key)
			}
			seen[folded] = true
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return fmt.Errorf("read by-ID value: %w", err)
		}
		if expected == "withdrawn" {
			var timestamp *string
			if err := json.Unmarshal(value, &timestamp); err != nil {
				return errors.New("invalid withdrawn timestamp")
			}
			if timestamp == nil || *timestamp == "" {
				continue
			}
			if _, err := time.Parse(time.RFC3339, *timestamp); err != nil {
				return fmt.Errorf("invalid withdrawn timestamp: %w", err)
			}
		}
	}
	return nil
}

// foldKey maps s to one representative of its case-folding class, so two keys
// share a result exactly when strings.EqualFold reports them equal.
func foldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		low := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < low {
				low = f
			}
		}
		b.WriteRune(low)
	}
	return b.String()
}

func (c *Client) resolvedBaseURL() string {
	if c.baseURL != "" {
		return c.baseURL
	}
	return "https://api.osv.dev"
}

// --- OSV wire format. Every JSON tag in this package lives here. ---

type queryPackageRef struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem"`
}

type queryRequest struct {
	Package   queryPackageRef `json:"package"`
	PageToken string          `json:"page_token,omitempty"`
}

type queryResponse struct {
	Vulns         []wireVuln `json:"vulns"`
	NextPageToken string     `json:"next_page_token"`
}

type batchRequest struct {
	Queries []queryRequest `json:"queries"`
}

type wireVuln struct {
	ID string `json:"id"`
	// RawMessage keeps malformed severity data from breaking package queries.
	Severity         json.RawMessage `json:"severity"`
	Aliases          []string        `json:"aliases"`
	Summary          string          `json:"summary"`
	DatabaseSpecific struct {
		CWEIDs []string `json:"cwe_ids"`
		// Severity is the curator's reviewed rating (GitHub: LOW, MODERATE,
		// HIGH, CRITICAL). Absent for RustSec. ratingString, because this
		// struct also decodes the query and querybatch answers: a database
		// putting an object here must not fail the malicious check.
		Severity ratingString `json:"severity"`
	} `json:"database_specific"`
	// Published is RFC3339. An unparseable or absent value leaves the record's
	// Published zero, which the domain treats as a non-match.
	Published string `json:"published"`
	// Withdrawn is a timestamp, not a flag: its presence is the retraction.
	Withdrawn  string          `json:"withdrawn"`
	References []wireReference `json:"references"`
	Affected   []wireAffected  `json:"affected"`
}

// scoreCVSS4 distinguishes missing severity from a present but unusable vector. Each
// severity entry is read with strictFields, so a duplicate or variant-spelled
// "type" or "score" key supplies no score. A null severity element, or a
// non-V4 element whose score is not a string, also makes the v4 score unknown:
// this deliberately fails toward "unknown" rather than skipping the entry and
// scoring the remaining V4 vector. See ADR-0037.
func scoreCVSS4(raw json.RawMessage) (scoreValue float64, known, empty bool) {
	var entries []json.RawMessage
	if len(raw) != 0 && json.Unmarshal(raw, &entries) != nil {
		return 0, false, false
	}
	if len(entries) == 0 {
		return 0, false, true
	}
	var vector string
	for _, entry := range entries {
		fields, err := strictFields(entry, "type", "score")
		if err != nil {
			return 0, false, false
		}
		typ, okType := optionalString(fields["type"])
		score, okScore := optionalString(fields["score"])
		if !okType || !okScore {
			return 0, false, false
		}
		if typ != "CVSS_V4" {
			continue
		}
		if vector != "" || score == "" {
			return 0, false, false
		}
		vector = score
	}
	if vector == "" {
		return 0, false, false
	}
	parsed, err := gocvss40.ParseVector(vector)
	if err != nil {
		return 0, false, false
	}
	score := parsed.Score()
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 10 {
		return 0, false, false
	}
	return score, true, false
}

// optionalString decodes an absent or null value as empty, as a struct field would.
func optionalString(raw json.RawMessage) (string, bool) {
	var v string
	if len(raw) == 0 {
		return "", true
	}
	return v, json.Unmarshal(raw, &v) == nil
}

// ratingString decodes a JSON string as is. Any other JSON value, null
// included, becomes unrecognizedRating rather than empty: empty means "no
// rating", which lets an old dependency advisory count (ADR-0032). An omitted
// field never reaches UnmarshalJSON and stays empty.
type ratingString string

const unrecognizedRating = "UNRECOGNIZED"

func (s *ratingString) UnmarshalJSON(b []byte) error {
	var v string
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) || json.Unmarshal(b, &v) != nil {
		*s = unrecognizedRating
		return nil
	}
	*s = ratingString(v)
	return nil
}

type wireReference struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type wireAffected struct {
	Package          wirePackage `json:"package"`
	Ranges           []wireRange `json:"ranges"`
	Versions         []string    `json:"versions"`
	DatabaseSpecific struct {
		Informational string `json:"informational"`
	} `json:"database_specific"`
}

type wirePackage struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem"`
}

type wireRange struct {
	Type   string      `json:"type"`
	Events []wireEvent `json:"events"`
	// unrecognized is set when the range object carries a key outside the two
	// above — a future key could bound the range, and reading the range as
	// open-ended because this client cannot see the bound is the one mistake
	// the package-wide check exists to avoid.
	unrecognized bool
}

// UnmarshalJSON decodes an OSV range and records whether it carried any key
// this client does not know.
func (r *wireRange) UnmarshalJSON(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return fmt.Errorf("decode osv range: %w", err)
	}
	type plain wireRange
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("decode osv range: %w", err)
	}
	*r = wireRange(p)
	for k := range keys {
		switch k {
		case "type", "events":
		default:
			r.unrecognized = true
		}
	}
	return nil
}

type wireEvent struct {
	Introduced   string `json:"introduced"`
	Fixed        string `json:"fixed"`
	LastAffected string `json:"last_affected"`
	Limit        string `json:"limit"`
	// unrecognized is set when the event object carries a key outside the four
	// above. Such an event is passed on with every field empty, which the
	// domain rejects, rather than decoded as whatever subset it happens to share.
	unrecognized bool
}

// UnmarshalJSON decodes an OSV range event and records whether it carried any
// key this client does not know.
func (e *wireEvent) UnmarshalJSON(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return fmt.Errorf("decode osv range event: %w", err)
	}
	type plain wireEvent
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("decode osv range event: %w", err)
	}
	*e = wireEvent(p)
	recognized := 0
	for k := range keys {
		switch k {
		case "introduced", "fixed", "last_affected", "limit":
			recognized++
		default:
			e.unrecognized = true
		}
	}
	// An OSV event carries exactly one key. Two of them means one decoded to an
	// empty string (`"fixed": null`), which would read as "no upper bound" and
	// let a bounded range pass as package-wide.
	if recognized != 1 {
		e.unrecognized = true
	}
	return nil
}

// isPlainAdvisoryID reports whether id is a non-empty run of ASCII letters,
// digits and hyphens, the shape every OSV database uses (RUSTSEC-2024-0375,
// GHSA-mc8h-8q98-g5hr).
//
// Why not strip the offending characters as sanitizeSummary does: the ID is
// printed as the name of the advisory, and a repaired ID would name one that
// does not exist. Rejecting the record fails safe — it can only cost a
// detection.
func isPlainAdvisoryID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}

// toRecord maps one OSV vuln onto the domain's neutral record. Reports false
// when the response carried no usable advisory ID, which is not an advisory we
// could attribute a fact to.
func toRecord(v *wireVuln) (domain.AdvisoryRecord, bool) {
	id := strings.TrimSpace(v.ID)
	if !isPlainAdvisoryID(id) {
		return domain.AdvisoryRecord{}, false
	}
	rec := domain.AdvisoryRecord{
		ID:        id,
		Summary:   sanitizeSummary(v.Summary),
		Reference: advisoryReference(v.References),
		Withdrawn: strings.TrimSpace(v.Withdrawn) != "",
		Severity:  strings.ToUpper(strings.TrimSpace(string(v.DatabaseSpecific.Severity))),
	}
	for _, cwe := range v.DatabaseSpecific.CWEIDs {
		if cweIDPattern.MatchString(cwe) {
			rec.CWEIDs = append(rec.CWEIDs, cwe)
		}
	}
	for _, alias := range v.Aliases {
		// A malformed alias is dropped like a malformed ID; losing one only
		// costs the assessor an exclusion.
		if alias = strings.TrimSpace(alias); isPlainAdvisoryID(alias) {
			rec.Aliases = append(rec.Aliases, alias)
		}
	}
	if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(v.Published)); err == nil {
		rec.Published = ts
	}
	for i := range v.Affected {
		af := &v.Affected[i]
		if strings.TrimSpace(af.Package.Name) == "" {
			// An affected entry naming no package cannot be matched against the
			// queried one; dropping it keeps the domain's universal honest.
			continue
		}
		out := domain.AdvisoryAffected{
			Ecosystem:     af.Package.Ecosystem,
			Name:          af.Package.Name,
			Versions:      af.Versions,
			Informational: strings.TrimSpace(af.DatabaseSpecific.Informational),
		}
		for _, r := range af.Ranges {
			if r.unrecognized {
				// An empty type is a type the domain rejects, which is the
				// conservative reading of a range shape we cannot fully see.
				out.Ranges = append(out.Ranges, domain.AdvisoryRange{})
				continue
			}
			dr := domain.AdvisoryRange{Type: r.Type}
			for _, ev := range r.Events {
				if ev.unrecognized {
					dr.Events = append(dr.Events, domain.AdvisoryRangeEvent{})
					continue
				}
				dr.Events = append(dr.Events, domain.AdvisoryRangeEvent{
					Introduced:   ev.Introduced,
					Fixed:        ev.Fixed,
					LastAffected: ev.LastAffected,
					Limit:        ev.Limit,
				})
			}
			out.Ranges = append(out.Ranges, dr)
		}
		rec.Affected = append(rec.Affected, out)
	}
	return rec, true
}

var cweIDPattern = regexp.MustCompile(`^CWE-[0-9]+$`)

// OSVPackageFor maps a parsed PURL to the ecosystem and name used by OSV.
func OSVPackageFor(parsed *purl.ParsedPURL) (string, string, bool) {
	if parsed == nil {
		return "", "", false
	}
	name := parsed.Name()
	namespace := parsed.Namespace()
	switch parsed.Ecosystem() {
	case "npm":
		if namespace != "" {
			name = namespace + "/" + name
		}
		return "npm", name, name != ""
	case "pypi":
		if namespace != "" {
			return "", "", false
		}
		name = domain.NormalizePyPIName(name)
		return "PyPI", name, name != ""
	case "cargo":
		if namespace == "" {
			return "crates.io", name, name != ""
		}
	case "golang":
		return "Go", name, name != ""
	case "maven":
		if namespace != "" && name != "" {
			return "Maven", namespace + ":" + name, true
		}
	case "nuget":
		if namespace == "" {
			return "NuGet", name, name != ""
		}
	case "gem":
		if namespace == "" {
			return "RubyGems", name, name != ""
		}
	case "composer":
		if namespace != "" && name != "" {
			return "Packagist", namespace + "/" + name, true
		}
	case "hex":
		if namespace == "" {
			return "Hex", name, name != ""
		}
	}
	return "", "", false
}

// advisoryReference returns the URL of the advisory's own page, preferring the
// ADVISORY-typed reference OSV defines for exactly this purpose. Falls back to
// the first reference carrying a URL so evidence is not silently empty.
func advisoryReference(refs []wireReference) string {
	fallback := ""
	for _, r := range refs {
		u := strings.TrimSpace(r.URL)
		if !isPlainWebURL(u) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(r.Type), advisoryReferenceType) {
			return u
		}
		if fallback == "" {
			fallback = u
		}
	}
	return fallback
}

// isPlainWebURL reports whether u is an absolute http(s) URL carrying no
// control or format runes.
//
// Why not pass the URL through as written: it is published as the evidence a
// reader opens, so a "javascript:" or "data:" URL, or one hiding an ANSI escape,
// would travel from an advisory database into a terminal or a consumer's UI.
// Dropping it costs a link, never a verdict.
func isPlainWebURL(u string) bool {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	for _, r := range u {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// sanitizeSummary makes an advisory summary safe to print, then collapses it to
// a single capped line.
//
// Control characters (Cc, carrying the ANSI escape introducer and the carriage
// return) and format characters (Cf, carrying the bidirectional overrides and
// zero-width characters) are dropped: the CLI prints the summary verbatim, and
// either class can repaint or visually reorder the surrounding output.
// Whitespace is exempt so ordinary line breaks survive to be collapsed.
func sanitizeSummary(raw string) string {
	return domain.SanitizeExternalSummary(raw)
}

// GetVuln fetches publication, withdrawal, severity and maintenance evidence
// for one advisory ID. A 404 is cached as found=false. Errors are not cached.
// Treat returned slices as read-only because the cache shares them.
func (c *Client) GetVuln(ctx context.Context, id string) (domain.AdvisoryRecord, bool, error) {
	id = strings.TrimSpace(id)
	if !isPlainAdvisoryID(id) {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln: invalid advisory id %q", id)
	}
	if ans, ok := c.vulnCache.Get(id); ok {
		return ans.rec, ans.found, nil
	}
	c.storeMu.Lock()
	gen := c.vulnGen
	c.storeMu.Unlock()
	apiURL := c.resolvedBaseURL() + "/v1/vulns/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln request build failed: %w", err)
	}
	req.Header.Set("User-Agent", osvUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(ctx, req)
	if err != nil {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln http failed: %w", err)
	}
	// best-effort cleanup; the body is fully read below.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		c.storeVuln(gen, id, vulnAnswer{})
		return domain.AdvisoryRecord{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln http status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseSize+1))
	if err != nil {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln read failed: %w", err)
	}
	if len(raw) > maxJSONResponseSize {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln response exceeded %d bytes", maxJSONResponseSize)
	}
	if err := checkUnambiguousByIDKeys(raw); err != nil {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln decode failed: %w", err)
	}
	var v wireVuln
	if err := json.Unmarshal(raw, &v); err != nil {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln decode failed: %w", err)
	}
	rec, ok := toRecord(&v)
	if !ok || !strings.EqualFold(rec.ID, id) {
		return domain.AdvisoryRecord{}, false, fmt.Errorf("osv vuln: answer for %q did not name it", id)
	}
	rec = projectByID(raw, rec, v.Severity)
	c.storeVuln(gen, id, vulnAnswer{rec: rec, found: true})
	return rec, true, nil
}

// storeVuln caches ans unless SetCacheTTL ran after the request was started.
func (c *Client) storeVuln(gen uint64, id string, ans vulnAnswer) {
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	if gen != c.vulnGen {
		return
	}
	c.vulnCache.Set(id, ans)
}

// projectByID keeps optional evidence independent of withdrawal and age checks.
// See ADR-0036 and ADR-0037.
func projectByID(raw []byte, rec domain.AdvisoryRecord, severity json.RawMessage) domain.AdvisoryRecord {
	out := domain.AdvisoryRecord{ID: rec.ID, Published: rec.Published, Withdrawn: rec.Withdrawn, Severity: rec.Severity}
	if rec.Withdrawn {
		return out
	}
	var empty bool
	if _, err := strictFields(raw, "severity"); err == nil {
		out.CVSS4Score, out.CVSS4Known, empty = scoreCVSS4(severity)
	}
	valid, unscored := checkNoticeFields(raw)
	if !valid {
		return out
	}
	out.NoSeverityEntries = empty && unscored
	out.Aliases = rec.Aliases
	out.Affected = rec.Affected
	for i := range out.Affected {
		out.Affected[i].Versions = nil
		out.Affected[i].Ranges = nil
	}
	return out
}

// checkNoticeFields checks every raw affected entry, including unnamed ones
// omitted by toRecord. See ADR-0041.
func checkNoticeFields(raw []byte) (valid, unscored bool) {
	fields, err := strictFields(raw, "aliases", "affected")
	if err != nil {
		return false, false
	}
	var aliases []string
	if v := fields["aliases"]; v != nil {
		if json.Unmarshal(v, &aliases) != nil {
			return false, false
		}
		for _, id := range aliases {
			if !isPlainAdvisoryID(id) {
				return false, false
			}
		}
	}
	var affected []json.RawMessage
	if v := fields["affected"]; v != nil && (json.Unmarshal(v, &affected) != nil || affected == nil) {
		return false, false
	}
	unscored = true
	for _, entry := range affected {
		af, err := strictFields(entry, "package", "database_specific", "severity")
		if err != nil {
			return false, false
		}
		pkg, err := strictFields(af["package"], "ecosystem", "name")
		if err != nil {
			return false, false
		}
		for _, key := range []string{"ecosystem", "name"} {
			if value, ok := optionalString(pkg[key]); !ok || strings.TrimSpace(value) == "" {
				return false, false
			}
		}
		if v := af["severity"]; v != nil {
			var scores []json.RawMessage
			if json.Unmarshal(v, &scores) != nil || len(scores) > 0 {
				unscored = false
			}
		}
		if db := af["database_specific"]; db != nil {
			values, err := strictFields(db, "informational", "cvss")
			if err != nil {
				return false, false
			}
			// toRecord trims package-query strings. Require an exact by-ID classification.
			if info, ok := optionalString(values["informational"]); !ok || strings.TrimSpace(info) != info {
				return false, false
			}
			if cvss := values["cvss"]; cvss != nil && string(cvss) != "null" {
				unscored = false
			}
		}
	}
	return true, unscored
}
