package skills

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// newStandaloneDatabase writes a SQLite file the way the standalone store kept
// one, with a few made-up rows: two sources, three skills with NULLs where the
// old schema allowed them (one SKILL.md holding a NUL and a byte that is not
// UTF-8), an installation, seed versions holding bytes, two
// machine profiles and seed state pointing at a version, gaps in every
// numbering, and a sqlite_sequence above the last skill (the newest was
// deleted).
func newStandaloneDatabase(t *testing.T, extraStatements ...string) string {
	t.Helper()
	schema, err := os.ReadFile(filepath.Join("testdata", "standalone_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "skill-store.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatalf("standalone schema: %v", err)
	}
	statements := []string{
		`INSERT INTO sources (id, name, kind, local_path, repo_url, branch, subpath, trust_tier, license, last_synced_at, last_commit, last_skill_count, enabled, created_at, updated_at)
			VALUES (1, 'upstream', 'git', '', 'https://example.invalid/skills.git', 'main', 'skills', 'official', NULL, 1800000100, 'abc123', 2, 1, 1800000000, 1800000100)`,
		`INSERT INTO sources (id, name, kind, local_path, repo_url, branch, subpath, trust_tier, license, last_synced_at, last_commit, last_skill_count, enabled, created_at, updated_at)
			VALUES (3, 'authored', 'local', '/srv/authored', '', 'main', '', 'personal', 'MIT', NULL, NULL, 1, 0, 1800000200, 1800000200)`,
		`INSERT INTO skills VALUES (2, 1, 'alpha', 'Alpha', 'the first skill', '---\nname: alpha\n---\nbody', 'skills/alpha', 'abc123', 'hash-a', 1, '["go","test"]', 1, 1800000000, 1800000100)`,
		`INSERT INTO skills VALUES (5, 1, 'beta', NULL, NULL, '---\nname: beta\n---\n', 'skills/beta', NULL, 'hash-b', 0, NULL, 0, 1800000000, 1800000000)`,
		`INSERT INTO skills VALUES (6, 3, 'gamma', '', '', CAST(X'67616D6D6120626F647900FF' AS TEXT), 'gamma', '', 'hash-c', 0, '', 1, 1800000200, 1800000200)`,
		`UPDATE sqlite_sequence SET seq = 9 WHERE name = 'skills'`,
		`INSERT INTO installations VALUES (2, '/home/someone/.claude/skills/alpha', 1800000300)`,
		`INSERT INTO seed_file_versions VALUES (4, 2, 'SKILL.md', '2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824', 5, X'68656C6C6F', 'ingest', NULL, NULL, 1800000300)`,
		`INSERT INTO seed_file_versions VALUES (7, 2, 'SKILL.md', '47ffa3ea45a70b8a41c2c0825df323c00a8b7a01c1ea06083cc41dddcc001123', 3, X'00FF01', 'runner-drift', 'machine-a', 'edited there', 1800000400)`,
		`INSERT INTO seed_file_versions VALUES (8, 2, 'empty.txt', 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855', 0, X'', 'ingest', NULL, NULL, 1800000400)`,
		`INSERT INTO machine_seed_profiles VALUES ('machine-a', 1, 1800000300, 1800000300)`,
		`INSERT INTO machine_seed_profiles VALUES ('machine-b', 0, 1800000300, 1800000500)`,
		`INSERT INTO machine_seed_state VALUES ('machine-a', 2, 'SKILL.md', 'sha-two', 1800000400, 7, 1800000350)`,
		`INSERT INTO machine_seed_state VALUES ('machine-b', 2, 'SKILL.md', NULL, NULL, NULL, NULL)`,
	}
	for _, statement := range append(statements, extraStatements...) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return path
}

func TestImportCopiesEveryRowAsItWasAndNumbersOnAfterIt(t *testing.T) {
	s := newTestStore(t)
	counts, err := ImportStandaloneDatabase(testContext, s.db, newStandaloneDatabase(t))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if counts.RowsDroppedOnPurpose["seed_file_versions"] != 0 || len(counts.SeedFileVersionsPerFile) != 2 {
		t.Fatalf("dropped = %v, per file = %+v; want nothing dropped from two files", counts.RowsDroppedOnPurpose, counts.SeedFileVersionsPerFile)
	}
	counts.RowsDroppedOnPurpose, counts.SeedFileVersionsPerFile = nil, nil
	want := ImportCounts{Sources: 2, Skills: 3, Installations: 1, SeedFileVersionsRead: 3, SeedFileVersions: 3, SeedFileVersionBytes: 8,
		MachineSeedProfiles: 2, MachineSeedStates: 2, LastSourceID: 3, LastSkillID: 9, LastSeedFileVersionID: 8}
	if !reflect.DeepEqual(counts, want) {
		t.Fatalf("counts = %+v, want %+v", counts, want)
	}

	sources, err := s.ListSources(testContext)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0].Name != "authored" || sources[0].ID != 3 || sources[0].Enabled ||
		sources[0].License != "MIT" || sources[0].LastSyncedAt != 0 || sources[0].Kind != SourceKindLocal ||
		sources[1].Name != "upstream" || !sources[1].Enabled || sources[1].LastCommit != "abc123" || sources[1].LastSkillCount != 2 {
		t.Fatalf("sources = %+v", sources)
	}

	alpha, err := s.GetSkill(testContext, 2)
	if err != nil {
		t.Fatal(err)
	}
	if alpha.Name != "alpha" || alpha.SourceName != "upstream" || alpha.DisplayName != "Alpha" || alpha.SkillMD != "---\\nname: alpha\\n---\\nbody" ||
		strings.Join(alpha.Tags, ",") != "go,test" || !alpha.Installed || alpha.InstallPath != "/home/someone/.claude/skills/alpha" ||
		alpha.InstalledAt != 1800000300 || alpha.ContentHash != "hash-a" || alpha.FileCount != 1 || !alpha.Enabled {
		t.Fatalf("alpha = %+v", alpha)
	}
	beta, err := s.GetSkill(testContext, 5)
	if err != nil {
		t.Fatal(err)
	}
	if beta.DisplayName != "" || beta.Description != "" || beta.Tags != nil || beta.Enabled || beta.Installed {
		t.Fatalf("beta = %+v", beta)
	}

	// A SKILL.md holding a NUL and a byte that is not UTF-8 is copied as its
	// bytes: a live skill ends in a NUL, which a text column refuses.
	gamma, err := s.GetSkill(testContext, 6)
	if err != nil {
		t.Fatal(err)
	}
	if gamma.SkillMD != "gamma body\x00\xff" {
		t.Fatalf("gamma's SKILL.md = %q, want its bytes, NUL and 0xff included", gamma.SkillMD)
	}

	drift, err := s.GetSeedVersion(testContext, 7)
	if err != nil {
		t.Fatal(err)
	}
	if drift.MachineID != "machine-a" || drift.Note != "edited there" || drift.Source != SeedSourceRunnerDrift || drift.Size != 3 {
		t.Fatalf("version 7 = %+v", drift)
	}
	content, err := s.ReadSeedVersionContent(testContext, 7)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "\x00\xff\x01" {
		t.Fatalf("version 7 bytes = %q, want 00 ff 01", content)
	}
	empty, err := s.ReadSeedVersionContent(testContext, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("version 8 bytes = %q, want none", empty)
	}

	profile, err := s.GetSeedProfile(testContext, "machine-b")
	if err != nil {
		t.Fatal(err)
	}
	if profile.Enabled || profile.UpdatedAt != 1800000500 {
		t.Fatalf("machine-b profile = %+v", profile)
	}
	var pushed sql.NullInt64
	if err := s.db.QueryRow(`SELECT last_pushed_version_id FROM machine_seed_state WHERE machine_id='machine-a'`).Scan(&pushed); err != nil {
		t.Fatal(err)
	}
	if pushed.Int64 != 7 {
		t.Fatalf("machine-a last pushed version = %v, want 7", pushed)
	}

	// Numbering goes on past every number the standalone store handed out,
	// including the deleted skill 9.
	next := &Skill{SourceID: 1, Name: "delta", SkillMD: "delta"}
	if _, err := s.UpsertSkill(testContext, next); err != nil {
		t.Fatal(err)
	}
	if next.ID != 10 {
		t.Fatalf("the next skill got id %d, want 10", next.ID)
	}
	source := &Source{Name: "another", RepoURL: "https://example.invalid/more.git"}
	if err := s.UpsertSource(testContext, source); err != nil {
		t.Fatal(err)
	}
	if source.ID != 4 {
		t.Fatalf("the next source got id %d, want 4", source.ID)
	}
	version, err := s.AppendSeedVersion(testContext, 2, "new.txt", []byte("new"), SeedSourceIngest, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if version.ID != 9 {
		t.Fatalf("the next version got id %d, want 9", version.ID)
	}
}

// A file whose version history flips between two contents keeps, per file,
// the first row of each content, the newest row by created_at (not by id),
// and a row machine_seed_state points at; the rest are dropped and counted,
// and the kept rows keep their ids.
func TestImportDropsRepeatedSeedFileVersionsAndKeepsTheRowsThatMatter(t *testing.T) {
	const real, damaged = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", "47ffa3ea45a70b8a41c2c0825df323c00a8b7a01c1ea06083cc41dddcc001123"
	path := newStandaloneDatabase(t,
		`INSERT INTO seed_file_versions VALUES (10, 2, 'tool.tar.gz', '`+real+`', 5, X'68656C6C6F', 'ingest', NULL, NULL, 1800000100)`,
		`INSERT INTO seed_file_versions VALUES (11, 2, 'tool.tar.gz', '`+damaged+`', 3, X'00FF01', 'runner-drift', 'machine-a', NULL, 1800000110)`,
		`INSERT INTO seed_file_versions VALUES (12, 2, 'tool.tar.gz', '`+real+`', 5, X'68656C6C6F', 'ingest', NULL, NULL, 1800000120)`,
		`INSERT INTO seed_file_versions VALUES (13, 2, 'tool.tar.gz', '`+damaged+`', 3, X'00FF01', 'runner-drift', 'machine-a', NULL, 1800000130)`,
		`INSERT INTO seed_file_versions VALUES (14, 2, 'tool.tar.gz', '`+real+`', 5, X'68656C6C6F', 'ingest', NULL, NULL, 1800000140)`,
		`INSERT INTO seed_file_versions VALUES (15, 2, 'tool.tar.gz', '`+damaged+`', 3, X'00FF01', 'runner-drift', 'machine-a', NULL, 1800000150)`,
		`INSERT INTO seed_file_versions VALUES (16, 2, 'tool.tar.gz', '`+real+`', 5, X'68656C6C6F', 'ingest', NULL, NULL, 1800000090)`,
		`INSERT INTO machine_seed_state VALUES ('machine-a', 2, 'tool.tar.gz', '`+damaged+`', 1800000130, 13, 1800000130)`,
	)
	s := newTestStore(t)
	counts, err := ImportStandaloneDatabase(testContext, s.db, path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if counts.SeedFileVersionsRead != 10 || counts.SeedFileVersions != 7 || counts.SeedFileVersionsDropped != 3 ||
		counts.SeedFileVersionBytesDropped != 15 || counts.RowsDroppedOnPurpose["seed_file_versions"] != 3 || counts.LastSeedFileVersionID != 16 {
		t.Fatalf("counts = %+v", counts)
	}
	var tool *SeedFileVersionsOfOneFile
	for i, file := range counts.SeedFileVersionsPerFile {
		if file.SkillID == 2 && file.Relpath == "tool.tar.gz" {
			tool = &counts.SeedFileVersionsPerFile[i]
		}
	}
	if tool == nil || *tool != (SeedFileVersionsOfOneFile{SkillID: 2, Relpath: "tool.tar.gz", RowsRead: 7, DistinctContents: 2, RowsKept: 4, RowsDropped: 3, BytesDropped: 15}) {
		t.Fatalf("tool.tar.gz = %+v", tool)
	}
	var kept []int64
	rows, err := s.db.Query(`SELECT id FROM seed_file_versions WHERE relpath = 'tool.tar.gz' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, id)
	}
	if fmt.Sprint(kept) != "[10 11 13 15]" {
		t.Fatalf("kept versions %v, want [10 11 13 15]: the first of each content, the one machine_seed_state points at, and the newest", kept)
	}
	latest, err := s.LatestSeedVersion(testContext, 2, "tool.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != 15 {
		t.Fatalf("the newest version after the import is %d, want 15", latest.ID)
	}
	version, err := s.AppendSeedVersion(testContext, 2, "tool.tar.gz", []byte("hello"), SeedSourceIngest, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if version.ID != 17 {
		t.Fatalf("the next version got id %d, want 17: no dropped id is handed out again", version.ID)
	}
}

func TestImportRefusesAVersionWhoseBytesDoNotHashToItsSHA256(t *testing.T) {
	path := newStandaloneDatabase(t,
		`INSERT INTO seed_file_versions VALUES (10, 2, 'tool.tar.gz', '2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824', 5, X'68656C6C70', 'ingest', NULL, NULL, 1800000100)`)
	s := newTestStore(t)
	if _, err := ImportStandaloneDatabase(testContext, s.db, path); err == nil || !strings.Contains(err.Error(), "version 10") {
		t.Fatalf("import of a version with a wrong sha256: err = %v, want a refusal naming version 10", err)
	}
	var held int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM seed_file_versions`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Fatalf("the module holds %d versions after a refused import, want none", held)
	}
}

func TestImportRefusesAModuleThatAlreadyHoldsRows(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertSource(testContext, &Source{Name: "already-here", RepoURL: "https://example.invalid/x.git"}); err != nil {
		t.Fatal(err)
	}
	_, err := ImportStandaloneDatabase(testContext, s.db, newStandaloneDatabase(t))
	if err == nil || !strings.Contains(err.Error(), "already holds 1 rows in sources") {
		t.Fatalf("import into a module holding a source: %v, want a refusal", err)
	}
}

func TestImportRefusesAColumnItDoesNotKnow(t *testing.T) {
	s := newTestStore(t)
	_, err := ImportStandaloneDatabase(testContext, s.db, newStandaloneDatabase(t, `ALTER TABLE skills ADD COLUMN rating INTEGER`))
	if err == nil || !strings.Contains(err.Error(), "table skills has columns") {
		t.Fatalf("import of a skills table with an unknown column: %v, want a refusal", err)
	}
	var held int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sources`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Fatalf("a refused import left %d sources", held)
	}
}

func TestImportRefusesAFlagThatIsNeitherZeroNorOne(t *testing.T) {
	s := newTestStore(t)
	_, err := ImportStandaloneDatabase(testContext, s.db, newStandaloneDatabase(t, `UPDATE skills SET enabled = 2 WHERE id = 6`))
	if err == nil || !strings.Contains(err.Error(), "skill 6 (gamma) has enabled = 2") {
		t.Fatalf("import of enabled = 2: %v, want a refusal", err)
	}
	var held int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM skills`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Fatalf("a refused import left %d skills; it must copy everything or nothing", held)
	}
}

func TestImportRefusesAFileThatIsNotASkillStore(t *testing.T) {
	s := newTestStore(t)
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := ImportStandaloneDatabase(testContext, s.db, path); err == nil || !strings.Contains(err.Error(), "not a skill-store database") {
		t.Fatalf("import of another database: %v, want a refusal", err)
	}
}
