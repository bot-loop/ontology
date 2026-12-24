//go:build integration

package worm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
	"github.com/jackc/pgx/v5"

	"ontology/actionlog"
	"ontology/internal/pgtest"
)

const (
	api      = "ontology_api"
	exporter = "ontology_export"
	backer   = "ontology_backup"
	// bot-deploy의 versions.yaml과 같은 버전
	seaweed = "docker.io/chrislusf/seaweedfs:4.23@sha256:c6d6fb84b081f1f09bb089184ff4b45d2f163a1bfa8b354d04cf400c6e06f242"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	// docs/design/worm-export.md 「권한」의 문장
	pgtest.Run(t, pgtest.As("", "-c", `
		CREATE ROLE ontology_export LOGIN PASSWORD '`+pgtest.Password+`'; CREATE ROLE ontology_backup LOGIN PASSWORD '`+pgtest.Password+`';
		GRANT CONNECT ON DATABASE ontology TO ontology_export, ontology_backup; GRANT USAGE ON SCHEMA public TO ontology_export, ontology_backup`))
	pgtest.Run(t, pgtest.As(pgtest.Owner, "-c", `
		GRANT SELECT ON action_log, action_log_head TO ontology_export;
		GRANT SELECT ON action_log, action_ref, proposal_event, obj_proposal, obj_approval, obj_execution, obj_outcome TO ontology_backup;
		GRANT EXECUTE ON FUNCTION action_body(text, jsonb) TO ontology_backup;
		SELECT keep_policy(body, 'backup', 'FOR SELECT TO ontology_backup USING (true)')
		  FROM unnest('{proposal_event,obj_proposal,obj_approval,obj_execution,obj_outcome}'::regclass[]) AS body`))
	startStore(t)
	t.Run("내보내기와_복원", testExportRestore)
	t.Run("삭제_거부", testDeleteRefused)
	t.Run("같은_날_다시", testSameDay)
	t.Run("동시_내보내기", testConcurrentExport)
	t.Run("잠금_확인", testLock)
	t.Run("앞_덤프_변조", testTamperedPrevious)
	t.Run("DB_변조", testTamperedDatabase)
	t.Run("가린_덤프", testHiddenDump)
	t.Run("밀린_덤프", testStale)
	t.Run("복원_거부", testRestoreRefused)
	t.Run("개인정보", testPersonalData)
	t.Run("본문_백업의_보호", testBackupGuards)
	t.Run("되살리지_않음", testNoResurrection)
}

// startStore는 SeaweedFS 컨테이너를 띄우고 NewClient가 읽는 환경 변수를 정함.
func startStore(t *testing.T) {
	const key, secret = "test", "test-secret"
	id := strings.TrimSpace(output(t, "docker", "run", "-d", "-p", "127.0.0.1::8333", "-e", "AWS_ACCESS_KEY_ID="+key, "-e", "AWS_SECRET_ACCESS_KEY="+secret,
		// 버킷마다 볼륨을 하나씩만 만듦. 기본값 7이면 테스트의 버킷 수만으로 볼륨의 상한에 걸려 쓰기가 멈춤
		"-e", "WEED_MASTER_VOLUME_GROWTH_COPY_1=1", seaweed, "server", "-dir=/data", "-s3", "-master.volumeSizeLimitMB=100", "-volume.max=100"))
	t.Cleanup(func() { output(t, "docker", "rm", "-fv", id) })
	t.Setenv("AWS_ENDPOINT_URL_S3", "http://"+strings.TrimSpace(output(t, "docker", "port", id, "8333/tcp")))
	t.Setenv("AWS_ACCESS_KEY_ID", key)
	t.Setenv("AWS_SECRET_ACCESS_KEY", secret)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(500 * time.Millisecond) {
		if _, err := client(t).ListBuckets(t.Context(), &s3.ListBucketsInput{}); err == nil {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("저장소가 뜨지 않음: %v\n%s", err, output(t, "docker", "logs", "--tail", "30", id))
		}
	}
}

