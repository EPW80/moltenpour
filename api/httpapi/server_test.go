package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"moltenpour/api/pour"
	"moltenpour/api/session"
)

// A fixed clock, so the mint's timestamp window is deterministic.
var now = time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	// The full tier range: these tests are about the ledger and the session, not
	// about what the deployment is willing to sell. The ceiling has its own test.
	return newTestServerWith(t, Config{MaxTierIndex: pour.MaxTierIndex})
}

func newTestServerWith(t *testing.T, cfg Config) http.Handler {
	t.Helper()
	store, err := pour.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(store, session.New("test-secret", false, log), log, cfg)
	s.now = func() time.Time { return now }
	return s.Routes()
}

// A visitor: one handler plus one cookie jar, which is all "a browser" means here.
type visitor struct {
	t       *testing.T
	handler http.Handler
	cookies []*http.Cookie
}

func newVisitor(t *testing.T, h http.Handler) *visitor {
	return &visitor{t: t, handler: h}
}

func (v *visitor) do(method, path, body string) *httptest.ResponseRecorder {
	v.t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("content-type", "application/json")
	}
	for _, c := range v.cookies {
		r.AddCookie(c)
	}

	w := httptest.NewRecorder()
	v.handler.ServeHTTP(w, r)

	// Keep whatever the server set, exactly as a browser would.
	if set := w.Result().Cookies(); len(set) > 0 {
		v.cookies = set
	}
	return w
}

// starts hands out distinct pour-start times: (owner, timestampMs) is the
// idempotency key, so a visitor minting twice at one start would replay.
var starts atomic.Int64

func mintBody(tier int, startMs int64) string {
	return fmt.Sprintf(
		`{"tierIndex":%d,"timestampMs":%d,"telemetry":{"dropletsLanded":40,"peakVelocity":1200,"tiltEnergy":6,"holdMs":2000}}`,
		tier, startMs)
}

func freshStart() int64 {
	return now.Add(-3*time.Second).UnixMilli() - starts.Add(1)
}

func (v *visitor) mint(tier int) pour.Record {
	v.t.Helper()
	w := v.do(http.MethodPost, "/api/pours", mintBody(tier, freshStart()))
	if w.Code != http.StatusCreated {
		v.t.Fatalf("mint: got %d, body %s", w.Code, w.Body.String())
	}
	var rec pour.Record
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil {
		v.t.Fatal(err)
	}
	return rec
}

func (v *visitor) list() []pour.Record {
	v.t.Helper()
	w := v.do(http.MethodGet, "/api/pours", "")
	if w.Code != http.StatusOK {
		v.t.Fatalf("list: got %d", w.Code)
	}
	var out []pour.Record
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		v.t.Fatal(err)
	}
	return out
}

