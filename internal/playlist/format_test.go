package playlist

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"webradio-station-manager/internal/radio"
)

func TestParseAndSerializeRoundTrip(t *testing.T) {
	input := strings.Join([]string{
		"\xef\xbb\xbf#FUSIONBEAT_PLAYLIST_V3",
		"# comment line preserved? skipped on parse",
		"Bartók Rádió\thttps://icast.connectmedia.hu/4741/mr3.mp3\t1\t\t",
		"Petőfi Rádió\thttps://icast.connectmedia.hu/4738/mr2.mp3\t1\tpop\t198",
		"SomaFM Groove Salad\thttps://ice1.somafm.com/groovesalad-128-mp3\t0\tJazz\thttps://ice1.somafm.com/status-json.xsl?mount=/groovesalad-128-mp3",
		"Space In Path\thttps://example.org/my%20stream.mp3\t0\tDrumAndBass\thttps://example.org/status.xsl?mount=/my%20stream",
		"",
	}, "\r\n")

	parsed, err := Parse(input)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !parsed.Valid {
		t.Fatalf("expected valid playlist, got issues: %+v", parsed.Issues)
	}
	if !parsed.HasV3Header || parsed.SchemaHeader != SchemaHeaderV3 {
		t.Fatalf("expected V3 header, got has=%v header=%q", parsed.HasV3Header, parsed.SchemaHeader)
	}
	if parsed.RowCount != 4 || len(parsed.Stations) != 4 {
		t.Fatalf("expected 4 stations, got %d", len(parsed.Stations))
	}
	if parsed.Stations[1].Genre != "Pop" {
		t.Errorf("expected canonical genre Pop, got %q", parsed.Stations[1].Genre)
	}
	if parsed.Stations[2].MetaSource != "https://ice1.somafm.com/status-json.xsl?mount=/groovesalad-128-mp3" {
		t.Errorf("unexpected metaSource: %q", parsed.Stations[2].MetaSource)
	}

	out, err := Serialize(parsed.Stations)
	if err != nil {
		t.Fatalf("Serialize failed: %v", err)
	}
	wantPrefix := SchemaHeaderV3 + "\n"
	if !strings.HasPrefix(out, wantPrefix) {
		t.Fatalf("serialized output missing V3 header: %q", out)
	}
	if strings.Contains(out, "\r") {
		t.Fatalf("serialized output should use LF endings")
	}

	// Verify exact 5 columns per row on re-parse.
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines (header + 4 rows), got %d", len(lines))
	}
	for i := 1; i < len(lines); i++ {
		if cols := strings.Split(lines[i], "\t"); len(cols) != 5 {
			t.Errorf("line %d has %d columns, want 5: %q", i+1, len(cols), lines[i])
		}
	}

	reparsed, err := Parse(out)
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	if !reparsed.Valid || len(reparsed.Stations) != len(parsed.Stations) {
		t.Fatalf("re-parse mismatch: valid=%v count=%d issues=%+v", reparsed.Valid, len(reparsed.Stations), reparsed.Issues)
	}
	for i := range parsed.Stations {
		if !reflect.DeepEqual(reparsed.Stations[i], parsed.Stations[i]) {
			t.Errorf("station[%d] mismatch: got %+v, want %+v", i, reparsed.Stations[i], parsed.Stations[i])
		}
	}
}

