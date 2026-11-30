package principalclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// removeMemberStore answers like principal-store (bodies measured live on
// 2026-11-30): a group, a peer, and whatever memberships the test sets.
func removeMemberStore(t *testing.T, peerGroups string, deleteAnswer func(w http.ResponseWriter)) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /principals/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.PathValue("id") {
		case "principal_000152":
			_, _ = w.Write([]byte(`{"id":"principal_000152","kind":"group","acts_as_caller":false,"restricted_to_its_grants":false,"disabled_at":0,"members":[]}`))
		case "principal_000153":
			_, _ = w.Write([]byte(`{"id":"principal_000153","kind":"peer","acts_as_caller":true,"restricted_to_its_grants":true,"disabled_at":0,"groups":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found: principal ` + r.PathValue("id") + `"}`))
		}
	})
	mux.HandleFunc("GET /principals/{id}/groups", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("include_disabled") != "true" {
			t.Errorf("the read-back asked %s without include_disabled=true", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.PathValue("id") != "principal_000153" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found: principal ` + r.PathValue("id") + `"}`))
			return
		}
		_, _ = w.Write([]byte(peerGroups))
	})
	mux.HandleFunc("DELETE /principals/{group}/members/{member}", func(w http.ResponseWriter, r *http.Request) {
		deleteAnswer(w)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return New(server.URL)
}

func notAMember(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":"not a member: principal_000153 is not a member of principal_000152"}`))
}

func TestRemoveMemberCountsNotAMemberAsDone(t *testing.T) {
	client := removeMemberStore(t, `[]`, notAMember)
	if err := client.RemoveMember(context.Background(), "principal_000152", "principal_000153"); err != nil {
		t.Fatalf("removing a member already out of the group = %v, want nil", err)
	}
}

func TestRemoveMemberKeepsEveryOther404AnError(t *testing.T) {
	plainRouteMissing := func(w http.ResponseWriter) { http.NotFound(w, nil) }
	for _, c := range []struct {
		name, groupID, memberID, peerGroups string
		deleteAnswer                        func(http.ResponseWriter)
		want                                string
	}{
		{"the group is missing", "principal_000999", "principal_000153", `[]`, notAMember, "reading the group back"},
		{"the group is not a group", "principal_000153", "principal_000153", `[]`, notAMember, "not a group"},
		{"the member is missing", "principal_000152", "principal_000998", `[]`, notAMember, "groups back"},
		{"the member is still in the group", "principal_000152", "principal_000153", `[{"id":"principal_000152","kind":"group"}]`, notAMember, "not a member of principal_000152"},
		{"the route does not exist", "principal_000152", "principal_000153", `[]`, plainRouteMissing, "404 page not found"},
	} {
		client := removeMemberStore(t, c.peerGroups, c.deleteAnswer)
		err := client.RemoveMember(context.Background(), c.groupID, c.memberID)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want an error naming %q", c.name, err, c.want)
		}
	}
}