func TestListPoursPages(t *testing.T) {
	h := newTestServer(t)
	owner, other := newVisitor(t, h), newVisitor(t, h)
	var positions []int
	for i := range 1000 {
		tier := 0
		if i == 500 {
			other.mint(2)
			tier = 1
		}
		positions = append(positions, owner.mint(tier).LedgerPosition)
	}
	readPage := func(v *visitor, before int) pour.Page {
		t.Helper()
		path := "/api/pours?limit=60"
		if before > 0 {
			path += fmt.Sprintf("&before=%d", before)
		}
		w := v.do(http.MethodGet, path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("list page: got %d, body %s", w.Code, w.Body.String())
		}
		var page pour.Page
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := readPage(owner, 0)
	if page.Summary == nil || page.Summary.Count != 1000 || page.Summary.TotalCents != 299 || len(page.Records) != 60 {
		t.Fatalf("unexpected first page metadata: has %d records and summary %+v", len(page.Records), page.Summary)
	}
	newest := owner.mint(0)
	index := len(positions) - 1
	for {
		if len(page.Records) == 0 || len(page.Records) > 60 {
			t.Fatalf("unexpected size %d", len(page.Records))
		}
		for _, rec := range page.Records {
			if index < 0 || positions[index] != rec.LedgerPosition {
				t.Fatalf("unexpected ledger position %d at index %d", rec.LedgerPosition, index)
			}
			index--
		}
		if page.NextBefore == 0 {
			break
		}
		page = readPage(owner, page.NextBefore)
		if page.Summary != nil {
			t.Fatal("only the first page should include a summary")
		}
	}
	if index != -1 {
		t.Fatalf("pagination skipped %d records", index+1)
	}
	if fresh := readPage(owner, 0); fresh.Records[0].ID != newest.ID || fresh.Summary.Count != 1001 {
		t.Fatal("first-page refresh did not include the new mint")
	}
	if stranger := readPage(other, 0); len(stranger.Records) != 1 || stranger.Summary.Count != 1 || stranger.NextBefore != 0 {
		t.Fatal("another owner saw records outside their collection")
	}
	if empty := readPage(newVisitor(t, h), 0); empty.Records == nil || len(empty.Records) != 0 || *empty.Summary != (pour.CollectionSummary{}) {
		t.Fatal("empty first page should include an empty array and a zero summary")
	}
	if legacy := owner.list(); len(legacy) != 1001 {
		t.Fatalf("legacy list returned %d records, want 1001", len(legacy))
	}
	for _, query := range []string{"limit=0", "limit=61", "limit=", "before=1", "limit=60&before=-1"} {
		if w := owner.do(http.MethodGet, "/api/pours?"+query, ""); w.Code != http.StatusBadRequest {
			t.Errorf("invalid query %s returned %d", query, w.Code)
		}
	}
}

// The end-to-end version of the guarantee: two browsers, one server, and
// neither can see the other's ledger. This is what "YOUR POURS" now means.
func TestTwoVisitorsHaveSeparateLedgers(t *testing.T) {
	h := newTestServer(t)
	alice := newVisitor(t, h)
	bob := newVisitor(t, h)

	first := alice.mint(3)
	second := alice.mint(1)
	bobs := bob.mint(0)

	if got := alice.list(); len(got) != 2 {
		t.Fatalf("alice should see her 2 pours, saw %d", len(got))
	}
	if got := bob.list(); len(got) != 1 || got[0].ID != bobs.ID {
		t.Fatalf("bob should see only his own pour, saw %d", len(got))
	}

	// Bob knows the id — it is in Alice's URL — and still must not get the record.
	w := bob.do(http.MethodGet, "/api/pours/"+first.ID, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("bob reading alice's certificate: got %d, want 404", w.Code)
	}

	if w := alice.do(http.MethodGet, "/api/pours/"+second.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("alice reading her own certificate: got %d", w.Code)
	}
}

// The ledger position is the Office's. Two visitors interleaving still produce
// one continuous sequence.
func TestLedgerPositionIsSharedAcrossVisitors(t *testing.T) {
	h := newTestServer(t)
	alice := newVisitor(t, h)
	bob := newVisitor(t, h)

	for i, rec := range []pour.Record{alice.mint(2), bob.mint(2), alice.mint(2)} {
		if rec.LedgerPosition != i+1 {
			t.Fatalf("pour %d got position %d, want %d", i, rec.LedgerPosition, i+1)
		}
	}
}

// Owner ids are server-side only. Leaking one into a response body would hand
// out the credential that the whole scheme rests on.
func TestOwnerIDIsNeverSerialised(t *testing.T) {
	h := newTestServer(t)
	v := newVisitor(t, h)
	rec := v.mint(4)

	for _, path := range []string{"/api/pours", "/api/pours/" + rec.ID} {
		body := v.do(http.MethodGet, path, "").Body.String()
		if strings.Contains(body, "ownerId") || strings.Contains(body, "owner_id") || strings.Contains(body, "OwnerID") {
			t.Fatalf("%s leaked an owner id: %s", path, body)
		}
	}
}

func TestFreshVisitorSeesAnEmptyLedger(t *testing.T) {
	h := newTestServer(t)
	newVisitor(t, h).mint(1)

	stranger := newVisitor(t, h)
	if got := stranger.list(); len(got) != 0 {
		t.Fatalf("a visitor who has never poured saw %d pours", len(got))
	}
	// [] rather than null: the gallery maps over this.
	if body := strings.TrimSpace(stranger.do(http.MethodGet, "/api/pours", "").Body.String()); body != "[]" {
		t.Fatalf("empty ledger serialised as %q, want []", body)
	}
}

func TestMintRejectsBadRequests(t *testing.T) {
	h := newTestServer(t)
	v := newVisitor(t, h)

	for _, tc := range []struct{ name, body string }{
		{"malformed json", `{`},
		{"unknown field", `{"tierIndex":1,"timestampMs":1,"telemetry":{},"ownerId":"someone-else"}`},
		{"tier out of range", fmt.Sprintf(`{"tierIndex":99,"timestampMs":%d,"telemetry":{"dropletsLanded":1,"peakVelocity":1,"tiltEnergy":1,"holdMs":1}}`, now.UnixMilli())},
		{"stale timestamp", `{"tierIndex":1,"timestampMs":1,"telemetry":{"dropletsLanded":1,"peakVelocity":1,"tiltEnergy":1,"holdMs":1}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := v.do(http.MethodPost, "/api/pours", tc.body); w.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400 (body %s)", w.Code, w.Body.String())
			}
		})
	}
}

// A client cannot name its own owner: the field is rejected outright by
// DisallowUnknownFields, and ownership comes from the signed cookie regardless.
func TestClientCannotChooseItsOwner(t *testing.T) {
	h := newTestServer(t)
	alice := newVisitor(t, h)
	mine := alice.mint(2)

	bob := newVisitor(t, h)
	body := fmt.Sprintf(
		`{"tierIndex":2,"timestampMs":%d,"telemetry":{"dropletsLanded":40,"peakVelocity":1200,"tiltEnergy":6,"holdMs":2000},"ownerId":%q}`,
		now.Add(-3*time.Second).UnixMilli(), "alice")
	if w := bob.do(http.MethodPost, "/api/pours", body); w.Code != http.StatusBadRequest {
		t.Fatalf("naming an owner in the body should be rejected, got %d", w.Code)
	}

	if got := alice.list(); len(got) != 1 || got[0].ID != mine.ID {
		t.Fatalf("alice's ledger was disturbed: %d pours", len(got))
	}
}

func TestHealthNeedsNoSession(t *testing.T) {
	h := newTestServer(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("health: got %d", w.Code)
	}
}

func TestReadyReportsTheLedger(t *testing.T) {
	store, err := pour.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(store, session.New("test-secret", false, log), log, Config{}).Routes()

	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/ready", nil))
		return w
	}
	if w := get(); w.Code != http.StatusOK {
		t.Fatalf("ready with an open ledger: got %d", w.Code)
	}

	store.Close()
	w := get()
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("ready with a closed ledger: got %d, want 503", w.Code)
	}
	if !strings.Contains(w.Body.String(), "ledger unavailable") {
		t.Fatalf("unexpected body %s", w.Body.String())
	}

	// Liveness must not follow the ledger down.
	hw := httptest.NewRecorder()
	h.ServeHTTP(hw, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if hw.Code != http.StatusOK {
		t.Fatalf("health with a closed ledger: got %d, want 200", hw.Code)
	}
}

// The lost response: the pour committed, the client never heard, and it resends
// the same body. It must get its pour back — 200, not 201, same id, same
// position — and the ledger must not move.
func TestRetriedMintReturnsTheOriginal(t *testing.T) {
	h := newTestServer(t)
	v := newVisitor(t, h)
	body := mintBody(3, freshStart())

	first := v.do(http.MethodPost, "/api/pours", body)
	if first.Code != http.StatusCreated {
		t.Fatalf("first mint: got %d, body %s", first.Code, first.Body.String())
	}
	retry := v.do(http.MethodPost, "/api/pours", body)
	if retry.Code != http.StatusOK {
		t.Fatalf("retry: got %d, want 200 (body %s)", retry.Code, retry.Body.String())
	}
	if first.Body.String() != retry.Body.String() {
		t.Fatalf("retry returned a different pour:\n first %s\n retry %s", first.Body.String(), retry.Body.String())
	}
	if got := v.list(); len(got) != 1 {
		t.Fatalf("a retry used a second ledger position: %d pours", len(got))
	}
}

// The same start under a different tier is a different pour, not a retry.
func TestMintAtATakenStartWithAnotherTierIsAConflict(t *testing.T) {
	h := newTestServer(t)
	v := newVisitor(t, h)
	start := freshStart()

	if w := v.do(http.MethodPost, "/api/pours", mintBody(1, start)); w.Code != http.StatusCreated {
		t.Fatalf("first mint: got %d", w.Code)
	}
	if w := v.do(http.MethodPost, "/api/pours", mintBody(4, start)); w.Code != http.StatusConflict {
		t.Fatalf("got %d, want 409 (body %s)", w.Code, w.Body.String())
	}
	if got := v.list(); len(got) != 1 {
		t.Fatalf("a conflicting mint was recorded: %d pours", len(got))
	}
}

// An out-of-window pour is a 400 carrying a machine-readable "expired" code, so
// the client can say "begin again" instead of offering a seal that cannot work.
func TestExpiredPourCarriesAnExpiredCode(t *testing.T) {
	h := newTestServer(t)
	v := newVisitor(t, h)
	// Six minutes before the server's fixed clock: outside the ±5 minute window.
	start := now.Add(-6 * time.Minute).UnixMilli()
	w := v.do(http.MethodPost, "/api/pours", mintBody(0, start))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400 (body %s)", w.Code, w.Body.String())
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "expired" {
		t.Fatalf("got code %q, want %q (body %s)", body.Code, "expired", w.Body.String())
	}
	if got := v.list(); len(got) != 0 {
		t.Fatalf("an expired pour took a ledger position: %d pours", len(got))
	}
}

// Require EOF, including surfacing body-limit errors while reading the tail.
func TestMintRejectsTrailingJSON(t *testing.T) {
	for _, tc := range []struct {
		name, tail string
	}{
		{"second object", ` {"junk":true}`},
		{"closing array", `]`},
		{"closing object", `}`},
		{"second null", ` null`},
		{"oversized whitespace", strings.Repeat(" ", 70000)},
		{"object beyond limit", strings.Repeat(" ", 70000) + `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVisitor(t, newTestServer(t))
			w := v.do(http.MethodPost, "/api/pours", mintBody(0, freshStart())+tc.tail)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400 (body %s)", w.Code, w.Body.String())
			}
			if got := v.list(); len(got) != 0 {
				t.Fatalf("a malformed mint took a ledger position: %d pours", len(got))
			}
		})
	}
}

