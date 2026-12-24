// Package cond는 조건 "속성<연산자>값"의 문법이다. CLI와 질의 API(api)가 함께 쓴다.
package cond

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Operators는 조건의 연산자다. >=를 >로 읽지 않게 긴 것부터 맞춘다.
var Operators = []string{">=", "<=", "!=", "=", ">", "<"}

// Split은 조건을 이름, 연산자, 값으로 나눈다. 연산자가 없으면 op가 비어 있다.
func Split(c string) (name, op, value string) {
	i := strings.IndexAny(c, "!=<>")
	if i < 0 {
		return c, "", ""
	}
	j := slices.IndexFunc(Operators, func(op string) bool { return strings.HasPrefix(c[i:], op) })
	if j < 0 {
		return c, "", ""
	}
	op = Operators[j]
	return c[:i], op, c[i+len(op):]
}

// timeLayouts는 시각 값의 형식과 그 값이 가리키는 구간의 길이다.
var timeLayouts = []struct {
	layout string
	next   func(time.Time) time.Time
}{
	{time.DateOnly, func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }},
	{"2006-01-02T15:04", func(t time.Time) time.Time { return t.Add(time.Minute) }},
	{"2006-01-02T15:04:05", func(t time.Time) time.Time { return t.Add(time.Second) }},
	{time.RFC3339, func(t time.Time) time.Time { return t.Add(time.Second) }},
}

// TimeRange는 value가 가리키는 구간 [from, to)다. loc은 시간대를 적지 않은 값의 시간대다.
// 날짜만 적으면 그날 하루, 분까지 적으면 그 1분, 초까지 적으면 그 1초다.
// "7d"는 now에서 달력으로 7일 전의 그 순간이다. software-factory의 stats -since와 같은 표기이고 같은 때를 가리킨다.
// "4w"는 now에서 28일 전이 든 주의 월요일 0시다. 그때부터 지금까지가 온 주 넷과 이번 주다. "0w"는 이번 주 월요일 0시다.
// 7d와 4w의 날은 now의 시간대로 가른다.
func TimeRange(value string, now time.Time, loc *time.Location) (from, to time.Time, err error) {
	// 16비트로 읽어 부호가 붙은 수와 AddDate가 넘치는 큰 수를 거른다. 저널의 시각은 밀리초라서 1밀리초가 한 순간이다.
	if days, ok := strings.CutSuffix(value, "d"); ok {
		if n, err := strconv.ParseUint(days, 10, 16); err == nil && n > 0 {
			from = now.AddDate(0, 0, -int(n))
			return from, from.Add(time.Millisecond), nil
		}
	}
	if weeks, ok := strings.CutSuffix(value, "w"); ok {
		if n, err := strconv.ParseUint(weeks, 10, 16); err == nil {
			y, m, d := now.Date()
			from = time.Date(y, m, d-7*int(n)-SinceMonday(now), 0, 0, 0, 0, now.Location())
			return from, from.Add(time.Millisecond), nil
		}
	}
	for _, l := range timeLayouts {
		if from, err = time.ParseInLocation(l.layout, value, loc); err == nil {
			return from, l.next(from), nil
		}
	}
	return from, to, fmt.Errorf("시각 %q를 읽을 수 없습니다 (2026-12-01, 2026-12-01T09:00, 2026-12-01T09:00:00, 2026-12-01T09:00:00+09:00, 7d 같은 날수, 또는 4w 같은 주의 수)", value)
}

// SinceMonday는 t의 날이 그 주의 월요일에서 며칠 뒤인지다. 주는 월요일에 시작한다.
func SinceMonday(t time.Time) int {
	return (int(t.Weekday()) + 6) % 7
}