func output(t *testing.T, name string, args ...string) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, &stderr)
	}
	return string(out)
}

func client(t *testing.T) *s3.Client {
	t.Helper()
	c, err := NewClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// bucket은 그 테스트의 버킷을 만듦.
func bucket(t *testing.T, kind string, lock bool) string {
	t.Helper()
	sum := sha256.Sum256([]byte(t.Name()))
	name := kind + "-" + hex.EncodeToString(sum[:8])
	if _, err := client(t).CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: &name, ObjectLockEnabledForBucket: aws.Bool(lock)}); err != nil {
		t.Fatal(err)
	}
	return name
}

func newArchive(t *testing.T) Archive {
	t.Helper()
	return Archive{Client: client(t), Bucket: bucket(t, "worm", true)}
}

func newBodies(t *testing.T) Bodies {
	t.Helper()
	return Bodies{Client: client(t), Bucket: bucket(t, "body", false)}
}

func connect(t *testing.T, user string) *pgx.Conn {
	t.Helper()
	config, err := pgx.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.User, config.Password, config.Database = user, pgtest.Password, pgtest.Database
	conn, err := pgx.ConnectConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return conn
}

func must(t *testing.T, conn *pgx.Conn, statements ...string) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), conn, func(tx pgx.Tx) error {
		for _, sql := range statements {
			if _, err := tx.Exec(t.Context(), sql); err != nil {
				return fmt.Errorf("%s: %w", sql, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// fresh는 앞 테스트의 기록을 비워 막 마이그레이션한 DB와 같게 만들고 소유자의 접속을 돌려줌.
func fresh(t *testing.T) *pgx.Conn {
	t.Helper()
	owner := connect(t, pgtest.Owner)
	must(t, owner, `TRUNCATE proposal_event, action_ref, action_log, action_log_head, obj_proposal, obj_approval, obj_execution, obj_outcome,
			obj_proposal_history, obj_approval_history, obj_execution_history, obj_outcome_history`,
		"INSERT INTO action_log_head (seq, hash) VALUES (0, decode(repeat('00', 32), 'hex'))")
	return owner
}

func proposal(id string) string {
	return `INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, requested_by, params, reason, expires_at)
		VALUES ('proposal:` + id + `', 'api', '1', now(), '{a,b}', 'block_ip', 'person:1', '{"ip": "192.0.2.1", "note": null}', '"따옴표"와 \ 가 든 글', now() + interval '1h')`
}

func event(id, proposal, status string) string {
	return fmt.Sprintf(`INSERT INTO proposal_event (id, proposal, status, actor, occurred_at)
		VALUES ('proposal_event:%s', 'proposal:%s', '%s', 'person:1', now())`, id, proposal, status)
}

func approval(id, proposal string) string {
	return fmt.Sprintf(`INSERT INTO obj_approval (id, source_system, source_version, observed_at, markings, proposal, approver, decision, decided_at)
		VALUES ('approval:%s', 'api', '1', now(), '{}', 'proposal:%s', 'person:2', 'approve', now())`, id, proposal)
}

// day는 오늘에서 n일 뒤. 잠금의 날짜가 지금보다 뒤여야 하므로 실제 시계에서 셈.
func day(n int) time.Time { return time.Now().UTC().AddDate(0, 0, n) }

func date(n int) string { return day(n).Format(time.DateOnly) }

// export는 내보내고 어긋남이 원하는 것과 같은지 봄.
func export(t *testing.T, a Archive, now time.Time, want ...actionlog.Break) actionlog.Report {
	t.Helper()
	report, err := a.Export(t.Context(), connect(t, exporter), now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(report.Breaks, want) {
		t.Fatalf("내보내기의 어긋남 %v, 원함 %v", report.Breaks, want)
	}
	return report
}

func verify(t *testing.T, a Archive, now time.Time, want ...actionlog.Break) actionlog.Report {
	t.Helper()
	report, err := a.Verify(t.Context(), now, func([]actionlog.Row) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(report.Breaks, want) {
		t.Fatalf("검사의 어긋남 %v, 원함 %v", report.Breaks, want)
	}
	return report
}

func dates(t *testing.T, a Archive) []string {
	t.Helper()
	dumps, _, err := a.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, d := range dumps {
		all = append(all, d.date)
	}
	return all
}

func expectDates(t *testing.T, a Archive, days ...int) {
	t.Helper()
	var want []string
	for _, n := range days {
		want = append(want, date(n))
	}
	if got := dates(t, a); !slices.Equal(got, want) {
		t.Errorf("덤프 %v, 원함 %v", got, want)
	}
}

func backup(t *testing.T, b Bodies, written, erased int) {
	t.Helper()
	conn := connect(t, backer)
	must(t, conn, "SET timezone = 'America/Los_Angeles'")
	gotWritten, gotErased, err := b.Backup(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if gotWritten != written || gotErased != erased {
		t.Errorf("쓴 본문 %d개, 지운 백업 %d개. 원함 %d, %d", gotWritten, gotErased, written, erased)
	}
}

func expectIntact(t *testing.T, conn *pgx.Conn, anchor actionlog.Point, bodies bool) {
	t.Helper()
	report, err := actionlog.Verify(t.Context(), conn, actionlog.Point{}, []actionlog.Point{anchor}, bodies)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Breaks) > 0 || report.Head != anchor {
		t.Errorf("DB의 어긋남 %v, 머리 %s. 원함 %s", report.Breaks, report.Head, anchor)
	}
}

func rowText(t *testing.T, conn *pgx.Conn, sql string) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), sql)
	if err != nil {
		t.Fatal(err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func testExportRestore(t *testing.T) {
	a, b, owner, writer := newArchive(t), newBodies(t), fresh(t), connect(t, api)
	must(t, writer, proposal("1"), event("1", "1", "approved"))
	if report := export(t, a, day(0)); report.Rows != 2 || report.Head.Seq != 2 {
		t.Errorf("첫날 %+v", report)
	}
	must(t, writer, approval("1", "1"), event("2", "1", "executed"), proposal("2"))
	if report := export(t, a, day(1)); report.Rows != 3 || report.Head.Seq != 5 {
		t.Errorf("둘째 날 %+v", report)
	}
	export(t, a, day(2)) // 기록이 없는 날
	expectDates(t, a, 0, 1, 2)
	report := verify(t, a, day(2))
	if report.Rows != 5 || report.Head.Seq != 5 {
		t.Errorf("검사 %+v", report)
	}
	backup(t, b, 5, 0)
	backup(t, b, 0, 0)

	const chainText = "SELECT l::text FROM action_log l ORDER BY seq"
	const bodyText = `SELECT action_body('proposal', to_jsonb(p)) || p.status FROM obj_proposal p
		UNION ALL SELECT action_body('proposal_event', to_jsonb(e)) FROM proposal_event e UNION ALL SELECT action_body('approval', to_jsonb(a)) FROM obj_approval a ORDER BY 1`
	wantChain, wantBodies := rowText(t, owner, chainText), rowText(t, owner, bodyText)
	restored := fresh(t)
	got, err := a.Restore(t.Context(), restored, day(2))
	if err != nil || len(got.Breaks) > 0 || got.Head != report.Head {
		t.Fatalf("복원 %+v, 오류 %v", got, err)
	}
	expectIntact(t, restored, report.Head, false)
	if n, err := b.Restore(t.Context(), restored); err != nil || n != 5 {
		t.Fatalf("복원한 본문 %d개, 오류 %v", n, err)
	}
	expectIntact(t, restored, report.Head, true)
	if got := rowText(t, restored, chainText); !slices.Equal(got, wantChain) {
		t.Errorf("복원한 연쇄 %q, 원함 %q", got, wantChain)
	}
	if got := rowText(t, restored, bodyText); !slices.Equal(got, wantBodies) {
		t.Errorf("복원한 본문 %q, 원함 %q", got, wantBodies)
	}
	// 복원한 DB에서 기록과 내보내기가 이어짐
	must(t, connect(t, api), event("3", "2", "approved"))
	if report := export(t, a, day(3)); report.Head.Seq != 6 {
		t.Errorf("복원한 뒤의 내보내기 %+v", report)
	}
	verify(t, a, day(3))
}

func testDeleteRefused(t *testing.T) {
	a := newArchive(t)
	fresh(t)
	must(t, connect(t, api), proposal("1"))
	export(t, a, day(0))
	dumps, _, err := a.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	key, version := &dumps[0].key, &dumps[0].version
	short := day(1)
	for name, call := range map[string]func() error{
		"버전 삭제": func() error {
			_, err := a.Client.DeleteObject(t.Context(), &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: key, VersionId: version})
			return err
		},
		"governance 우회 삭제": func() error {
			_, err := a.Client.DeleteObject(t.Context(), &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: key, VersionId: version, BypassGovernanceRetention: aws.Bool(true)})
			return err
		},
		"보관 단축": func() error {
			_, err := a.Client.PutObjectRetention(t.Context(), &s3.PutObjectRetentionInput{Bucket: &a.Bucket, Key: key, VersionId: version, BypassGovernanceRetention: aws.Bool(true),
				Retention: &types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeCompliance, RetainUntilDate: &short}})
			return err
		},
		"governance로 바꿈": func() error {
			until := day(3000)
			_, err := a.Client.PutObjectRetention(t.Context(), &s3.PutObjectRetentionInput{Bucket: &a.Bucket, Key: key, VersionId: version, BypassGovernanceRetention: aws.Bool(true),
				Retention: &types.ObjectLockRetention{Mode: types.ObjectLockRetentionModeGovernance, RetainUntilDate: &until}})
			return err
		},
	} {
		if err := call(); apiCode(err) != "AccessDenied" {
			t.Errorf("%s: 오류 %v, 원함 AccessDenied", name, err)
		}
	}
	if _, err := a.Client.DeleteBucket(t.Context(), &s3.DeleteBucketInput{Bucket: &a.Bucket}); err == nil {
		t.Error("잠근 덤프가 든 버킷을 지움")
	}
	verify(t, a, day(0))
}

func testSameDay(t *testing.T) {
	a := newArchive(t)
	fresh(t)
	writer := connect(t, api)
	must(t, writer, proposal("1"))
	export(t, a, day(0))
	must(t, writer, proposal("2"))
	if report := export(t, a, day(0)); report.Head.Seq != 1 {
		t.Errorf("같은 날 다시 내보낸 머리 %s", report.Head)
	}
	if report := export(t, a, day(1)); report.Head.Seq != 2 || report.Rows != 1 {
		t.Errorf("다음 날 %+v", report)
	}
	export(t, a, day(3))
	// 시계가 뒤로 간 날. 그 날짜의 덤프는 아직 없음
	if _, err := a.Export(t.Context(), connect(t, exporter), day(2)); err == nil {
		t.Error("마지막 덤프보다 이른 날짜로 내보냄")
	}
	expectDates(t, a, 0, 1, 3)
	verify(t, a, day(3))
}

func testConcurrentExport(t *testing.T) {
	a := newArchive(t)
	fresh(t)
	must(t, connect(t, api), proposal("1"))
	const runs = 4
	done := make(chan error, runs)
	for range runs {
		conn := connect(t, exporter)
		go func() {
			_, err := a.Export(t.Context(), conn, day(0))
			done <- err
		}()
	}
	succeeded := 0
	for range runs {
		if err := <-done; err == nil {
			succeeded++
		} else if apiCode(err) != "PreconditionFailed" {
			t.Errorf("오류 %v, 원함 PreconditionFailed", err)
		}
	}
	if succeeded == 0 {
		t.Error("모두 실패함")
	}
	verify(t, a, day(0)) // 덮어쓴 버전이 있으면 unexpected_object
}

// altered는 서명하기 전에 쓰기 요청을 고치는 클라이언트. 잠금 헤더를 무시하거나 다르게 적용하는 저장소를 흉내 냄.
func altered(t *testing.T, change func(*s3.PutObjectInput)) *s3.Client {
	t.Helper()
	return s3.New(client(t).Options(), func(o *s3.Options) {
		o.APIOptions = append(slices.Clone(o.APIOptions), func(stack *middleware.Stack) error {
			return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("altered", func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
				if put, ok := in.Parameters.(*s3.PutObjectInput); ok {
					change(put)
				}
				return next.HandleInitialize(ctx, in)
			}), middleware.Before)
		})
	})
}

func testLock(t *testing.T) {
	fresh(t)
	must(t, connect(t, api), proposal("1"))
	for name, change := range map[string]func(*s3.PutObjectInput){
		"잠금 없음":         func(p *s3.PutObjectInput) { p.ObjectLockMode, p.ObjectLockRetainUntilDate = "", nil },
		"governance 모드": func(p *s3.PutObjectInput) { p.ObjectLockMode = types.ObjectLockModeGovernance },
		"하루 짧은 보관": func(p *s3.PutObjectInput) {
			p.ObjectLockRetainUntilDate = aws.Time(p.ObjectLockRetainUntilDate.AddDate(0, 0, -1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newArchive(t)
			weak := Archive{Client: altered(t, change), Bucket: a.Bucket}
			for _, archive := range []Archive{weak, a} { // 뒤의 것은 같은 날 다시 실행한 내보내기
				if _, err := archive.Export(t.Context(), connect(t, exporter), day(0)); err == nil || !strings.Contains(err.Error(), "compliance 잠금") {
					t.Errorf("오류 %v, 원함 잠금 오류", err)
				}
			}
			verify(t, a, day(0), actionlog.Break{Code: LockMissing, Record: date(0)})
		})
	}
	t.Run("쓴 것과 다른 내용", func(t *testing.T) {
		a := Archive{Bucket: bucket(t, "worm", true), Client: altered(t, func(p *s3.PutObjectInput) { p.Body, p.ChecksumSHA256 = strings.NewReader("{}\n"), nil })}
		if _, err := a.Export(t.Context(), connect(t, exporter), day(0)); err == nil || !strings.Contains(err.Error(), "해시가 쓴 것과 다름") {
			t.Errorf("오류 %v, 원함 해시 오류", err)
		}
	})
	t.Run("잠금을 켜지 않은 버킷", func(t *testing.T) {
		a := Archive{Client: client(t), Bucket: bucket(t, "worm", false)}
		if _, err := a.Export(t.Context(), connect(t, exporter), day(0)); err == nil {
			t.Error("내보냄")
		}
		expectDates(t, a)
	})
}

// store는 잠그지 않은 덤프를 직접 씀. 정상 경로로는 만들 수 없는 저장소 상태를 만들 때 씀.
func store(t *testing.T, a Archive, date string, content []byte) {
	t.Helper()
	if _, err := a.Client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: &a.Bucket, Key: aws.String(dumpKey(date)), Body: bytes.NewReader(content)}); err != nil {
		t.Fatal(err)
	}
}

