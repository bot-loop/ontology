// Package ops는 알림, 장애, 배포 수집기와 재대조. 출처마다 다른 부분은 Tool 뒤에 둠.
// 규칙은 docs/design/collect-ops.md에 있음.
package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

// Tool은 알림 관리자, 장애 도구, 배포 도구의 어댑터. key는 객체 ID에서 유형을 뺀 출처의 자연 키.
type Tool interface {
	// Changed는 이벤트가 가리키는 key. 이 도구의 이벤트가 아니면 비어 있음.
	Changed(core.Event) ([]string, error)
	// Get은 객체 하나의 지금 상태. 오류의 뜻은 core.Source의 Fetch와 같음.
	Get(ctx context.Context, key string) (core.Snapshot, error)
	// List는 끝나지 않은 객체와 since 뒤에 바뀐 객체 전부. 일부만 읽었으면 오류를 돌려줌.
	List(ctx context.Context, since time.Time) (map[string]core.Snapshot, error)
}

// Source는 도구 하나를 읽는 core.Source.
type Source struct {
	name, kind, prefix string
	open               string        // 끝나지 않은 객체에서 비어 있는 열
	window             time.Duration // 끝난 객체도 이 기간 안에 바뀌었으면 재대조함
	tool               Tool
	resolved           func(context.Context, core.Ref) (core.Snapshot, error) // 도구에 없는 객체를 지워진 것으로 보지 않을 때
}

const recent = 7 * 24 * time.Hour

// Alerts는 Alert 수집기. 알림 관리자는 해소된 알림을 목록에서 빼므로 없는 알림을 해소로 적음. db는 ontology_sync로 접속한 풀.
func Alerts(tool Tool, db *pgxpool.Pool) *Source {
	return &Source{name: "alert", kind: "Alert", prefix: "alert:", open: "resolved_at", tool: tool,
		resolved: func(ctx context.Context, ref core.Ref) (core.Snapshot, error) { return resolvedAlert(ctx, db, ref) }}
}

// Incidents는 Incident 수집기.
func Incidents(tool Tool) *Source {
	return &Source{name: "incident", kind: "Incident", prefix: "incident:", open: "resolved_at", window: recent, tool: tool}
}

// Deploys는 Deploy 수집기.
func Deploys(tool Tool) *Source {
	return &Source{name: "deploy", kind: "Deploy", prefix: "deploy:", open: "finished_at", window: recent, tool: tool}
}

func (s *Source) Name() string { return s.name }

func (s *Source) ref(key string) core.Ref { return core.Ref{Type: s.kind, ID: s.prefix + key} }

func (s *Source) Refs(e core.Event) ([]core.Ref, error) {
	keys, err := s.tool.Changed(e)
	if err != nil {
		return nil, err
	}
	refs := make([]core.Ref, len(keys))
	for i, key := range keys {
		if key == "" {
			return nil, fmt.Errorf("%s 이벤트 %d에 빈 ID가 있음", e.Source, e.ID)
		}
		refs[i] = s.ref(key)
	}
	return refs, nil
}

func (s *Source) Fetch(ctx context.Context, ref core.Ref) (core.Snapshot, error) {
	snap, err := s.tool.Get(ctx, strings.TrimPrefix(ref.ID, s.prefix))
	if errors.Is(err, core.ErrGone) && s.resolved != nil {
		return s.resolved(ctx, ref)
	}
	return snap, err
}

// Alert는 알림 관리자의 알림 하나. 울린 시각이 다르면 다른 알림임.
type Alert struct {
	Fingerprint string
	Rule        string
	Severity    string
	FiredAt     time.Time
	Service     string // 서비스 이름. 없으면 alert_on을 두지 않음
	Method      string // Route와 함께 있으면 alert_on이 서비스 대신 엔드포인트를 가리킴
	Route       string
	Markings    []string
}

// Key는 라벨의 지문과 울린 시각(밀리초). 웹훅은 나노초, 조회 API는 밀리초까지 줌.
func (a Alert) Key() string { return alertKey(a.Fingerprint, a.FiredAt) }

func alertKey(fingerprint string, firedAt time.Time) string {
	return fmt.Sprintf("%s/%d", fingerprint, firedAt.UnixMilli())
}

// Snapshot은 울리는 알림의 상태. 버전은 늘 울린 시각이라 나중에 읽은 상태가 남음.
// reactions와 noise_votes는 알림 관리자에 없는 값이라 건드리지 않음.
func (a Alert) Snapshot() core.Snapshot {
	on := []core.LinkEnd{}
	switch {
	case a.Service != "" && a.Method != "" && a.Route != "":
		on = append(on, core.LinkEnd{ID: fmt.Sprintf("endpoint:%s/%s %s", a.Service, a.Method, a.Route)})
	case a.Service != "":
		on = append(on, core.LinkEnd{ID: "service:" + a.Service})
	}
	return core.Snapshot{
		System: "alertmanager", Version: a.FiredAt, Markings: a.Markings,
		Properties: map[string]any{
			"rule": text(a.Rule), "severity": text(a.Severity), "fingerprint": a.Fingerprint, "fired_at": a.FiredAt, "resolved_at": nil,
		},
		Links: []core.LinkSet{{Link: "alert_on", Ends: on}},
	}
}

