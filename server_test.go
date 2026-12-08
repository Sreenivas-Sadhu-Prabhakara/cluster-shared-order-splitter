package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/cluster-shared-order-splitter/internal/cluster"
)

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cluster.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	ui := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<!DOCTYPE html><title>t</title>")}}
	srv := NewServer(store, ui)
	srv.now = func() time.Time { return time.Date(2027, 1, 4, 15, 0, 0, 0, time.Local) }
	return srv, path
}

func do(t *testing.T, srv *Server, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(method, target, reader))
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %s: %v", rec.Body.String(), err)
	}
	return out
}

func TestServesInterfaceWithHeaders(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := do(t, srv, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET / = %d %v", rec.Code, rec.Header())
	}
}

func TestWholeFlowOverHTTP(t *testing.T) {
	srv, path := newTestServer(t)

	if rec := do(t, srv, http.MethodPost, "/api/example", nil); rec.Code != http.StatusOK {
		t.Fatalf("example: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, srv, http.MethodPost, "/api/example", nil); rec.Code != http.StatusConflict {
		t.Fatalf("example twice should be refused: %d", rec.Code)
	}
	st := decode[stateResponse](t, do(t, srv, http.MethodGet, "/api/state", nil))
	if len(st.Members) != 4 || len(st.Orders) != 1 || st.Orders[0].Unallocated != 60 || st.Today != "2027-01-04" {
		t.Fatalf("%+v", st)
	}
	if st.Orders[0].EffectiveRate != 225000 || st.Orders[0].Due != "2027-02-15" {
		t.Fatalf("%+v", st.Orders[0])
	}

	plan := decode[cluster.Plan](t, do(t, srv, http.MethodGet, "/api/plan?order=O-001", nil))
	if plan.Allocated != 60 || len(plan.Lines) != 3 || plan.Lines[0].Quantity != 30 {
		t.Fatalf("%+v", plan)
	}
	lots := []cluster.Allocation{}
	for _, l := range plan.Lines {
		lots = append(lots, cluster.Allocation{MemberID: l.MemberID, Quantity: l.Quantity})
	}
	rec := do(t, srv, http.MethodPost, "/api/split", splitRequest{Order: "O-001", Lots: lots})
	if rec.Code != http.StatusOK {
		t.Fatalf("split: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, srv, http.MethodPost, "/api/split", splitRequest{Order: "O-001", Lots: lots}); rec.Code != http.StatusBadRequest {
		t.Fatalf("splitting twice should be refused: %d", rec.Code)
	}

	st = decode[stateResponse](t, do(t, srv, http.MethodGet, "/api/state", nil))
	sub := st.SubOrders[1] // Ravi, tax-registered, 18 pieces
	sub.Status, sub.Delivered, sub.Accepted, sub.Rejected = cluster.Checked, 18, 16, 2
	sub.Advance = 100000
	if rec := do(t, srv, http.MethodPut, "/api/suborder", sub); rec.Code != http.StatusOK {
		t.Fatalf("suborder: %d %s", rec.Code, rec.Body)
	}

	settings := st.Settings
	settings.MemberTaxRate = 500
	if rec := do(t, srv, http.MethodPut, "/api/settings", settings); rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}

	pay := decode[cluster.Payout](t, do(t, srv, http.MethodGet, "/api/payout?order=O-001", nil))
	// 16 × 2250 = 36,000 + 5% 1,800 − 1,000 advance = 36,800.
	if len(pay.Lines) != 1 || pay.Lines[0].Payable != 3680000 || pay.Lines[0].Tax != 180000 {
		t.Fatalf("%+v", pay)
	}
	cons := decode[cluster.Consolidation](t, do(t, srv, http.MethodGet, "/api/consolidation?order=O-001", nil))
	if cons.Unallocated != 2 || cons.State != "in-progress" {
		t.Fatalf("%+v", cons)
	}

	csvRec := do(t, srv, http.MethodGet, "/api/payout.csv?order=O-001", nil)
	if !strings.Contains(csvRec.Header().Get("Content-Disposition"), "payout-O-001.csv") ||
		!strings.Contains(csvRec.Body.String(), "36800.00") {
		t.Fatalf("%v %s", csvRec.Header(), csvRec.Body)
	}
	dispatch := do(t, srv, http.MethodGet, "/api/dispatch.csv?order=O-001", nil)
	if !strings.Contains(dispatch.Body.String(), "Ravi Kumar") {
		t.Fatal(dispatch.Body.String())
	}

	// The data survived on disk, with owner-only permissions.
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", err, info)
	}
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Read(func(r *cluster.Register) {
		if len(r.SubOrders) != 3 || r.SubOrders[1].Accepted != 16 || r.Settings.MemberTaxRate != 500 {
			t.Fatalf("%+v", r.SubOrders)
		}
	})
}