func testTamperedPrevious(t *testing.T) {
	fresh(t)
	writer := connect(t, api)
	must(t, writer, proposal("1"))
	good := newArchive(t)
	export(t, good, day(0))
	export(t, good, day(1))
	must(t, writer, proposal("2"))
	var contents [][]byte
	dumps, _, err := good.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range dumps {
		content, err := get(t.Context(), good.Client, good.Bucket, s.key, &s.version)
		if err != nil {
			t.Fatal(err)
		}
		contents = append(contents, content)
	}
	forged, err := decode(contents[0])
	if err != nil {
		t.Fatal(err)
	}
	forged.Rows[0].Kind = "proposal:open_pr"
	forged.Rows[0].Hash = forged.Rows[0].Sum()
	changed, err := forged.encode()
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		first []byte
		want  []actionlog.Break
	}{
		"그대로":   {contents[0], nil},
		"내용 변경": {changed, []actionlog.Break{{Code: DumpPrevMismatch, Seq: 1, Record: date(1)}, {Code: DumpGap, Seq: 1, Record: date(1)}}},
		"깨진 파일": {contents[0][:40], []actionlog.Break{{Code: DumpPrevMismatch, Seq: 1, Record: date(1)}}},
	} {
		t.Run(name, func(t *testing.T) {
			a := newArchive(t)
			store(t, a, date(0), test.first)
			store(t, a, date(1), contents[1])
			export(t, a, day(2), test.want...)
			if test.want == nil {
				expectDates(t, a, 0, 1, 2)
			} else {
				expectDates(t, a, 0, 1)
			}
		})
	}
	t.Run("앞 덤프 없음", func(t *testing.T) {
		a := newArchive(t)
		store(t, a, date(1), contents[1])
		export(t, a, day(2), actionlog.Break{Code: DumpMissing, Seq: 1, Record: date(1)})
		expectDates(t, a, 1)
	})
}