// resolvedAlert는 도구에서 사라진 알림의 상태. 해소 시각은 사라진 것을 처음 본 시각이고 다시 읽어도 바뀌지 않음.
// 울리는 동안 한 번도 읽지 못한 알림은 규칙 이름도 알 수 없어 만들지 않음.
func resolvedAlert(ctx context.Context, db *pgxpool.Pool, ref core.Ref) (core.Snapshot, error) {
	snap := core.Snapshot{System: "alertmanager"}
	var version string // 나노초까지 있음. fired_at은 DB에서 마이크로초로 잘려 저장된 버전보다 작을 수 있음
	var at time.Time
	err := asSource(ctx, db, "alert", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT source_version, markings, coalesce(resolved_at, clock_timestamp()) FROM obj_alert WHERE id = $1 AND deleted_at IS NULL", ref.ID).
			Scan(&version, &snap.Markings, &at)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return core.Snapshot{}, core.ErrGone
	}
	if err != nil {
		return core.Snapshot{}, err
	}
	snap.Properties = map[string]any{"resolved_at": at}
	snap.Version, err = time.Parse(time.RFC3339Nano, version)
	return snap, err
}

// Incident는 장애 도구의 장애 하나. 시각이 비어 있으면 아직 그 상태가 아님.
type Incident struct {
	ID            string     `json:"id"`
	UpdatedAt     time.Time  `json:"updated_at"`
	Title         string     `json:"title"`
	Severity      string     `json:"severity"` // sev1, sev2 등. 검증 규칙 no_open_incident가 비교하는 값
	OpenedAt      *time.Time `json:"opened_at"`
	MitigatedAt   *time.Time `json:"mitigated_at"`
	ResolvedAt    *time.Time `json:"resolved_at"`
	Commander     string     `json:"commander"` // 이름 대신 person:<id>
	PostmortemRef string     `json:"postmortem_ref"`
	Alerts        []string   `json:"alerts"`   // Alert의 객체 ID. 도구가 주지 않으면 nil이고 링크를 건드리지 않음
	Markings      []string   `json:"markings"` // nil이면 쓰기가 거부됨
}

func (i Incident) Key() string { return i.ID }

func (i Incident) Snapshot() core.Snapshot {
	snap := core.Snapshot{
		System: "incident", Version: i.UpdatedAt, Markings: i.Markings,
		Properties: map[string]any{
			"title": text(i.Title), "severity": text(i.Severity), "opened_at": i.OpenedAt, "mitigated_at": i.MitigatedAt,
			"resolved_at": i.ResolvedAt, "commander": text(i.Commander), "postmortem_ref": text(i.PostmortemRef),
		},
	}
	return linked(snap, "incident_from", i.Alerts)
}

// Deploy는 서비스를 한 환경에 내보낸 배포 하나.
type Deploy struct {
	ID           string     `json:"id"`
	UpdatedAt    time.Time  `json:"updated_at"`
	Service      string     `json:"service"` // 서비스 이름
	Env          string     `json:"env"`
	Version      string     `json:"version"`
	ImageDigest  string     `json:"image_digest"`
	ConfigCommit string     `json:"config_commit"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	Result       string     `json:"result"`
	RolledBackAt *time.Time `json:"rolled_back_at"`
	Commits      []string   `json:"commits"`  // Commit의 객체 ID. 도구가 주지 않으면 nil이고 링크를 건드리지 않음
	Markings     []string   `json:"markings"` // nil이면 쓰기가 거부됨
}

func (d Deploy) Key() string { return d.ID }

func (d Deploy) Snapshot() core.Snapshot {
	service := []string{}
	if d.Service != "" {
		service = append(service, "service:"+d.Service)
	}
	snap := core.Snapshot{
		System: "deploy", Version: d.UpdatedAt, Markings: d.Markings,
		Properties: map[string]any{
			"service": text(d.Service), "env": text(d.Env), "version": text(d.Version), "image_digest": text(d.ImageDigest),
			"config_commit": text(d.ConfigCommit), "started_at": d.StartedAt, "finished_at": d.FinishedAt,
			"result": text(d.Result), "rolled_back_at": d.RolledBackAt,
		},
	}
	return linked(linked(snap, "deploy_of", service), "deploy_includes", d.Commits)
}

func linked(snap core.Snapshot, link string, ids []string) core.Snapshot {
	if ids == nil {
		return snap
	}
	set := core.LinkSet{Link: link, Ends: make([]core.LinkEnd, len(ids))}
	for i, id := range ids {
		set.Ends[i].ID = id
	}
	snap.Links = append(snap.Links, set)
	return snap
}

// text는 도구가 주지 않은 글을 빈 값으로 바꿈.
func text(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// asSource는 수집기의 역할로 읽는 트랜잭션.
func asSource(ctx context.Context, db *pgxpool.Pool, source string, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{"ontology_sync_" + source}.Sanitize()); err != nil {
			return err
		}
		return do(tx)
	})
}
