// Package dates represents calendar dates as int32 days since the Unix
// epoch (the parquet DATE physical representation). All conversions are UTC.
package dates

import "time"

func FromTime(t time.Time) int32 {
	u := t.UTC()
	return int32(time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func FromYMD(y int, m time.Month, d int) int32 {
	return int32(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func ParseISO(s string) (int32, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return 0, err
	}
	return FromTime(t), nil
}

func ToTime(d int32) time.Time { return time.Unix(int64(d)*86400, 0).UTC() }

func ToISO(d int32) string { return ToTime(d).Format("2006-01-02") }

func Year(d int32) int { return ToTime(d).Year() }