func testTamperedDatabase(t *testing.T) {
	const rehash = "UPDATE action_log SET kind = 'proposal:open_pr', hash = action_log_hash(seq, prev_hash, ref, digest, 'proposal:open_pr') WHERE seq = 2"
	for name, test := range map[string]struct {
		sql  []string
		want actionlog.Break
	}{
		"내보낸 행을 고치고 머리도 맞춤": {[]string{rehash, "UPDATE action_log_head SET hash = (SELECT hash FROM action_log WHERE seq = 2)"}, actionlog.Break{Code: actionlog.HeadMismatch, Seq: 2}},
		"내보낸 행을 지움":         {[]string{"DELETE FROM action_log WHERE seq = 2", "UPDATE action_log_head SET (seq, hash) = (SELECT seq, hash FROM action_log WHERE seq = 1)"}, actionlog.Break{Code: actionlog.HeadMismatch, Seq: 2}},
	} {
		t.Run(name, func(t *testing.T) {
			a, owner := newArchive(t), fresh(t)
			must(t, connect(t, api), proposal("1"), proposal("2"))
			export(t, a, day(0))
			must(t, owner, test.sql...)
			export(t, a, day(1), test.want)
			expectDates(t, a, 0)
		})
	}
}

func testHiddenDump(t *testing.T) {
	a := newArchive(t)
	fresh(t)
	writer := connect(t, api)
	must(t, writer, proposal("1"))
	export(t, a, day(0))
	must(t, writer, proposal("2"))
	export(t, a, day(1))
	// 잠근 객체도 버전을 적지 않은 삭제와 덮어쓰기는 받아들여짐
	if _, err := a.Client.DeleteObject(t.Context(), &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: aws.String(dumpKey(date(0)))}); err != nil {
		t.Fatal(err)
	}
	store(t, a, date(1), []byte("{}\n"))
	store(t, a, "latest", []byte("{}\n"))
	// 가려도 맨 처음 버전으로 이어서 내보냄
	if report := export(t, a, day(2)); report.Head.Seq != 2 {
		t.Errorf("머리 %s", report.Head)
	}
	expectDates(t, a, 0, 1, 2)
	report := verify(t, a, day(2), actionlog.Break{Code: UnexpectedObject, Record: dumpKey(date(0))},
		actionlog.Break{Code: UnexpectedObject, Record: dumpKey(date(1))}, actionlog.Break{Code: UnexpectedObject, Record: dumpKey("latest")})
	if report.Rows != 2 {
		t.Errorf("행 %d개, 원함 2", report.Rows)
	}
}

