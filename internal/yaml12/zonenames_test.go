package yaml12

import (
	"cmp"
	"math"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zone rules the comparison needs, whatever the host provides
)

// zoneNameOf is the parenthesised zone name of a Date string. The offset in front of it comes from Go's own zone data, which can differ from ICU's for old local mean times.
func zoneNameOf(s string) string { _, after, _ := strings.Cut(s, "("); return after }

// TestZoneIDFrom covers how the process zone is named from TZ and /etc/localtime.
func TestZoneIDFrom(t *testing.T) {
	for _, c := range []struct {
		tz       string
		set      bool
		link     string
		expected string
	}{
		{"Pacific/Chatham", true, "/usr/share/zoneinfo/UTC", "Pacific/Chatham"},
		{":Australia/Lord_Howe", true, "", "Australia/Lord_Howe"},
		{"/usr/share/zoneinfo/Asia/Kolkata", true, "", "Asia/Kolkata"},
		{"", true, "/usr/share/zoneinfo/Asia/Tokyo", ""},
		{"", false, "/usr/share/zoneinfo/Asia/Tokyo", "Asia/Tokyo"},
		{"", false, "/var/db/timezone/zoneinfo/America/St_Johns", "America/St_Johns"},
		{"", false, "", ""},
	} {
		if got := zoneIDFrom(c.tz, c.set, c.link); got != c.expected {
			t.Errorf("zoneIDFrom(%q, %v, %q) = %q, want %q", c.tz, c.set, c.link, got, c.expected)
		}
	}
}

// TestInvalidDateString covers the one case that needs no zone.
func TestInvalidDateString(t *testing.T) {
	if got := dateStringIn(math.NaN(), time.UTC, "UTC"); got != "Invalid Date" {
		t.Errorf("NaN date = %q", got)
	}
}

