package api

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"gopkg.in/yaml.v3"

	"ontology/authz"
)

var _ Rooms = authz.Room{}

const roomCheckPath = "/v1/authz/room-check"

// fakeRooms는 못 보는 구성원이 없을 때만 참. 기한이 없거나 3초보다 길면 오류.
type fakeRooms struct {
	blind string // 근거를 못 보는 구성원
	fail  error
	both  bool // 오류와 함께 참을 돌려줌
}

func (f fakeRooms) AllCanRead(ctx context.Context, members, evidence []string) (bool, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second {
		return false, errors.New("기한이 3초보다 김")
	}
	if f.fail != nil {
		return f.both, f.fail
	}
	return len(members) > 0 && len(evidence) > 0 && !slices.Contains(members, f.blind), nil
}

func TestRoomCheck(t *testing.T) {
	keys := map[string][]reqauth.Key{"bot-approval": {testKey(t, "0a")}, "bot-runtime": {testKey(t, "0b")}}
	const (
		ask       = `{"members": ["slack:T1/U1", "slack:T1/U2"], "evidence": ["pr:secret#1", "doc:1"]}`
		withGuest = `{"members": ["slack:T1/U1", "slack:T1/UGUEST"], "evidence": ["pr:secret#1"]}`
		room      = `{"audience":"room"}`
		requester = `{"audience":"requester"}`
		bad       = `{"code":"bad_request"}`
		failed    = `{"code":"room_unavailable"}`
	)
	padded := func(size int) string { return ask + strings.Repeat(" ", size-len(ask)) }
	evidence := func(n int) string {
		return `{"members": ["slack:T1/U1"], "evidence": ["doc:1"` + strings.Repeat(`, "doc:1"`, n-1) + `]}`
	}
	documented := documentedRoom(t)
	seen := map[int]bool{}
	audiences := map[string]bool{}
	for name, c := range map[string]struct {
		body   string
		caller string // 비면 bot-runtime
		key    string // 비면 0b
		rooms  fakeRooms
		status int
		want   string
	}{
		"모두 볼 수 있음":       {body: ask, status: 200, want: room},
		"일부만 볼 수 있음":      {body: withGuest, rooms: fakeRooms{blind: "slack:T1/UGUEST"}, status: 200, want: requester},
		"빈 구성원":           {body: `{"members": [], "evidence": ["doc:1"]}`, status: 200, want: requester},
		"구성원을 조회하지 못함":    {body: ask, rooms: fakeRooms{fail: errors.New("db-secret-host 연결 실패")}, status: 503, want: failed},
		"오류와 함께 온 참":      {body: ask, rooms: fakeRooms{fail: errors.New("읽다가 끊김"), both: true}, status: 503, want: failed},
		"기한을 넘김":          {body: ask, rooms: fakeRooms{fail: context.DeadlineExceeded}, status: 503, want: failed},
		"행 보안이 없는 접속":     {body: ask, rooms: fakeRooms{fail: authz.ErrUnprotected}, status: 503, want: failed},
		"256KiB":          {body: padded(256 << 10), status: 200, want: room},
		"256KiB를 넘음":      {body: padded(256<<10 + 1), status: 413, want: `{"code":"too_large"}`},
		"근거 100개":         {body: evidence(100), status: 200, want: room},
		"근거 101개":         {body: evidence(101), status: 400, want: bad},
		"빈 근거":            {body: `{"members": ["slack:T1/U1"], "evidence": []}`, status: 400, want: bad},
		"근거가 없음":          {body: `{"members": ["slack:T1/U1"]}`, status: 400, want: bad},
		"구성원이 없음":         {body: `{"evidence": ["doc:1"]}`, status: 400, want: bad},
		"구성원이 null":       {body: `{"members": null, "evidence": ["doc:1"]}`, status: 400, want: bad},
		"모르는 필드":          {body: `{"members": ["slack:T1/U1"], "evidence": ["doc:1"], "skipped": 1}`, status: 400, want: bad},
		"JSON이 아님":        {body: `members=slack:T1/U1`, status: 400, want: bad},
		"다른 키의 서명":        {body: ask, key: "0a", status: 401, want: `{"code":"unauthorized"}`},
		"bot-runtime이 아님": {body: ask, caller: "bot-approval", key: "0a", status: 403, want: `{"code":"wrong_caller"}`},
	} {
		t.Run(name, func(t *testing.T) {
			caller, key := "bot-runtime", "0b"
			if c.caller != "" {
				caller = c.caller
			}
			if c.key != "" {
				key = c.key
			}
			r := httptest.NewRequest(http.MethodPost, roomCheckPath, strings.NewReader(c.body))
			reqauth.Sign(r, []byte(c.body), caller, testKey(t, key), time.Now())
			var log bytes.Buffer
			w := httptest.NewRecorder()
			RoomCheck(c.rooms, keys, slog.New(slog.NewJSONHandler(&log, nil))).ServeHTTP(w, r)
			if w.Code != c.status || w.Body.String() != c.want {
				t.Errorf("응답 %d %s, 기대값 %d %s", w.Code, w.Body, c.status, c.want)
			}
			for _, secret := range []string{"UGUEST", "U1", "pr:secret"} {
				if strings.Contains(w.Body.String()+log.String(), secret) {
					t.Errorf("응답이나 로그에 %q가 있음: %s %s", secret, w.Body, log.String())
				}
			}
			if logged := strings.Contains(log.String(), "방 구성원의 열람 여부를 확인하지 못함"); logged != (c.rooms.fail != nil) || logged && !strings.Contains(log.String(), c.rooms.fail.Error()) {
				t.Errorf("로그 %q", log.String())
			}
			if w.Code == 200 {
				var answer map[string]string
				if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
					t.Fatal(err)
				}
				audiences[answer["audience"]] = true
			}
		})
		seen[c.status] = true
	}
	if got, want := slices.Sorted(maps.Keys(seen)), documented.statuses; !slices.Equal(got, want) {
		t.Errorf("테스트한 상태 %d, openapi.yaml의 상태 %d", got, want)
	}
	if got, want := slices.Sorted(maps.Keys(audiences)), documented.audiences; !slices.Equal(got, want) {
		t.Errorf("돌려준 audience %q, openapi.yaml의 값 %q", got, want)
	}
}

type roomDocument struct {
	statuses  []int
	audiences []string
}

// documentedRoom은 openapi.yaml에 적은 방 게시 확인 API의 상태와 답.
func documentedRoom(t *testing.T) roomDocument {
	t.Helper()
	data, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]struct {
			Post struct {
				Responses map[string]any `yaml:"responses"`
			} `yaml:"post"`
		} `yaml:"paths"`
		Components struct {
			Schemas struct {
				RoomDecision struct {
					Properties struct {
						Audience struct {
							Enum []string `yaml:"enum"`
						} `yaml:"audience"`
					} `yaml:"properties"`
				} `yaml:"RoomDecision"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var got roomDocument
	for code := range doc.Paths[roomCheckPath].Post.Responses {
		status, err := strconv.Atoi(code)
		if err != nil {
			t.Fatal(err)
		}
		got.statuses = append(got.statuses, status)
	}
	slices.Sort(got.statuses)
	got.audiences = slices.Sorted(slices.Values(doc.Components.Schemas.RoomDecision.Properties.Audience.Enum))
	return got
}