func testStale(t *testing.T) {
	a := newArchive(t)
	fresh(t)
	verify(t, a, day(0), actionlog.Break{Code: DumpStale})
	must(t, connect(t, api), proposal("1"))
	export(t, a, day(0))
	verify(t, a, day(1))
	verify(t, a, day(2), actionlog.Break{Code: DumpStale, Seq: 1, Record: date(0)})
}

func testRestoreRefused(t *testing.T) {
	a, owner := newArchive(t), fresh(t)
	if _, err := a.Restore(t.Context(), owner, day(0)); err == nil {
		t.Error("덤프가 없는데 복원에 성공함")
	}
	must(t, connect(t, api), proposal("1"))
	export(t, a, day(0))
	must(t, owner, "DELETE FROM action_log") // 앞부분을 정리한 DB. 행은 없어도 번호가 이어지는 중임
	if _, err := a.Restore(t.Context(), owner, day(0)); err == nil {
		t.Error("쓰고 있는 DB에 복원함")
	}
}

// everything은 버킷에 있는 모든 버전의 이름과 내용.
func everything(t *testing.T, c *s3.Client, bucket string) string {
	t.Helper()
	page, err := c.ListObjectVersions(t.Context(), &s3.ListObjectVersionsInput{Bucket: &bucket})
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToBool(page.IsTruncated) {
		t.Fatal("목록이 한 쪽을 넘어 일부만 검색하게 됨")
	}
	var all strings.Builder
	for _, v := range page.Versions {
		content, err := get(t.Context(), c, bucket, *v.Key, v.VersionId)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&all, "%s\n%s\n", *v.Key, content)
	}
	return all.String()
}