func TestValidateMetaSourceRules(t *testing.T) {
	maxValidURL := "https://example.org/" + strings.Repeat("a", MaxURLBytes-len("https://example.org/"))
	tooLongURL := maxValidURL + "b"

	tests := []struct {
		name     string
		value    string
		wantOK   bool
		wantCode string
	}{
		{name: "empty embedded", value: "", wantOK: true},
		{name: "1 digit id", value: "7", wantOK: true},
		{name: "9 digit id", value: "123456789", wantOK: true},
		{name: "10 digit id rejected", value: "1234567890", wantOK: false, wantCode: "meta_id_too_long"},
		{name: "non-numeric non-url", value: "radio-123", wantOK: false, wantCode: "meta_invalid_format"},
		{name: "valid http url", value: "http://example.org:8000/status-json.xsl?mount=/live", wantOK: true},
		{name: "valid https url with percent20", value: "https://example.org/status-json.xsl?mount=/my%20radio", wantOK: true},
		{name: "valid at in query path", value: "https://example.org/status-json.xsl?mount=/dj@live", wantOK: true},
		{name: "exact 255 ascii url", value: maxValidURL, wantOK: true},
		{name: "256 ascii url rejected", value: tooLongURL, wantOK: false, wantCode: "meta_too_long"},
		{name: "raw space rejected", value: "https://example.org/status json.xsl", wantOK: false, wantCode: "url_space"},
		{name: "fragment rejected", value: "https://example.org/status-json.xsl#section", wantOK: false, wantCode: "url_fragment"},
		{name: "credentials user pass rejected", value: "https://user:pass@example.org/status-json.xsl", wantOK: false, wantCode: "url_credentials"},
		{name: "credentials user only rejected", value: "http://admin@example.org/status.xsl", wantOK: false, wantCode: "url_credentials"},
		{name: "backslash rejected", value: `https://example.org/status\json.xsl`, wantOK: false, wantCode: "url_backslash"},
		{name: "non-ascii rejected", value: "https://example.org/rádió", wantOK: false, wantCode: "url_non_ascii"},
		{name: "control char rejected", value: "https://example.org/status\x07.xsl", wantOK: false, wantCode: "url_control_chars"},
		{name: "ftp scheme rejected", value: "ftp://example.org/status.xsl", wantOK: false, wantCode: "meta_invalid_format"},
		{name: "missing host", value: "https://", wantOK: false, wantCode: "url_missing_host"},
		{name: "invalid host starts with slash", value: "https:///status.xsl", wantOK: false, wantCode: "url_invalid_host"},
		{name: "invalid host starts with colon", value: "https://:8000/status.xsl", wantOK: false, wantCode: "url_invalid_host"},
		{name: "invalid port number", value: "https://example.org:99999/status.xsl", wantOK: false, wantCode: "url_invalid_port"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := radio.Station{
				Name:       "Test Station",
				URL:        "https://example.org/stream.mp3",
				Favorite:   false,
				Genre:      "Rock",
				MetaSource: tc.value,
			}
			issues := ValidateStation(0, st)
			if tc.wantOK {
				if len(issues) != 0 {
					t.Fatalf("expected valid, got issues: %+v", issues)
				}
				return
			}
			if len(issues) == 0 {
				t.Fatalf("expected error %q, got none", tc.wantCode)
			}
			found := false
			for _, it := range issues {
				if it.Field == "metaSource" && it.Code == tc.wantCode && it.Severity == SeverityError {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected metaSource issue code %q, got: %+v", tc.wantCode, issues)
			}
		})
	}
}

