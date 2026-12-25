package dates

import (
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	d, err := ParseISO("2022-03-07")
	if err != nil {
		t.Fatal(err)
	}
	if got := ToISO(d); got != "2022-03-07" {
		t.Fatalf("ToISO = %q", got)
	}
	if Year(d) != 2022 {
		t.Fatalf("Year = %d", Year(d))
	}
}

func TestFromTimeUTC(t *testing.T) {
	// 23:00 UTC and 01:00 UTC same day must map to the same int32 day
	a := FromTime(time.Date(2023, 6, 5, 23, 0, 0, 0, time.UTC))
	b := FromTime(time.Date(2023, 6, 5, 1, 0, 0, 0, time.UTC))
	if a != b {
		t.Fatalf("%d != %d", a, b)
	}
	if ToISO(a) != "2023-06-05" {
		t.Fatalf("got %s", ToISO(a))
	}
}

func TestEpoch(t *testing.T) {
	if d := FromYMD(1970, time.January, 1); d != 0 {
		t.Fatalf("epoch = %d", d)
	}
}

func TestParseISOInvalid(t *testing.T) {
	if _, err := ParseISO("2022-13-40"); err == nil {
		t.Fatal("want error")
	}
}