func testPersonalData(t *testing.T) {
	a, b, owner, writer := newArchive(t), newBodies(t), fresh(t), connect(t, api)
	const name, phone = "가나다 홍길동", "010-0000-1234"
	must(t, writer, `INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, requested_by, params, reason)
		VALUES ('proposal:pii', 'api', '1', now(), '{}', 'block_ip', 'person:1', '{"name": "`+name+`"}', '`+name+` `+phone+`')`,
		event("pii", "pii", "approved"), approval("pii", "pii"), proposal("kept"))
	export(t, a, day(0))
	backup(t, b, 4, 0)

	traces := []string{name, phone, "proposal:pii", "proposal_event:pii", "approval:pii"}
	if text := everything(t, b.Client, b.Bucket); !strings.Contains(text, name) || !strings.Contains(text, phone) || !strings.Contains(text, "approval:pii") {
		t.Fatal("본문 백업에 넣은 글이 없어 아래 검색이 아무것도 확인하지 못함")
	}
	for _, body := range append(rowText(t, owner, "SELECT action_body('proposal', to_jsonb(p)) FROM obj_proposal p"), traces...) {
		sum := sha256.Sum256([]byte(body))
		traces = append(traces, hex.EncodeToString([]byte(body)), hex.EncodeToString(sum[:]))
	}
	traces = append(traces, rowText(t, owner, "SELECT encode(salt, 'hex') FROM action_ref WHERE record_id LIKE '%:pii'")...)
	traces = append(traces, rowText(t, owner, "SELECT encode(salt, 'base64') FROM action_ref WHERE record_id LIKE '%:pii'")...)

	must(t, owner, "SELECT erase_action('proposal:pii')")
	backup(t, b, 0, 3)
	report := export(t, a, day(1))
	places := map[string]string{"본문 백업": everything(t, b.Client, b.Bucket), "WORM 덤프": everything(t, a.Client, a.Bucket)}
	for _, table := range rowText(t, owner, "SELECT relname::text FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')") {
		places["표 "+table] = strings.Join(rowText(t, owner, "SELECT t::text FROM "+pgx.Identifier{table}.Sanitize()+" t"), "\n")
	}
	if !strings.Contains(places["본문 백업"], "proposal:kept") || !strings.Contains(places["WORM 덤프"], `"kind":"erase"`) {
		t.Fatal("검색할 백업이나 덤프가 비어 있음")
	}
	for place, text := range places {
		for _, trace := range traces {
			if strings.Contains(text, trace) {
				t.Errorf("지운 뒤에 %s에 %q가 남음", place, trace)
			}
		}
	}

	restored := fresh(t)
	if _, err := a.Restore(t.Context(), restored, day(1)); err != nil {
		t.Fatal(err)
	}
	if n, err := b.Restore(t.Context(), restored); err != nil || n != 1 {
		t.Fatalf("복원한 본문 %d개, 오류 %v", n, err)
	}
	expectIntact(t, restored, report.Head, true)
}