func TestBadInputsAreRefused(t *testing.T) {
	srv, path := newTestServer(t)
	cases := []struct {
		method, target string
		body           any
		want           int
	}{
		{http.MethodPut, "/api/member", map[string]any{"name": ""}, http.StatusBadRequest},
		{http.MethodPut, "/api/member", map[string]any{"name": "A", "surprise": 1}, http.StatusBadRequest},
		{http.MethodPut, "/api/order", map[string]any{"product": "x", "skill": "y", "quantity": 5, "due": "2027-02-01", "unitPrice": 12.5}, http.StatusBadRequest},
		{http.MethodPut, "/api/settings", map[string]any{"market": "US"}, http.StatusBadRequest},
		{http.MethodPut, "/api/settings", map[string]any{"market": "IN", "taxId": "27AAPFU0939F1ZX"}, http.StatusBadRequest},
		{http.MethodGet, "/api/plan?order=O-404", nil, http.StatusNotFound},
		{http.MethodGet, "/api/plan?order=O-001&mode=random", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/plan?order=O-001&asOf=tomorrow", nil, http.StatusBadRequest},
		{http.MethodDelete, "/api/member?id=M-404", nil, http.StatusConflict},
		{http.MethodPut, "/api/suborder", map[string]any{"id": "nope", "quantity": 1, "status": "assigned"}, http.StatusBadRequest},
	}
	for _, c := range cases {
		if rec := do(t, srv, c.method, c.target, c.body); rec.Code != c.want {
			t.Errorf("%s %s = %d, want %d: %s", c.method, c.target, rec.Code, c.want, rec.Body)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("refused writes should not create the data file")
	}
}

func TestMemberAndOrderCRUD(t *testing.T) {
	srv, _ := newTestServer(t)
	m := decode[cluster.Member](t, do(t, srv, http.MethodPut, "/api/member", map[string]any{
		"name": "Ana", "skills": []map[string]any{{"name": "Piña", "grade": 2}}, "weeklyCapacity": 3, "active": true}))
	if m.ID != "M-001" || m.Skills[0].Name != "piña" {
		t.Fatalf("%+v", m)
	}
	o := decode[cluster.Order](t, do(t, srv, http.MethodPut, "/api/order", map[string]any{
		"product": "Piña barong cloth", "skill": "piña", "quantity": 6, "due": "2027-03-01",
		"unitPrice": "4500.00", "retention": 800, "currency": "PHP"}))
	if o.ID != "O-001" || o.UnitPrice != 450000 {
		t.Fatalf("%+v", o)
	}
	if rec := do(t, srv, http.MethodDelete, "/api/member?id=M-001", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if rec := do(t, srv, http.MethodDelete, "/api/order?id=O-001", nil); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
}

func TestCorruptDataFileIsReportedNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err == nil {
		t.Fatal("a corrupt file should be an error")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "{not json" {
		t.Fatal("the corrupt file was changed")
	}
}
