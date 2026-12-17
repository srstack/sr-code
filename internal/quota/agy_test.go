package quota

import "testing"

func TestParseAgyUsage(t *testing.T) {
	snap, err := parseAgyUsage([]byte(`{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.75,"reset_time":"2026-12-24T13:38:22Z"}]}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Title != "Antigravity" || len(snap.Windows) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	w := snap.Windows[0]
	if w.Label != "Gemini Models · Weekly" || w.UsedPercent != 25 || w.ResetsAt != "2026-12-24T13:38:22Z" {
		t.Fatalf("window = %+v", w)
	}
}