func testBackupGuards(t *testing.T) {
	b, owner := newBodies(t), fresh(t)
	must(t, connect(t, api), proposal("1"), proposal("2"))
	backup(t, b, 2, 0)
	expect := func(what, message string) {
		t.Helper()
		if _, _, err := b.Backup(t.Context(), connect(t, backer)); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: 오류 %v, 원함 %q", what, err, message)
		}
		if left, err := b.list(t.Context()); err != nil || len(left) != 2 {
			t.Errorf("%s: 남은 백업 %d개, 오류 %v", what, len(left), err)
		}
	}
	must(t, owner, "DELETE FROM action_ref WHERE record_id = 'proposal:1'")
	expect("몰래 지운 기록", "백업 1개")
	fresh(t)
	expect("빈 DB", "백업 2개")

	must(t, connect(t, api), proposal("3"))
	must(t, owner, "DELETE FROM obj_proposal")
	if _, _, err := (Bodies{Client: b.Client, Bucket: bucket(t, "lost", false)}).Backup(t.Context(), connect(t, backer)); err == nil || !strings.Contains(err.Error(), "proposal:3") {
		t.Errorf("본문이 없는 기록: 오류 %v", err)
	}

	versioned := Bodies{Client: b.Client, Bucket: bucket(t, "versioned", true)}
	if _, _, err := versioned.Backup(t.Context(), connect(t, backer)); err == nil || !strings.Contains(err.Error(), "버전 관리") {
		t.Errorf("버전 관리를 켠 버킷: 오류 %v", err)
	}
}

