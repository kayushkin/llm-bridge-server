package store

import (
	"testing"
	"time"
)

func TestBackgroundWorkPrincipalIfNoneKeepsTheFirstAndRecordReplacesIt(t *testing.T) {
	st := newTestStore(t)

	if _, found, err := st.BackgroundWorkPrincipalOf("reminder_coordinator"); err != nil || found {
		t.Fatalf("a fresh store names a principal: found=%v err=%v", found, err)
	}
	first, err := st.RecordBackgroundWorkPrincipalIfNone("reminder_coordinator", "principal_000010", BackgroundWorkTokenIssuer)
	if err != nil {
		t.Fatal(err)
	}
	if first.PrincipalID != "principal_000010" || first.RecordedBy != BackgroundWorkTokenIssuer {
		t.Fatalf("first record = %+v", first)
	}
	// A second "if none" leaves the first standing and answers it.
	standing, err := st.RecordBackgroundWorkPrincipalIfNone("reminder_coordinator", "principal_000011", BackgroundWorkTokenIssuer)
	if err != nil {
		t.Fatal(err)
	}
	if standing.PrincipalID != "principal_000010" {
		t.Fatalf("a later if-none replaced the principal: %+v", standing)
	}
	// An administrator's record replaces it.
	replaced, err := st.RecordBackgroundWorkPrincipal("reminder_coordinator", "principal_000012", "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	read, found, err := st.BackgroundWorkPrincipalOf("reminder_coordinator")
	if err != nil || !found {
		t.Fatalf("read back: found=%v err=%v", found, err)
	}
	if read.PrincipalID != "principal_000012" || read.RecordedBy != "principal_000001" || !read.RecordedAt.Equal(replaced.RecordedAt.Truncate(time.Microsecond)) {
		t.Fatalf("read back %+v, wrote %+v", read, replaced)
	}
}

func TestRevokeBackgroundWorkTokensRevokesOnlyEarlierBackgroundWorkTokens(t *testing.T) {
	st := newTestStore(t)

	administratorIssued := ServicePrincipalToken{PrincipalID: "principal_000020", Description: "a person issued this", CreatedBy: "principal_000001"}
	if err := st.InsertServicePrincipalToken(&administratorIssued, "hash-administrator"); err != nil {
		t.Fatal(err)
	}
	earlier := ServicePrincipalToken{PrincipalID: "principal_000020", Description: "background work", CreatedBy: BackgroundWorkTokenIssuer, BackgroundWorkTask: "model_poll"}
	if err := st.InsertServicePrincipalToken(&earlier, "hash-earlier"); err != nil {
		t.Fatal(err)
	}
	startOfThisProcess := time.Now()
	later := ServicePrincipalToken{PrincipalID: "principal_000020", Description: "background work", CreatedBy: BackgroundWorkTokenIssuer, BackgroundWorkTask: "model_poll"}
	if err := st.InsertServicePrincipalToken(&later, "hash-later"); err != nil {
		t.Fatal(err)
	}

	revoked, err := st.RevokeBackgroundWorkTokensIssuedBefore(startOfThisProcess, "the server started again")
	if err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0].ID != earlier.ID || revoked[0].RevokedBy != BackgroundWorkTokenIssuer || revoked[0].BackgroundWorkTask != "model_poll" {
		t.Fatalf("revoked %+v, want only %s", revoked, earlier.ID)
	}
	for _, kept := range []ServicePrincipalToken{administratorIssued, later} {
		read, err := st.GetServicePrincipalToken(kept.ID)
		if err != nil {
			t.Fatal(err)
		}
		if read.RevokedAt != nil {
			t.Errorf("%s (%s) was revoked", read.ID, read.Description)
		}
	}
	again, err := st.RevokeBackgroundWorkTokensIssuedBefore(startOfThisProcess, "the server started again")
	if err != nil || len(again) != 0 {
		t.Fatalf("a second revoke found %+v, err %v", again, err)
	}
}
