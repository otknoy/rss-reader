package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type favoriteAPIStore struct {
	articleStore
	t      *testing.T
	result error
	calls  int
	value  bool
}

func (s *favoriteAPIStore) SetState(_ context.Context, id int64, kind string, value bool) error {
	if id != 42 || kind != "favorite" {
		s.t.Fatalf("SetState called with id=%d, kind=%q", id, kind)
	}
	s.calls++
	s.value = value
	return s.result
}

func TestSetArticleFavorite(t *testing.T) {
	for _, tc := range []struct {
		name, id, body string
		storeErr       error
		status         int
		calls          int
		favorite       bool
	}{
		{"add", "42", `{"favorite":true}`, nil, 204, 1, true},
		{"remove", "42", `{"favorite":false}`, nil, 204, 1, false},
		{"missing value", "42", `{}`, nil, 400, 0, false},
		{"null value", "42", `{"favorite":null}`, nil, 400, 0, false},
		{"trailing value", "42", `{"favorite":true} {}`, nil, 400, 0, false},
		{"invalid ID", "9223372036854775808", `{"favorite":true}`, nil, 400, 0, false},
		{"missing article", "42", `{"favorite":true}`, sql.ErrNoRows, 404, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &favoriteAPIStore{t: t, result: tc.storeErr}
			app := &application{articles: store}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/articles/"+tc.id+"/favorite", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			app.routes().ServeHTTP(w, r)
			if w.Code != tc.status || store.calls != tc.calls || store.value != tc.favorite {
				t.Fatalf("got status=%d calls=%d favorite=%t, want status=%d calls=%d favorite=%t",
					w.Code, store.calls, store.value, tc.status, tc.calls, tc.favorite)
			}
		})
	}
}