func TestValidateStreamURLAndStationFields(t *testing.T) {
	// Valid max length stream URL
	maxURL := "http://a.io/" + strings.Repeat("x", MaxURLBytes-len("http://a.io/"))
	if issues := ValidateStation(0, radio.Station{Name: "OK", URL: maxURL}); len(issues) != 0 {
		t.Fatalf("expected valid 255-byte URL, got %+v", issues)
	}

	badStations := []struct {
		name     string
		station  radio.Station
		wantCode string
	}{
		{"empty name", radio.Station{Name: "   ", URL: "https://a.org/s.mp3"}, "name_required"},
		{"long name", radio.Station{Name: strings.Repeat("n", MaxNameBytes+1), URL: "https://a.org/s.mp3"}, "name_too_long"},
		{"name tab", radio.Station{Name: "A\tB", URL: "https://a.org/s.mp3"}, "name_control_chars"},
		{"empty url", radio.Station{Name: "A", URL: ""}, "url_required"},
		{"url space", radio.Station{Name: "A", URL: "https://a.org/my stream.mp3"}, "url_space"},
		{"url credentials", radio.Station{Name: "A", URL: "https://u:p@a.org/s.mp3"}, "url_credentials"},
		{"url fragment", radio.Station{Name: "A", URL: "https://a.org/s.mp3#top"}, "url_fragment"},
		{"url non-ascii", radio.Station{Name: "A", URL: "https://a.org/adó.mp3"}, "url_non_ascii"},
		{"url too long", radio.Station{Name: "A", URL: maxURL + "z"}, "url_too_long"},
		{"invalid genre", radio.Station{Name: "A", URL: "https://a.org/s.mp3", Genre: "Classical"}, "genre_invalid"},
	}

	for _, tc := range badStations {
		t.Run(tc.name, func(t *testing.T) {
			issues := ValidateStation(0, tc.station)
			found := false
			for _, it := range issues {
				if it.Code == tc.wantCode {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected issue %q, got %+v", tc.wantCode, issues)
			}
		})
	}

	// Serialize must return *ValidationError for invalid stations.
	_, err := Serialize([]radio.Station{{Name: "Bad", URL: "https://a.org/s.mp3", MetaSource: "https://u:p@a.org/m"}})
	var vErr *ValidationError
	if !errors.As(err, &vErr) {
		t.Fatalf("expected *ValidationError, got %T (%v)", err, err)
	}
}

func TestParseEdgeCases(t *testing.T) {
	t.Run("invalid utf8 rejected", func(t *testing.T) {
		if _, err := Parse(string([]byte{0xff, 0xfe})); err == nil {
			t.Fatal("expected error for invalid UTF-8")
		}
	})

	t.Run("schema header after data row fails", func(t *testing.T) {
		raw := "A\thttps://a.org/s.mp3\t0\t\t\n#FUSIONBEAT_PLAYLIST_V3\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if res.Valid {
			t.Fatal("expected invalid when schema marker appears after stations")
		}
	})

	t.Run("v3 requires favorite column", func(t *testing.T) {
		raw := "#FUSIONBEAT_PLAYLIST_V3\nOnlyTwo\thttps://a.org/s.mp3\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if res.Valid {
			t.Fatal("expected invalid when V3 row misses favorite column")
		}
	})

	t.Run("invalid favorite value", func(t *testing.T) {
		raw := "#FUSIONBEAT_PLAYLIST_V3\nBadFav\thttps://a.org/s.mp3\tyes\t\t\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if res.Valid {
			t.Fatal("expected invalid favorite value")
		}
	})

	t.Run("v3 6th column learned gain passthrough", func(t *testing.T) {
		raw := strings.Join([]string{
			"#FUSIONBEAT_PLAYLIST_V3",
			"WithGain\thttps://a.org/s1.mp3\t1\tRock\t198\t-2.5",
			"ZeroGain\thttps://a.org/s2.mp3\t0\t\t\t0.0",
			"NoGain\thttps://a.org/s3.mp3\t0\tPop\t",
			"",
		}, "\n")
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if !res.Valid || len(res.Issues) != 0 {
			t.Fatalf("expected valid playlist without warnings, got issues: %+v", res.Issues)
		}
		if res.Stations[0].LearnedGainTenthsDB == nil || *res.Stations[0].LearnedGainTenthsDB != -25 {
			t.Fatalf("expected -25 tenths dB on station 0, got %v", res.Stations[0].LearnedGainTenthsDB)
		}
		if res.Stations[1].LearnedGainTenthsDB == nil || *res.Stations[1].LearnedGainTenthsDB != 0 {
			t.Fatalf("expected 0 tenths dB on station 1, got %v", res.Stations[1].LearnedGainTenthsDB)
		}
		if res.Stations[2].LearnedGainTenthsDB != nil {
			t.Fatalf("expected nil gain on station 2, got %v", *res.Stations[2].LearnedGainTenthsDB)
		}

		out, err := Serialize(res.Stations)
		if err != nil {
			t.Fatalf("Serialize error: %v", err)
		}
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) != 4 {
			t.Fatalf("expected 4 lines, got %d: %q", len(lines), out)
		}
		if got := strings.Split(lines[1], "\t"); len(got) != 6 || got[5] != "-2.5" {
			t.Errorf("station 0 export mismatch: %q", lines[1])
		}
		if got := strings.Split(lines[2], "\t"); len(got) != 6 || got[5] != "+0.0" {
			t.Errorf("station 1 export mismatch: %q", lines[2])
		}
		if got := strings.Split(lines[3], "\t"); len(got) != 5 {
			t.Errorf("station 2 should remain 5 columns: %q", lines[3])
		}
	})

	t.Run("v3 invalid learned gain rejected", func(t *testing.T) {
		for _, tc := range []struct {
			raw  string
			code string
		}{
			{"#FUSIONBEAT_PLAYLIST_V3\nBad\thttps://a.org/s.mp3\t0\t\t\t9.9\n", "gain_out_of_range"},
			{"#FUSIONBEAT_PLAYLIST_V3\nBad\thttps://a.org/s.mp3\t0\t\t\t-15.1\n", "gain_out_of_range"},
			{"#FUSIONBEAT_PLAYLIST_V3\nBad\thttps://a.org/s.mp3\t0\t\t\tabc\n", "gain_invalid"},
		} {
			res, err := Parse(tc.raw)
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if res.Valid {
				t.Fatalf("expected invalid for %q", tc.raw)
			}
			found := false
			for _, it := range res.Issues {
				if it.Field == "learnedGainTenthsDb" && it.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected code %q for %q, got %+v", tc.code, tc.raw, res.Issues)
			}
		}
	})

	t.Run("v3 7th column preserved alongside 6th gain", func(t *testing.T) {
		raw := "#FUSIONBEAT_PLAYLIST_V3\nSeven\thttps://a.org/s.mp3\t1\tRock\t198\t+1.5\textra1\textra2\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if !res.Valid || len(res.Issues) != 0 {
			t.Fatalf("expected valid playlist preserving extension fields without warnings, got issues: %+v", res.Issues)
		}
		if res.Stations[0].LearnedGainTenthsDB == nil || *res.Stations[0].LearnedGainTenthsDB != 15 {
			t.Fatalf("expected +15 tenths dB preserved, got %v", res.Stations[0].LearnedGainTenthsDB)
		}
		if !reflect.DeepEqual(res.Stations[0].ExtraFields, []string{"extra1", "extra2"}) {
			t.Fatalf("expected extra fields preserved, got %+v", res.Stations[0].ExtraFields)
		}
		out, err := Serialize(res.Stations)
		if err != nil {
			t.Fatalf("Serialize error: %v", err)
		}
		if !strings.Contains(out, "\t+1.5\textra1\textra2\n") {
			t.Fatalf("expected 8-column export preserving extra fields: %q", out)
		}
	})

	t.Run("v3 more than 10 extra columns warns and keeps first 10", func(t *testing.T) {
		extras := make([]string, 12)
		for i := range extras {
			extras[i] = "e"
		}
		raw := "#FUSIONBEAT_PLAYLIST_V3\nMany\thttps://a.org/s.mp3\t0\t\t\t\t" + strings.Join(extras, "\t") + "\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if !res.Valid {
			t.Fatalf("expected valid with warning, got issues: %+v", res.Issues)
		}
		if len(res.Stations[0].ExtraFields) != MaxExtraFields {
			t.Fatalf("expected %d extra fields preserved, got %d", MaxExtraFields, len(res.Stations[0].ExtraFields))
		}
		if len(res.Issues) != 1 || res.Issues[0].Code != "extra_columns_ignored" {
			t.Fatalf("expected extra_columns_ignored warning, got %+v", res.Issues)
		}
	})

	t.Run("v2 extra 6th column preserved and not parsed as gain", func(t *testing.T) {
		raw := "#FUSIONBEAT_PLAYLIST_V2\nLegacy\thttps://a.org/s.mp3\t1\tRock\t198\tlegacy_ext\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if !res.Valid || len(res.Issues) != 0 {
			t.Fatalf("unexpected V2 issues: %+v", res.Issues)
		}
		if res.Stations[0].LearnedGainTenthsDB != nil {
			t.Fatalf("V2 must not interpret 6th column as learned gain")
		}
		if !reflect.DeepEqual(res.Stations[0].ExtraFields, []string{"legacy_ext"}) {
			t.Fatalf("expected legacy_ext preserved, got %+v", res.Stations[0].ExtraFields)
		}
	})

	t.Run("comma and semicolon delimiters and headerless col3 tolerance", func(t *testing.T) {
		csvRaw := "Name,URL,Notes\nAlpha,https://a.org/1.mp3,some note\nBeta,https://a.org/2.mp3,1\n"
		res, err := Parse(csvRaw)
		if err != nil {
			t.Fatalf("Parse CSV error: %v", err)
		}
		if !res.Valid || res.RowCount != 2 {
			t.Fatalf("expected valid 2-row CSV import, got valid=%v count=%d issues=%+v", res.Valid, res.RowCount, res.Issues)
		}
		if res.Stations[0].Favorite {
			t.Errorf("expected headerless non-0/1 col3 to be treated as non-favorite")
		}
		if !res.Stations[1].Favorite {
			t.Errorf("expected col3='1' to be treated as favorite")
		}

		semiRaw := "Gamma;https://a.org/3.mp3;0;Rock\nDelta;https://a.org/4.mp3;1;Pop\n"
		sres, err := Parse(semiRaw)
		if err != nil {
			t.Fatalf("Parse semicolon error: %v", err)
		}
		if !sres.Valid || sres.RowCount != 2 || sres.Stations[0].Genre != "Rock" || sres.Stations[1].Genre != "Pop" {
			t.Fatalf("unexpected semicolon parse: %+v", sres)
		}
	})

	t.Run("too few columns", func(t *testing.T) {
		raw := "#FUSIONBEAT_PLAYLIST_V3\nBrokenRowWithoutTab\n"
		res, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if res.Valid {
			t.Fatal("expected invalid row with single column")
		}
	})

	t.Run("too many stations", func(t *testing.T) {
		stations := make([]radio.Station, MaxStations+1)
		for i := range stations {
			stations[i] = radio.Station{Name: "S", URL: "https://a.org/s.mp3"}
		}
		issues, ok := ValidateStations(stations)
		if ok {
			t.Fatal("expected validation failure for >512 stations")
		}
		if len(issues) == 0 || issues[0].Code != "too_many_stations" {
			t.Fatalf("unexpected issues: %+v", issues)
		}
	})
}