func TestMintAcceptsTrailingWhitespace(t *testing.T) {
	v := newVisitor(t, newTestServer(t))
	w := v.do(http.MethodPost, "/api/pours", mintBody(0, freshStart())+" \n\t\r")
	if w.Code != http.StatusCreated {
		t.Fatalf("got %d, want 201 (body %s)", w.Code, w.Body.String())
	}
}

// Replays must not double-count in the logs the rate escalations are computed
// from: one "minted" line per pour, however many times it is retried.
func TestReplayIsNotLoggedAsAMint(t *testing.T) {
	var buf strings.Builder
	store, err := pour.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	log := slog.New(slog.NewTextHandler(&buf, nil))
	s := New(store, session.New("test-secret", false, log), log, Config{MaxTierIndex: 5})
	s.now = func() time.Time { return now }
	v := newVisitor(t, s.Routes())

	body := mintBody(2, freshStart())
	for i := 0; i < 3; i++ {
		v.do(http.MethodPost, "/api/pours", body)
	}

	logged := buf.String()
	if n := strings.Count(logged, "msg=minted"); n != 1 {
		t.Fatalf("one pour retried twice logged %d mints, want 1:\n%s", n, logged)
	}
	if n := strings.Count(logged, `msg="mint replayed"`); n != 2 {
		t.Fatalf("want 2 replay lines, got %d:\n%s", n, logged)
	}
}
