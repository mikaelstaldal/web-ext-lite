// Package amotest is a fake addons.mozilla.org signing API for tests.
package amotest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Server is a fake AMO. Its API is at URL + "/api/v5/".
type Server struct {
	*httptest.Server
	APIKey, APISecret string
	// Invalid makes validation fail.
	Invalid bool
	// NeverSigned makes approval never finish.
	NeverSigned bool
	// StatusDelay delays answers about a version's status.
	StatusDelay time.Duration

	mu        sync.Mutex
	uploads   int
	submitted []map[string]any
	sources   []string
	polls     map[string]int
	errors    []string
}

// New starts a fake AMO.
func New(apiKey, apiSecret string) *Server {
	s := &Server{APIKey: apiKey, APISecret: apiSecret, polls: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// APIURL returns the API base URL.
func (s *Server) APIURL() string {
	return s.URL + "/api/v5/"
}

// Uploads returns how many packages were uploaded.
func (s *Server) Uploads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploads
}

// Submitted returns the bodies of the version submissions.
func (s *Server) Submitted() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.submitted...)
}

// Sources returns the file names of the uploaded source archives.
func (s *Server) Sources() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sources...)
}

// Errors returns problems seen in the requests, such as bad tokens.
func (s *Server) Errors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.errors...)
}

func (s *Server) fail(w http.ResponseWriter, status int, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	s.errors = append(s.errors, msg)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": msg})
}

func (s *Server) checkToken(header string) string {
	token, ok := strings.CutPrefix(header, "JWT ")
	if !ok {
		return "no JWT authorization"
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "malformed token"
	}
	mac := hmac.New(sha256.New, []byte(s.APISecret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return "bad signature"
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "bad payload"
	}
	var claims struct {
		Iss string `json:"iss"`
		Jti string `json:"jti"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "bad claims"
	}
	if claims.Iss != s.APIKey || claims.Jti == "" || claims.Exp <= claims.Iat || claims.Exp-claims.Iat > 300 {
		return fmt.Sprintf("bad claims %+v", claims)
	}
	return ""
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/files/signed-1.0.xpi" {
		if r.Header.Get("Authorization") == "" {
			s.fail(w, http.StatusUnauthorized, "download without token")
			return
		}
		_, _ = io.WriteString(w, "signed xpi")
		return
	}
	if problem := s.checkToken(r.Header.Get("Authorization")); problem != "" {
		s.fail(w, http.StatusUnauthorized, "%s", problem)
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v5/addons/")
	if !ok {
		s.fail(w, http.StatusNotFound, "unknown path %s", r.URL.Path)
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == http.MethodPost && path == "upload/":
		if err := r.ParseMultipartForm(10 << 20); err != nil {
			s.fail(w, http.StatusBadRequest, "bad form: %v", err)
			return
		}
		if r.FormValue("channel") == "" || r.MultipartForm.File["upload"] == nil {
			s.fail(w, http.StatusBadRequest, "missing channel or upload")
			return
		}
		s.uploads++
		w.WriteHeader(http.StatusCreated)
		reply(map[string]any{"uuid": fmt.Sprintf("uuid%d", s.uploads), "processed": false})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "upload/"):
		s.polls[path]++
		processed := s.polls[path] > 1
		reply(map[string]any{"uuid": strings.Trim(strings.TrimPrefix(path, "upload/"), "/"),
			"processed": processed, "valid": processed && !s.Invalid,
			"validation": map[string]any{"errors": 1, "messages": []string{"bad thing"}}})
	case r.Method == http.MethodPut && strings.HasPrefix(path, "addon/"):
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.fail(w, http.StatusBadRequest, "bad JSON: %v", err)
			return
		}
		version, _ := body["version"].(map[string]any)
		for _, earlier := range s.submitted {
			if ev, _ := earlier["version"].(map[string]any); ev["upload"] == version["upload"] {
				s.fail(w, http.StatusBadRequest, "upload %v was already submitted", version["upload"])
				return
			}
		}
		s.submitted = append(s.submitted, body)
		reply(map[string]any{"guid": strings.Trim(strings.TrimPrefix(path, "addon/"), "/"),
			"version": map[string]any{"id": 42, "edit_url": s.URL + "/edit/42"}})
	case r.Method == http.MethodPatch && strings.HasSuffix(path, "/versions/42/"):
		if err := r.ParseMultipartForm(10 << 20); err != nil || r.MultipartForm.File["source"] == nil {
			s.fail(w, http.StatusBadRequest, "missing source")
			return
		}
		s.sources = append(s.sources, r.MultipartForm.File["source"][0].Filename)
		reply(map[string]any{"id": 42})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/versions/42/"):
		if s.StatusDelay > 0 {
			s.mu.Unlock()
			select {
			case <-r.Context().Done():
			case <-time.After(s.StatusDelay):
			}
			s.mu.Lock()
		}
		s.polls[path]++
		if s.polls[path] < 2 || s.NeverSigned {
			reply(map[string]any{"id": 42, "file": map[string]any{"status": "unreviewed"}})
			return
		}
		reply(map[string]any{"id": 42, "file": map[string]any{"status": "public",
			"url": s.URL + "/files/signed-1.0.xpi"}})
	default:
		s.fail(w, http.StatusNotFound, "unexpected %s %s", r.Method, r.URL.Path)
	}
}
