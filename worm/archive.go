package worm

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/jackc/pgx/v5"

	"ontology/actionlog"
)

// NewClient는 AWS SDK의 환경 변수(AWS_ACCESS_KEY_ID, AWS_ENDPOINT_URL_S3 등)로 접속하는 S3 클라이언트를 만듦.
func NewClient(ctx context.Context) (*s3.Client, error) {
	// 사내 저장소는 리전이 없지만 SDK가 서명에 씀
	cfg, err := config.LoadDefaultConfig(ctx, config.WithDefaultRegion("us-east-1"))
	if err != nil {
		return nil, err
	}
	// 사내 저장소는 버킷 이름을 호스트에 넣은 주소를 받지 않는 경우가 많음
	return s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true }), nil
}

func get(ctx context.Context, client *s3.Client, bucket, key string, version *string) ([]byte, error) {
	out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key, VersionId: version})
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(out.Body)
	return content, errors.Join(err, out.Body.Close())
}

// Archive는 덤프를 두는 버킷. Object Lock이 켜져 있어야 함.
type Archive struct {
	Client *s3.Client
	Bucket string
}

const (
	dumpPrefix = "action-log/"
	dumpSuffix = ".jsonl"
)

// stored는 저장소에 있는 덤프 하나.
type stored struct {
	date, key, version string
}

// list는 덤프를 날짜 순서로 돌려줌. 같은 이름의 버전이 여럿이면 맨 처음 것이 덤프임.
// 잠근 버전도 새 버전이나 삭제 표시로 가릴 수 있어 모든 버전을 봄. extra는 덤프가 아닌 것의 이름.
func (a Archive) list(ctx context.Context) (dumps []stored, extra []string, err error) {
	type version struct {
		stored
		at time.Time
	}
	var versions []version
	pages := s3.NewListObjectVersionsPaginator(a.Client, &s3.ListObjectVersionsInput{Bucket: &a.Bucket, Prefix: aws.String(dumpPrefix)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("덤프 목록을 읽지 못함: %w", err)
		}
		for _, v := range page.Versions {
			key := aws.ToString(v.Key)
			date := strings.TrimSuffix(strings.TrimPrefix(key, dumpPrefix), dumpSuffix)
			if _, err := retainUntil(date); err != nil || dumpKey(date) != key {
				extra = append(extra, key)
				continue
			}
			versions = append(versions, version{stored{date, key, aws.ToString(v.VersionId)}, aws.ToTime(v.LastModified)})
		}
		for _, marker := range page.DeleteMarkers {
			extra = append(extra, aws.ToString(marker.Key))
		}
	}
	// 목록은 새 버전이 먼저라 뒤집어서 정렬하면 시각이 같을 때도 처음 것이 앞에 옴
	slices.Reverse(versions)
	slices.SortStableFunc(versions, func(x, y version) int {
		return cmp.Or(cmp.Compare(x.date, y.date), x.at.Compare(y.at))
	})
	for _, v := range versions {
		if len(dumps) > 0 && dumps[len(dumps)-1].key == v.key {
			extra = append(extra, v.key)
			continue
		}
		dumps = append(dumps, v.stored)
	}
	slices.Sort(extra)
	return dumps, extra, nil
}

func dumpKey(date string) string { return dumpPrefix + date + dumpSuffix }

// locked는 저장소에서 다시 읽은 잠금이 compliance 모드이고 5년을 채우는지 봄.
func (a Archive) locked(ctx context.Context, s stored) (bool, error) {
	until, err := retainUntil(s.date)
	if err != nil {
		return false, err
	}
	out, err := a.Client.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{Bucket: &a.Bucket, Key: &s.key, VersionId: &s.version})
	// 잠금이 없는 객체에 앞의 것은 S3와 Ceph RGW, 뒤의 것은 SeaweedFS가 돌려줌
	if code := apiCode(err); code == "NoSuchObjectLockConfiguration" || code == "ObjectLockConfigurationNotFoundError" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s의 잠금을 읽지 못함: %w", s.key, err)
	}
	return out.Retention != nil && out.Retention.Mode == types.ObjectLockRetentionModeCompliance &&
		!aws.ToTime(out.Retention.RetainUntilDate).Before(until), nil
}

func apiCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