// TestWinterNamesIgnoreGoZoneData checks the zones whose daylight flag differs between Go's zone data and ICU: Dublin counts winter as daylight time in Go's data, and Morocco's flag is inverted since 2018. The names are the ones the qualified Node prints (see zoneTimeline for Casablanca's), whatever location the Date is read in.
func TestWinterNamesIgnoreGoZoneData(t *testing.T) {
	for _, c := range []struct {
		zone string
		at   time.Time
		want string
	}{
		{"Europe/Dublin", time.Date(2001, 12, 14, 0, 0, 0, 0, time.UTC), "Greenwich Mean Time"},
		{"Europe/Dublin", time.Date(2001, 7, 14, 0, 0, 0, 0, time.UTC), "Irish Standard Time"},
		{"Europe/Dublin", time.Date(1850, 1, 14, 0, 0, 0, 0, time.UTC), "Greenwich Mean Time"},
		{"Africa/Casablanca", time.Date(2023, 1, 15, 0, 0, 0, 0, time.UTC), "Western European Summer Time"},
		{"Africa/Casablanca", time.Date(2023, 3, 25, 0, 0, 0, 0, time.UTC), "Western European Standard Time"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range []*time.Location{time.UTC, loc, time.FixedZone("x", 12345)} {
			got := zoneNameOf(dateStringIn(float64(c.at.UnixMilli()), l, c.zone))
			if got != c.want+")" {
				t.Errorf("%s %s in %s: %q, want %q", c.zone, c.at.Format("2006-01-02"), l, got, c.want+")")
			}
		}
	}
}

// TestWindowsZones checks the CLDR mapping Node's ICU uses to name the host zone on Windows: the table is sorted for lookup, every target is a zone whose names are generated, and the mapping of well-known Windows names is the one CLDR gives.
func TestWindowsZones(t *testing.T) {
	for i, z := range windowsZones {
		if i > 0 && cmp.Or(strings.Compare(windowsZones[i-1].windows, z.windows), strings.Compare(windowsZones[i-1].territory, z.territory)) >= 0 {
			t.Errorf("windowsZones not strictly sorted at %q %q", z.windows, z.territory)
		}
		if _, ok := icuZoneName(z.iana, 0); !ok {
			t.Errorf("%q maps to %q, which has no generated names", z.windows, z.iana)
		}
	}
	for windows, want := range map[string]string{
		"Pacific Standard Time":          "America/Los_Angeles",
		"W. Europe Standard Time":        "Europe/Berlin",
		"GMT Standard Time":              "Europe/London",
		"India Standard Time":            "Asia/Calcutta",
		"Nepal Standard Time":            "Asia/Katmandu",
		"Chatham Islands Standard Time":  "Pacific/Chatham",
		"Lord Howe Standard Time":        "Australia/Lord_Howe",
		"Newfoundland Standard Time":     "America/St_Johns",
		"Morocco Standard Time":          "Africa/Casablanca",
		"UTC":                            "Etc/UTC",
		"Pacific Standard Time (Mexico)": "America/Tijuana",
		"No Such Standard Time":          "",
		"":                               "",
	} {
		if got := windowsZoneID(windows, ""); got != want {
			t.Errorf("windowsZoneID(%q) = %q, want %q", windows, got, want)
		}
	}
	// ICU asks with the user's region: a territory's first listed zone, else the territory-001 zone.
	for _, c := range []struct{ windows, region, want string }{
		{"Pacific Standard Time", "CA", "America/Vancouver"},
		{"Pacific Standard Time", "US", "America/Los_Angeles"},
		{"Pacific Standard Time", "DE", "America/Los_Angeles"},
		{"Pacific Standard Time", "", "America/Los_Angeles"},
		{"SA Pacific Standard Time", "BR", "America/Rio_Branco"},
		{"SA Pacific Standard Time", "CA", "America/Coral_Harbour"},
		{"Central Pacific Standard Time", "FM", "Pacific/Ponape"},
		{"W. Europe Standard Time", "AT", "Europe/Vienna"},
		{"W. Europe Standard Time", "CH", "Europe/Zurich"},
		{"W. Europe Standard Time", "SE", "Europe/Stockholm"},
		{"India Standard Time", "IN", "Asia/Calcutta"},
		{"China Standard Time", "HK", "Asia/Hong_Kong"},
		{"China Standard Time", "CN", "Asia/Shanghai"},
		{"Eastern Standard Time", "CA", "America/Toronto"},
		{"No Such Standard Time", "CA", ""},
	} {
		if got := windowsZoneID(c.windows, c.region); got != c.want {
			t.Errorf("windowsZoneID(%q, %q) = %q, want %q", c.windows, c.region, got, c.want)
		}
	}
}

// TestWindowsZoneIDFrom covers the order Node resolves a Windows host zone in: a TZ value that is set and not empty, then the registry key name with the user's region.
func TestWindowsZoneIDFrom(t *testing.T) {
	for _, c := range []struct {
		tz     string
		set    bool
		key    string
		region string
		want   string
	}{
		{"Pacific/Chatham", true, "Pacific Standard Time", "US", "Pacific/Chatham"},
		{":Asia/Kolkata", true, "UTC", "", "Asia/Kolkata"},
		{"", true, "Pacific Standard Time", "CA", "America/Vancouver"},
		{"", false, "Pacific Standard Time", "CA", "America/Vancouver"},
		{"", false, "Pacific Standard Time", "US", "America/Los_Angeles"},
		{"", false, "Unknown Standard Time", "US", ""},
	} {
		if got := windowsZoneIDFrom(c.tz, c.set, c.key, c.region); got != c.want {
			t.Errorf("windowsZoneIDFrom(%q, %v, %q, %q) = %q, want %q", c.tz, c.set, c.key, c.region, got, c.want)
		}
	}
	if loc, ok := locationForTZ("Pacific/Chatham"); !ok || loc.String() != "Pacific/Chatham" {
		t.Errorf("locationForTZ(Chatham) = %v, %v", loc, ok)
	}
	for _, tz := range []string{"", "No/Such_Zone"} {
		if _, ok := locationForTZ(tz); ok {
			t.Errorf("locationForTZ(%q) loaded a location", tz)
		}
	}
}
