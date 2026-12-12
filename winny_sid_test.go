package main

import "testing"

// Sid's three example positions (2026-12-11 screenshots): opp average and
// bingo % as shown; scores stand in for equity (in the third, HAEM D4 is
// 13 behind HA(E)MIN, as Sid described).
func TestSid1Examples(t *testing.T) {
	cases := []struct {
		name  string
		ahead bool
		want  int
		cands []sid1Cand
	}{
		{"Y(E)W stands out", false, 4, []sid1Cand{
			{1, 28, 37.5, 17, false}, {2, 29, 41.8, 19, false}, {3, 26, 35.3, 20, false}, {4, 22, 36.0, 16, false},
			{5, 17, 32.6, 14, false}, {6, 22, 39.4, 21, false}, {7, 29, 38.8, 18, false},
		}},
		{"SUBSITE 11C, best defense among bingos", false, 1, []sid1Cand{
			{1, 76, 38.9, 14, false}, {2, 76, 35.9, 15, false}, {3, 76, 43.4, 16, false}, {4, 76, 43.6, 19, false},
			{5, 73, 40.1, 19, false}, {6, 72, 42.0, 18, false}, {7, 70, 38.6, 17, false},
		}},
		{"HAEM D4 when ahead", true, 1, []sid1Cand{
			{1, 50, 46.8, 21, false}, {2, 37, 35.6, 15, false}, {3, 34, 43.5, 19, false}, {4, 30, 38.4, 18, false},
			{5, 30, 36.1, 15, false}, {6, 36, 39.2, 20, false}, {7, 29, 42.9, 17, false},
		}},
		{"...but HA(E)MIN when behind (nothing else within 10)", false, 0, []sid1Cand{
			{1, 50, 46.8, 21, false}, {2, 37, 35.6, 15, false}, {3, 34, 43.5, 19, false}, {4, 30, 38.4, 18, false},
			{5, 30, 36.1, 15, false}, {6, 36, 39.2, 20, false}, {7, 29, 42.9, 17, false},
		}},
		{"standout pair split top/bottom 5 takes the top 5", false, 1, []sid1Cand{
			{1, 30, 40, 20, false}, {2, 29, 30, 10, false}, {3, 28, 41, 20, false}, {4, 27, 40, 21, false},
			{5, 26, 42, 22, false}, {6, 15, 29, 9, false}, {7, 14, 40, 20, false},
		}},
	}
	// sid2: no rule 2. APERCU over APERCUS (game 141); FON case plays OF.
	if got, why := sidChoose([]sid1Cand{{1, 47.9, 37.8, 12, false}, {2, 42.1, 37.7, 12, false}, {3, 36.9, 38.2, 13, false}}, false, "sid2"); got != 0 {
		t.Errorf("sid2 APERCU: picked #%d (%s)", got+1, why)
	}
	if got, why := sidChoose([]sid1Cand{{1, 50, 46.8, 21, false}, {2, 37, 35.6, 15, false}, {3, 34, 43.5, 19, false}}, true, "sid2"); got != 1 {
		t.Errorf("sid2 HAEM ahead: picked #%d (%s)", got+1, why)
	}
	// sid3: the ratio rule on Sid's examples.
	sid3 := []struct {
		name  string
		ahead bool
		want  int
		cands []sid1Cand
	}{
		{"ZA over AZOTED", false, 1, []sid1Cand{{1, 60.2, 40.2, 19, false}, {2, 58.3, 32.2, 11, false}, {3, 50.1, 40.5, 21, false}, {4, 46.5, 37.7, 17, false}, {5, 45.9, 33.2, 12, false}, {6, 45.8, 32.2, 11, false}}},
		{"SUBSITE 11C over BUSIEST 11D", false, 1, []sid1Cand{{1, 76, 38.9, 14, false}, {2, 76, 35.9, 15, false}, {3, 76, 43.4, 16, false}, {4, 76, 43.6, 19, false}, {5, 73, 40.1, 19, false}, {6, 72, 42.0, 18, false}, {7, 70, 38.6, 17, false}}},
		{"APERCU stays", false, 0, []sid1Cand{{1, 47.9, 37.8, 12, false}, {2, 42.1, 37.7, 12, false}, {3, 36.9, 38.2, 13, false}}},
		{"FARO, not FAIR (TRIGO is #1)", false, 1, []sid1Cand{{1, 18.5, 41.3, 25, false}, {2, 17.4, 37.7, 20, false}, {3, 14.2, 37.4, 22, false}, {4, 14.1, 41.0, 25, false}, {5, 12.7, 36.9, 20, false}, {6, 11.5, 43.1, 19, false}, {7, 11.0, 43.0, 20, false}, {8, 11.0, 42.8, 22, false}, {9, 11.0, 45.7, 16, false}, {10, 10.0, 36.5, 22, false}}},
		{"OF stays", false, 0, []sid1Cand{{1, 38.8, 33.7, 14, false}, {2, 33.5, 38.1, 14, false}, {10, 31.7, 30.1, 14, false}}},
		{"Y(E)W still a standout", false, 4, []sid1Cand{{1, 28, 37.5, 17, false}, {2, 29, 41.8, 19, false}, {3, 26, 35.3, 20, false}, {4, 22, 36.0, 16, false}, {5, 17, 32.6, 14, false}, {6, 22, 39.4, 21, false}, {7, 29, 38.8, 18, false}}},
		{"DISCING 86 over DISCHING 66 (two bingos)", false, 0, []sid1Cand{{1, 86, 42.1, 21, false}, {2, 66, 41.6, 19, false}}},
		{"HAEM when ahead", true, 1, []sid1Cand{{1, 50, 46.8, 21, false}, {2, 37, 35.6, 15, false}, {3, 34, 43.5, 19, false}, {4, 30, 38.4, 18, false}, {5, 30, 36.1, 15, false}, {6, 36, 39.2, 20, false}, {7, 29, 42.9, 17, false}}},
	}
	for _, c := range sid3 {
		got, why := sidChoose(c.cands, c.ahead, "sid3")
		if got != c.want {
			t.Errorf("sid3 %s: picked #%d (%s), want #%d", c.name, got+1, why, c.want+1)
		} else {
			t.Logf("sid3 %s: #%d (%s)", c.name, got+1, why)
		}
	}
	// sid7: standout limits.
	sid7 := []struct {
		name  string
		want  int
		cands []sid1Cand
	}{
		{"COLLIEd, not OLEIC (passes up a bingo, 15.8 behind)", 0, []sid1Cand{
			{1, 69, 35.2, 10, true}, {2, 69, 45.9, 13, true}, {3, 69, 36.0, 11, true}, {4, 69, 35.4, 12, true}, {5, 68, 35.7, 16, true},
			{6, 67, 41.8, 13, true}, {7, 67, 39.2, 14, true}, {8, 67, 42.2, 14, true}, {9, 67, 39.5, 13, true}, {10, 53.2, 31.3, 8, false}}},
		{"no OX over CAREX (19.9 behind)", 0, []sid1Cand{
			{1, 62.9, 40.7, 27, false}, {2, 58.8, 40.7, 27, false}, {3, 58.5, 42.8, 27, false}, {4, 48.4, 42.8, 27, false}, {5, 45.4, 42.8, 27, false},
			{6, 44.5, 55.6, 76, false}, {7, 43.0, 33.1, 0, false}, {8, 42.4, 43.0, 27, false}, {9, 42.0, 50.5, 54, false}, {10, 42.0, 48.6, 49, false}}},
		{"REMOVING, not VENOMING (17 behind)", 0, []sid1Cand{{1, 87, 42.1, 16, true}, {2, 70, 42.6, 20, true}, {3, 70, 39.1, 14, true}}},
		{"Y(E)W still a standout (11 behind)", 4, []sid1Cand{
			{1, 28, 37.5, 17, false}, {2, 29, 41.8, 19, false}, {3, 26, 35.3, 20, false}, {4, 22, 36.0, 16, false},
			{5, 17, 32.6, 14, false}, {6, 22, 39.4, 21, false}, {7, 29, 38.8, 18, false}}},
	}
	gnaw := []sid1Cand{{1, 63, 36.9, 16, true}, {2, 62, 49.3, 18, true}, {3, 53.3, 30.2, 8, false}, {4, 51.7, 36.3, 16, false}, {5, 49.1, 38.2, 19, false},
		{6, 48.3, 35.5, 16, false}, {7, 47.8, 31.0, 9, false}, {8, 46.1, 35.1, 14, false}, {9, 45.7, 35.0, 18, false}, {10, 43.1, 41.2, 18, false}}
	if got, why := sidChoose(gnaw, false, "sid8"); got != 2 {
		t.Errorf("sid8 GNAW over WARGAmER: picked #%d (%s)", got+1, why)
	}
	for _, algo := range []string{"sid7", "sid8"} {
		for _, c := range sid7 {
			got, why := sidChoose(c.cands, false, algo)
			if got != c.want {
				t.Errorf("%s %s: picked #%d (%s), want #%d", algo, c.name, got+1, why, c.want+1)
			}
		}
	}
	for _, c := range sid7 {
		got, why := sidChoose(c.cands, false, "sid7")
		if got != c.want {
			t.Errorf("sid7 %s: picked #%d (%s), want #%d", c.name, got+1, why, c.want+1)
		} else {
			t.Logf("sid7 %s: #%d (%s)", c.name, got+1, why)
		}
	}
	for _, c := range cases {
		got, why := sid1Choose(c.cands, c.ahead)
		if got != c.want {
			t.Errorf("%s: picked #%d (%s), want #%d", c.name, got+1, why, c.want+1)
		} else {
			t.Logf("%s: #%d (%s)", c.name, got+1, why)
		}
	}
}
