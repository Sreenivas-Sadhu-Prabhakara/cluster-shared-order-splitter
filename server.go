package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/cluster-shared-order-splitter/internal/cluster"
)

// maxBodyBytes caps every request body. Nothing the interface sends is large.
const maxBodyBytes = 1 << 20

// Server wires the local web interface and the JSON API over one Store. The
// interface is served from the binary and talks to /api on the same loopback
// address; there is no other origin and no outbound request.
type Server struct {
	store *Store
	ui    fs.FS
	mux   *http.ServeMux
	now   func() time.Time
}

// NewServer builds the router.
func NewServer(store *Store, ui fs.FS) *Server {
	s := &Server{store: store, ui: ui, mux: http.NewServeMux(), now: time.Now}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /", http.FileServerFS(s.ui))

	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/plan", s.handlePlan)
	s.mux.HandleFunc("GET /api/consolidation", s.handleConsolidation)
	s.mux.HandleFunc("GET /api/payout", s.handlePayout)
	s.mux.HandleFunc("GET /api/payout.csv", s.handlePayoutCSV)
	s.mux.HandleFunc("GET /api/dispatch.csv", s.handleDispatchCSV)

	s.mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	s.mux.HandleFunc("PUT /api/member", s.handlePutMember)
	s.mux.HandleFunc("DELETE /api/member", s.handleDeleteMember)
	s.mux.HandleFunc("PUT /api/order", s.handlePutOrder)
	s.mux.HandleFunc("DELETE /api/order", s.handleDeleteOrder)
	s.mux.HandleFunc("POST /api/split", s.handleSplit)
	s.mux.HandleFunc("PUT /api/suborder", s.handlePutSubOrder)
	s.mux.HandleFunc("POST /api/example", s.handleExample)
}

// ---------- reads ----------

type orderSummary struct {
	cluster.Order
	EffectiveRate cluster.Money `json:"effectiveRate"`
	Unallocated   int           `json:"unallocated"`
	Accepted      int           `json:"accepted"`
	State         string        `json:"state"`
	Lots          int           `json:"lots"`
}

