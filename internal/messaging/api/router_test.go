package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// routerForTests is a router on nothing: each test sets the database, the
// Matrix client or the people records it needs.
func routerForTests(t *testing.T) *Router {
	t.Helper()
	return NewRouter(Options{})
}

func serve(router *Router, method, path, bearer string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(`{"value":"x"}`))
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

// testMatrixToken is the Matrix token the tests' stand-in Synapse expects.
const testMatrixToken = "the-matrix-token-under-test"
