package cond

import (
	"testing"
	"time"
)

func TestSplit(t *testing.T) {
	for c, want := range map[string][3]string{
		"outcome=escalated":     {"outcome", "=", "escalated"},
		"started_at>=7d":        {"started_at", ">=", "7d"},
		"started_at<=7d":        {"started_at", "<=", "7d"},
		"attempts>3":            {"attempts", ">", "3"},
		"attempts<3":            {"attempts", "<", "3"},
		"title!=":               {"title", "!=", ""},
		"title=":                {"title", "=", ""},
		"title=a=b>c":           {"title", "=", "a=b>c"},
		"Repo.full_name=a.b/c":  {"Repo.full_name", "=", "a.b/c"},
		"=값":                    {"", "=", "값"},
		"title":                 {"title", "", ""},
		"title!a=b":             {"title!a=b", "", ""}, // 처음 나온 기호가 연산자가 아님
		"@failed":               {"@failed", "", ""},
		"":                      {"", "", ""},
		"started_at>2026-12-01": {"started_at", ">", "2026-12-01"},
	} {
		if name, op, value := Split(c); [3]string{name, op, value} != want {
			t.Errorf("%q = %q %q %q, 기대값 %q", c, name, op, value, want)
		}
	}
}

func TestTimeRange(t *testing.T) {
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 9, 15, 30, 0, 0, seoul) // 수요일
	at := func(month time.Month, day, hour, minute, second int) time.Time {
		return time.Date(2026, month, day, hour, minute, second, 0, seoul)
	}
	for value, want := range map[string][2]time.Time{
		"2026-12-01":                {at(12, 1, 0, 0, 0), at(12, 2, 0, 0, 0)},
		"2026-12-01T09:00":          {at(12, 1, 9, 0, 0), at(12, 1, 9, 1, 0)},
		"2026-12-01T09:00:05":       {at(12, 1, 9, 0, 5), at(12, 1, 9, 0, 6)},
		"2026-12-01T00:00:00Z":      {at(12, 1, 9, 0, 0), at(12, 1, 9, 0, 1)}, // 적힌 시간대가 loc보다 앞섬
		"2026-12-01T09:00:00+09:00": {at(12, 1, 9, 0, 0), at(12, 1, 9, 0, 1)},
		"7d":                        {at(12, 2, 15, 30, 0), at(12, 2, 15, 30, 0).Add(time.Millisecond)},
		"4w":                        {at(11, 9, 0, 0, 0), at(11, 9, 0, 0, 0).Add(time.Millisecond)},
		"0w":                        {at(12, 7, 0, 0, 0), at(12, 7, 0, 0, 0).Add(time.Millisecond)},
	} {
		if from, to, err := TimeRange(value, now, seoul); err != nil || !from.Equal(want[0]) || !to.Equal(want[1]) {
			t.Errorf("%s = [%s, %s), 오류 %v, 기대값 %s", value, from, to, err, want)
		}
	}
	for _, value := range []string{"", "0d", "-1d", "+1d", "65536d", "d", "w", "7", "어제", "2026-13-01", "2026-12-01 09:00"} {
		if from, to, err := TimeRange(value, now, seoul); err == nil {
			t.Errorf("%q를 [%s, %s)로 읽음", value, from, to)
		}
	}
}