// Export는 앞 덤프 다음의 연쇄를 오늘 날짜의 덤프로 내보냄. 오늘 덤프가 이미 있으면 다시 확인만 함.
// 앞 덤프나 DB의 연쇄가 어긋나면 내보내지 않고 Report에 적음. 오류는 내보냈다고 볼 수 없다는 뜻임.
func (a Archive) Export(ctx context.Context, conn *pgx.Conn, now time.Time) (actionlog.Report, error) {
	date := now.UTC().Format(time.DateOnly)
	dumps, _, err := a.list(ctx)
	if err != nil {
		return actionlog.Report{}, err
	}
	check := audit{now: now}
	for _, s := range dumps[max(0, len(dumps)-2):] {
		content, err := get(ctx, a.Client, a.Bucket, s.key, &s.version)
		if err != nil {
			return actionlog.Report{}, fmt.Errorf("%s를 읽지 못함: %w", s.key, err)
		}
		check.report = actionlog.Report{Head: check.report.Head} // 마지막 덤프의 어긋남만 봄. 그 앞은 Verify가 봄
		if _, err := check.next(s.date, content); err != nil {
			return actionlog.Report{}, err
		}
	}
	if len(check.report.Breaks) > 0 {
		return check.report, nil
	}
	if len(dumps) > 0 {
		last := dumps[len(dumps)-1]
		if last.date > date {
			return actionlog.Report{}, fmt.Errorf("오늘(%s)보다 뒤인 덤프 %s가 있음", date, last.key)
		}
		if last.date == date {
			return check.report, a.confirm(ctx, last, check.prev.SHA256)
		}
	}

	today := dump{Date: date, Prev: check.prev, After: check.report.Head}
	report, err := actionlog.Read(ctx, conn, today.After, func(row actionlog.Row) { today.Rows = append(today.Rows, row) })
	if err != nil {
		return actionlog.Report{}, fmt.Errorf("연쇄를 읽지 못함: %w", err)
	}
	if len(report.Breaks) > 0 {
		return report, nil
	}
	content, err := today.encode()
	if err != nil {
		return actionlog.Report{}, err
	}
	until, err := retainUntil(date)
	if err != nil {
		return actionlog.Report{}, err
	}
	sum := sha256.Sum256(content)
	key := dumpKey(date)
	out, err := a.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &a.Bucket, Key: &key, Body: bytes.NewReader(content), ContentType: aws.String("application/jsonl"),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum[:])),
		IfNoneMatch:    aws.String("*"), // 함께 실행된 다른 내보내기가 먼저 썼으면 실패함
		ObjectLockMode: types.ObjectLockModeCompliance, ObjectLockRetainUntilDate: &until,
	})
	if err != nil {
		return actionlog.Report{}, fmt.Errorf("%s를 쓰지 못함: %w", key, err)
	}
	return report, a.confirm(ctx, stored{date, key, aws.ToString(out.VersionId)}, hex.EncodeToString(sum[:]))
}

// confirm은 쓴 덤프를 다시 읽어 내용과 잠금을 확인함. 저장소가 잠금 헤더를 무시해도 쓰기는 성공하기 때문.
func (a Archive) confirm(ctx context.Context, s stored, sum string) error {
	content, err := get(ctx, a.Client, a.Bucket, s.key, &s.version)
	if err != nil {
		return fmt.Errorf("쓴 %s를 다시 읽지 못함: %w", s.key, err)
	}
	if got := sha256.Sum256(content); hex.EncodeToString(got[:]) != sum {
		return fmt.Errorf("다시 읽은 %s의 해시가 쓴 것과 다름", s.key)
	}
	locked, err := a.locked(ctx, s)
	if err != nil {
		return err
	}
	if !locked {
		return fmt.Errorf("%s에 5년의 compliance 잠금이 걸려 있지 않음", s.key)
	}
	return nil
}

// Verify는 저장소의 모든 덤프를 차례로 봄. DB는 보지 않음. visit에는 덤프마다 그 행을 넘김.
func (a Archive) Verify(ctx context.Context, now time.Time, visit func([]actionlog.Row) error) (actionlog.Report, error) {
	dumps, extra, err := a.list(ctx)
	if err != nil {
		return actionlog.Report{}, err
	}
	check := audit{now: now}
	for _, key := range extra {
		check.add(UnexpectedObject, key, 0)
	}
	for _, s := range dumps {
		content, err := get(ctx, a.Client, a.Bucket, s.key, &s.version)
		if err != nil {
			return actionlog.Report{}, fmt.Errorf("%s를 읽지 못함: %w", s.key, err)
		}
		rows, err := check.next(s.date, content)
		if err != nil {
			return actionlog.Report{}, err
		}
		locked, err := a.locked(ctx, s)
		if err != nil {
			return actionlog.Report{}, err
		}
		if !locked {
			check.add(LockMissing, s.date, 0)
		}
		if err := visit(rows); err != nil {
			return actionlog.Report{}, err
		}
	}
	last := ""
	if len(dumps) > 0 {
		last = dumps[len(dumps)-1].date
	}
	if last < now.UTC().AddDate(0, 0, -1).Format(time.DateOnly) {
		check.add(DumpStale, last, check.report.Head.Seq)
	}
	return check.report, nil
}

// Restore는 모든 덤프의 행을 빈 연쇄에 그대로 넣음. 어긋남이 있어도 넣고 Report에 적음.
func (a Archive) Restore(ctx context.Context, conn *pgx.Conn, now time.Time) (report actionlog.Report, err error) {
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var empty bool
		if err := tx.QueryRow(ctx, "SELECT seq = 0 AND NOT EXISTS (SELECT FROM action_log) FROM action_log_head FOR UPDATE").Scan(&empty); err != nil {
			return err
		}
		if !empty {
			return errors.New("연쇄가 비어 있지 않은 DB에는 복원하지 않음")
		}
		report, err = a.Verify(ctx, now, func(rows []actionlog.Row) error {
			_, err := tx.CopyFrom(ctx, pgx.Identifier{"action_log"}, []string{"seq", "ref", "kind", "digest", "prev_hash", "hash"},
				pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
					r := rows[i]
					return []any{r.Seq, r.Ref, r.Kind, r.Digest[:], r.Prev[:], r.Hash[:]}, nil
				}))
			return err
		})
		if err != nil {
			return err
		}
		if report.Rows == 0 {
			return errors.New("복원할 행이 없음")
		}
		_, err = tx.Exec(ctx, "UPDATE action_log_head SET seq = $1, hash = $2", report.Head.Seq, report.Head.Hash[:])
		return err
	})
	return report, err
}
