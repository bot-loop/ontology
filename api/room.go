package api

import (
	"context"
	"encoding/json/v2"
	"log/slog"
	"net/http"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
)

const (
	maxRoomCheck     = 256 << 10
	maxRoomEvidence  = 100 // output.v1의 evidence_refs 상한
	roomCheckTimeout = 3 * time.Second
	roomCheckCaller  = "bot-runtime"
)

// 답을 보낼 곳.
const (
	audienceRoom      = "room"
	audienceRequester = "requester"
)

// Rooms는 방 구성원 모두가 근거를 볼 수 있는지 판정하는 쪽. authz.Room이 구현함.
type Rooms interface {
	AllCanRead(ctx context.Context, members, evidence []string) (bool, error)
}

// RoomCheck는 POST /v1/authz/room-check. 누가 무엇을 못 보는지는 응답과 로그에 적지 않음.
func RoomCheck(rooms Rooms, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := signedBody(w, r, keys, roomCheckCaller, maxRoomCheck)
		if !ok {
			return
		}
		var ask struct {
			Members  []string `json:"members"`
			Evidence []string `json:"evidence"`
		}
		// 빈 members는 받아 요청자에게만 보내게 함. 빠진 것과 null은 잘못된 요청
		if err := json.Unmarshal(body, &ask, json.RejectUnknownMembers(true)); err != nil || ask.Members == nil || len(ask.Evidence) == 0 || len(ask.Evidence) > maxRoomEvidence {
			refuse(w, http.StatusBadRequest, "bad_request")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), roomCheckTimeout)
		defer cancel()
		shared, err := rooms.AllCanRead(ctx, ask.Members, ask.Evidence)
		if err != nil {
			log.ErrorContext(ctx, "방 구성원의 열람 여부를 확인하지 못함", "error", err)
			refuse(w, http.StatusServiceUnavailable, "room_unavailable")
			return
		}
		audience := audienceRequester
		if shared {
			audience = audienceRoom
		}
		reply(w, http.StatusOK, struct {
			Audience string `json:"audience"`
		}{audience})
	})
}
