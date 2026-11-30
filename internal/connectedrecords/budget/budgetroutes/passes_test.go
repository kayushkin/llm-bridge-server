package budgetroutes

import "testing"

func TestPassesRefuseSettingsThatCouldNotRun(t *testing.T) {
	for name, settings := range map[string]passSettings{
		"bank sync with Plaid off": {owners: []string{"principal_000001"}, interval: 1, bankSync: true},
		"trips with no markers":    {owners: []string{"principal_000001"}, interval: 1, trips: true, tripTimeZoneName: "UTC", tripLookbackDays: 1, locationStoreIsServed: true},
		"trips with no time zone":  {owners: []string{"principal_000001"}, interval: 1, trips: true, tripHomeMarkers: []string{"HOME TOWN"}, tripLookbackDays: 1, locationStoreIsServed: true},
		"a bad owner":              {owners: []string{"someone"}, interval: 1, interests: true},
	} {
		if err := checkPassSettings(settings); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := checkPassSettings(passSettings{}); err != nil {
		t.Errorf("every pass off: %v", err)
	}
}