func TestMergeStrategiesAndDeduplication(t *testing.T) {
	gainA := int16(-30)
	gainB := int16(10)
	gainIncomingB := int16(45)
	existing := []radio.Station{
		{Name: "A", URL: "https://Example.ORG/live.mp3", Favorite: false, Genre: "", MetaSource: ""},
		{Name: "B", URL: "https://b.org/stream", Favorite: true, Genre: "Rock", MetaSource: "198", LearnedGainTenthsDB: &gainB},
	}
	incoming := []radio.Station{
		{Name: "A-dup", URL: "https://example.org/live.mp3", Favorite: true, Genre: "Jazz", MetaSource: "42", LearnedGainTenthsDB: &gainA},
		{Name: "B-dup", URL: "https://B.ORG/stream", Favorite: false, Genre: "Pop", MetaSource: "999", LearnedGainTenthsDB: &gainIncomingB},
		{Name: "C-new", URL: "https://c.org/stream", Favorite: false, Genre: "Disco", MetaSource: ""},
		{Name: "C-new-dup", URL: "https://c.org/stream", Favorite: true, Genre: "Pop", MetaSource: ""},
	}

	t.Run("skip strategy", func(t *testing.T) {
		res := Merge(existing, incoming, MergeSkip)
		if res.Added != 1 || res.Skipped != 3 || res.Updated != 0 || len(res.Stations) != 3 {
			t.Fatalf("unexpected skip merge result: %+v", res)
		}
		if res.Stations[0].MetaSource != "" || res.Stations[0].Genre != "" || res.Stations[0].Favorite || res.Stations[0].LearnedGainTenthsDB != nil {
			t.Errorf("skip strategy modified existing station: %+v", res.Stations[0])
		}
	})

	t.Run("fill strategy", func(t *testing.T) {
		res := Merge(existing, incoming, MergeFill)
		if res.Added != 1 || res.Updated != 2 || res.Skipped != 1 || len(res.Stations) != 3 {
			t.Fatalf("unexpected fill merge result: %+v", res)
		}
		if res.Stations[0].MetaSource != "42" || res.Stations[0].Genre != "Jazz" || !res.Stations[0].Favorite ||
			res.Stations[0].LearnedGainTenthsDB == nil || *res.Stations[0].LearnedGainTenthsDB != -30 {
			t.Errorf("expected station A to be filled including gain: %+v", res.Stations[0])
		}
		// Existing protected values on B must NOT be overwritten.
		if res.Stations[1].MetaSource != "198" || res.Stations[1].Genre != "Rock" || !res.Stations[1].Favorite ||
			res.Stations[1].LearnedGainTenthsDB == nil || *res.Stations[1].LearnedGainTenthsDB != 10 {
			t.Errorf("expected station B protected fields preserved: %+v", res.Stations[1])
		}
	})

	t.Run("replace strategy", func(t *testing.T) {
		res := Merge(existing, incoming, MergeReplace)
		if res.Added != 1 || res.Updated != 3 || res.Skipped != 0 || len(res.Stations) != 3 {
			t.Fatalf("unexpected replace merge result: %+v", res)
		}
		if res.Stations[1].MetaSource != "999" || res.Stations[1].Genre != "Pop" || res.Stations[1].Name != "B-dup" {
			t.Errorf("expected station B replaced: %+v", res.Stations[1])
		}
		if res.Stations[2].Name != "C-new-dup" || !res.Stations[2].Favorite {
			t.Errorf("expected incoming duplicate to replace newly added C: %+v", res.Stations[2])
		}
	})
}
