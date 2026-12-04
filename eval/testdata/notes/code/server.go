package notes

import (
	"context"
	"encoding/json"
	"net/http"
)

type userKey struct{}

// WithUser returns a context carrying the authenticated user.
func WithUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

func userFrom(r *http.Request) (string, bool) {
	u, ok := r.Context().Value(userKey{}).(string)
	return u, ok && u != ""
}

// requireUser rejects requests without an authenticated user.
func requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := userFrom(r); !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// Server serves the notes API.
type Server struct {
	store *Store
}

// NewServer returns a server backed by store.
func NewServer(store *Store) *Server { return &Server{store: store} }

// Routes registers every endpoint behind requireUser.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /notes", requireUser(s.handleCreate))
	mux.HandleFunc("GET /notes/{id}", requireUser(s.handleGet))
	mux.HandleFunc("GET /notes", requireUser(s.handleList))
	mux.HandleFunc("PUT /notes/{id}", requireUser(s.handleUpdate))
	mux.HandleFunc("DELETE /notes/{id}", requireUser(s.handleDelete))
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	user, _ := userFrom(r)
	var body struct{ Text string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	writeJSON(w, s.store.Create(user, body.Text))
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	user, _ := userFrom(r)
	n, err := s.store.Get(user, r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, n)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	user, _ := userFrom(r)
	writeJSON(w, s.store.ListByOwner(user))
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	user, _ := userFrom(r)
	var body struct{ Text string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	n, err := s.store.Update(user, r.PathValue("id"), body.Text)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, n)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	user, _ := userFrom(r)
	if err := s.store.Delete(user, r.PathValue("id")); err != nil {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