type stateResponse struct {
	Today     string                `json:"today"`
	DataFile  string                `json:"dataFile"`
	Settings  cluster.Settings      `json:"settings"`
	Members   []cluster.Member      `json:"members"`
	Stats     []cluster.MemberStats `json:"stats"`
	Orders    []orderSummary        `json:"orders"`
	SubOrders []cluster.SubOrder    `json:"subOrders"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	today := s.today()
	out := stateResponse{Today: today.Format(time.DateOnly), DataFile: s.store.Path(), Orders: []orderSummary{}}
	s.store.Read(func(reg *cluster.Register) {
		out.Settings = reg.Settings
		out.Members = append([]cluster.Member{}, reg.Members...)
		out.Stats = reg.Stats()
		out.SubOrders = append([]cluster.SubOrder{}, reg.SubOrders...)
		for _, o := range reg.Orders {
			c, _ := reg.Consolidate(o.ID, today)
			out.Orders = append(out.Orders, orderSummary{Order: o, EffectiveRate: o.RateForMembers(),
				Unallocated: c.Unallocated, Accepted: c.Accepted, State: c.State, Lots: len(c.Lines)})
		}
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.asOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	mode, err := cluster.ParseMode(r.URL.Query().Get("mode"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var plan cluster.Plan
	s.store.Read(func(reg *cluster.Register) { plan, err = reg.PlanSplit(r.URL.Query().Get("order"), asOf, mode) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleConsolidation(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.asOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var c cluster.Consolidation
	s.store.Read(func(reg *cluster.Register) { c, err = reg.Consolidate(r.URL.Query().Get("order"), asOf) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handlePayout(w http.ResponseWriter, r *http.Request) {
	var p cluster.Payout
	var err error
	s.store.Read(func(reg *cluster.Register) { p, err = reg.ComputePayout(r.URL.Query().Get("order")) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handlePayoutCSV(w http.ResponseWriter, r *http.Request) {
	var p cluster.Payout
	var err error
	s.store.Read(func(reg *cluster.Register) { p, err = reg.ComputePayout(r.URL.Query().Get("order")) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	csvHeaders(w, "payout-"+p.OrderID+".csv")
	_ = cluster.WritePayoutCSV(w, p)
}

func (s *Server) handleDispatchCSV(w http.ResponseWriter, r *http.Request) {
	var (
		o   cluster.Order
		c   cluster.Consolidation
		err error
	)
	id := r.URL.Query().Get("order")
	s.store.Read(func(reg *cluster.Register) {
		o, _ = reg.Order(id)
		c, err = reg.Consolidate(id, s.today())
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	csvHeaders(w, "dispatch-"+o.ID+".csv")
	_ = cluster.WriteDispatchCSV(w, o, c)
}

// ---------- writes ----------

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in cluster.Settings
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	in.TaxID = strings.ToUpper(strings.TrimSpace(in.TaxID))
	in.Udyam = strings.ToUpper(strings.TrimSpace(in.Udyam))
	if err := s.store.Write(func(reg *cluster.Register) error {
		if err := in.Validate(); err != nil {
			return err
		}
		reg.Settings = in
		return nil
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

func (s *Server) handlePutMember(w http.ResponseWriter, r *http.Request) {
	var in cluster.Member
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved cluster.Member
	if err := s.store.Write(func(reg *cluster.Register) (err error) {
		saved, err = reg.PutMember(in)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteMember(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if err := s.store.Write(func(reg *cluster.Register) error { return reg.RemoveMember(id) }); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": id})
}

func (s *Server) handlePutOrder(w http.ResponseWriter, r *http.Request) {
	var in cluster.Order
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved cluster.Order
	if err := s.store.Write(func(reg *cluster.Register) (err error) {
		saved, err = reg.PutOrder(in)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteOrder(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if err := s.store.Write(func(reg *cluster.Register) error { return reg.RemoveOrder(id) }); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": id})
}

type splitRequest struct {
	Order string               `json:"order"`
	Lots  []cluster.Allocation `json:"lots"`
}

func (s *Server) handleSplit(w http.ResponseWriter, r *http.Request) {
	var in splitRequest
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var created []cluster.SubOrder
	if err := s.store.Write(func(reg *cluster.Register) (err error) {
		created, err = reg.CommitSplit(in.Order, in.Lots, s.today())
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"created": created})
}

func (s *Server) handlePutSubOrder(w http.ResponseWriter, r *http.Request) {
	var in cluster.SubOrder
	if err := decodeBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved cluster.SubOrder
	if err := s.store.Write(func(reg *cluster.Register) (err error) {
		saved, err = reg.UpdateSubOrder(in)
		return err
	}); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

// handleExample fills an empty register with a worked example so a first-time
// user can see a split before typing in their own members. It refuses to touch
// a register that has anything in it.
func (s *Server) handleExample(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Write(func(reg *cluster.Register) error {
		if len(reg.Members) > 0 || len(reg.Orders) > 0 {
			return errors.New("the example only loads into an empty register")
		}
		return loadExample(reg, s.today())
	}); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	s.handleState(w, r)
}

func loadExample(reg *cluster.Register, today time.Time) error {
	members := []cluster.Member{
		{Name: "Lakshmi Devi", Location: "Pochampally", Skills: []cluster.Skill{{Name: "ikat", Grade: 3}}, WeeklyCapacity: 10, Active: true},
		{Name: "Ravi Kumar", Location: "Koyalagudem", Skills: []cluster.Skill{{Name: "ikat", Grade: 2}, {Name: "plain", Grade: 3}}, WeeklyCapacity: 6, Active: true, TaxRegistered: true},
		{Name: "Sita Bai", Location: "Pochampally", Skills: []cluster.Skill{{Name: "ikat", Grade: 1}}, WeeklyCapacity: 4, Active: true},
		{Name: "Gopal Rao", Location: "Puttapaka", Skills: []cluster.Skill{{Name: "telia rumal", Grade: 3}}, WeeklyCapacity: 3, Active: true},
	}
	for _, m := range members {
		if _, err := reg.PutMember(m); err != nil {
			return err
		}
	}
	_, err := reg.PutOrder(cluster.Order{Buyer: "Example retailer", Product: "Double ikat cotton saree",
		Skill: "ikat", MinGrade: 1, Quantity: 60, Currency: currencyFor(reg.Settings.Market),
		UnitPrice: 250000, Retention: 1000, MinLot: 5,
		Due: today.AddDate(0, 0, 42).Format(time.DateOnly), Notes: "Example order: replace with your own."})
	return err
}

func currencyFor(m cluster.Market) string {
	if m == cluster.Philippines {
		return "PHP"
	}
	return "INR"
}

// ---------- plumbing ----------

func (s *Server) today() time.Time {
	y, m, d := s.now().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// asOf reads the planning date, defaulting to today.
func (s *Server) asOf(r *http.Request) (time.Time, error) {
	t, err := cluster.ParseDate(r.URL.Query().Get("asOf"))
	if err != nil || !t.IsZero() {
		return t, err
	}
	return s.today(), nil
}

func csvHeaders(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
}

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("could not read the request: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
