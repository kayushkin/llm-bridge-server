package skills

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// theBytesOfAGzipHeader are not valid UTF-8, so encoding/json writes them as
// U+FFFD when they travel as a JSON string. One such scripts/*.tar.gz made
// 80,253 of the standalone store's 80,383 seed version rows, by bouncing
// between its real bytes and a damaged copy (skill-store@4292720).
var theBytesOfAGzipHeader = []byte{0x1f, 0x8b, 0x08, 0x00, 0xff, 0xc3, 0x28, 0x00, 'o', 'k'}

func TestABinarySeedFileTravelsWholeBothWays(t *testing.T) {
	s := openTestStore(t)
	skill := &Skill{SourceID: insertTestSource(t, s), Name: "binary-files", SkillMD: "# x"}
	if _, err := s.UpsertSkill(testContext, skill); err != nil {
		t.Fatal(err)
	}
	version, err := s.AppendSeedVersion(testContext, skill.ID, "scripts/archive.tar.gz", theBytesOfAGzipHeader, SeedSourceIngest, "", "")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerTestRoutes(mux, s)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	response, err := http.Get(fmt.Sprintf("%s/versions/%d/content", srv.URL, version.ID))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		ContentBase64 string `json:"content_base64"`
	}
	err = json.NewDecoder(response.Body).Decode(&payload)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := base64.StdEncoding.DecodeString(payload.ContentBase64); err != nil || !bytes.Equal(decoded, theBytesOfAGzipHeader) {
		t.Fatalf("content_base64 decodes to %x (%v), want %x", decoded, err, theBytesOfAGzipHeader)
	}

	// The same bytes sent back as drift are the same version, not a new one.
	status, body := postJSON(t, srv.URL+"/seed/drift", map[string]any{
		"machine_id": "m1", "skill_id": skill.ID, "relpath": "scripts/archive.tar.gz",
		"content_base64": base64.StdEncoding.EncodeToString(theBytesOfAGzipHeader),
	})
	if status != http.StatusOK {
		t.Fatalf("drift with content_base64 -> %d %s", status, body)
	}
	var drift SeedFileVersion
	if err := json.Unmarshal([]byte(body), &drift); err != nil {
		t.Fatal(err)
	}
	if drift.SHA256 != version.SHA256 {
		t.Errorf("the drift landed as %s, not the version it matches (%s)", drift.SHA256, version.SHA256)
	}

	status, body = postJSON(t, srv.URL+"/seed/drift", map[string]any{
		"machine_id": "m1", "skill_id": skill.ID, "relpath": "scripts/archive.tar.gz", "content_base64": "not base64!",
	})
	if status != http.StatusBadRequest {
		t.Errorf("drift with bad base64 -> %d %s, want 400", status, body)
	}
}