func testNoResurrection(t *testing.T) {
	a, b, owner := newArchive(t), newBodies(t), fresh(t)
	must(t, connect(t, api), proposal("1"), proposal("2"))
	backup(t, b, 2, 0)
	must(t, owner, "SELECT erase_action('proposal:1')") // 백업에는 아직 남아 있음
	report := export(t, a, day(0))
	ref := rowText(t, owner, "SELECT replace(ref::text, '-', '') FROM action_ref")[0]
	restored := fresh(t)
	if _, err := a.Restore(t.Context(), restored, day(0)); err != nil {
		t.Fatal(err)
	}
	if n, err := b.Restore(t.Context(), restored); err != nil || n != 1 {
		t.Fatalf("복원한 본문 %d개, 오류 %v", n, err)
	}
	expectIntact(t, restored, report.Head, true)

	// 바뀐 백업은 넣지 않음
	key := bodyPrefix + ref + bodySuffix
	content, err := get(t.Context(), b.Client, b.Bucket, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: &b.Bucket, Key: &key, Body: bytes.NewReader(bytes.Replace(content, []byte("person:1"), []byte("person:2"), 1))}); err != nil {
		t.Fatal(err)
	}
	again := fresh(t)
	if _, err := a.Restore(t.Context(), again, day(0)); err != nil {
		t.Fatal(err)
	}
	if n, err := b.Restore(t.Context(), again); err == nil {
		t.Errorf("바뀐 백업 %d개를 복원함", n)
	}
}
