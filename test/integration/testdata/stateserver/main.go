// Command stateserver is the HTTP backend of Terraform for the integration
// tests: it keeps the state of each path in memory, locks it with LOCK and
// UNLOCK, and reports the locks at /stats. It listens on port 8080.
package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
	"time"
)

type server struct {
	mutex  sync.Mutex
	states map[string][]byte
	locked map[string]bool
	// locks counts the LOCK requests that succeeded.
	locks int
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	switch {
	case r.URL.Path == "/stats":
		_ = json.NewEncoder(w).Encode(map[string]int{"locks": s.locks, "held": len(s.locked)})
	case r.Method == http.MethodGet:
		state, found := s.states[r.URL.Path]

		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		_, _ = w.Write(state)
	case r.Method == http.MethodPost:
		body, err := io.ReadAll(r.Body)

		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		s.states[r.URL.Path] = body
	case r.Method == "LOCK":
		if s.locked[r.URL.Path] {
			w.WriteHeader(http.StatusLocked)
			return
		}

		s.locked[r.URL.Path] = true
		s.locks++
	case r.Method == "UNLOCK":
		delete(s.locked, r.URL.Path)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func main() {
	handler := &server{states: map[string][]byte{}, locked: map[string]bool{}}
	httpServer := &http.Server{Addr: ":8080", Handler: handler, ReadHeaderTimeout: 10 * time.Second}

	log.Fatal(httpServer.ListenAndServe())
}
