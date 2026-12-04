package jobs_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"superknowledge/config"
	"superknowledge/internal/db"
	"superknowledge/internal/jobs"
)

func newRecoveryQueue(t *testing.T, ctx context.Context, suffix string) (*jobs.Scheduler, *asynq.Inspector, string) {
	t.Helper()
	database, url := os.Getenv("SK_TEST_DATABASE_URL"), os.Getenv("SK_TEST_QUEUE_REDIS_URL")
	if url == "" {
		url = os.Getenv("SK_TEST_REDIS_URL")
	}
	if database == "" || url == "" {
		t.Skip("queue recovery tests require PostgreSQL and Redis")
	}
	pool, err := db.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	config, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	settings := config.Queues
	settings.DeliveryInterval = 100 * time.Millisecond
	settings.ReconcileInterval = 250 * time.Millisecond
	settings.LeaseDuration = 3 * time.Second
	settings.HeartbeatInterval = time.Second
	settings.RetryBase = time.Second
	for name, p := range settings.Pools {
		q := make(map[string]int)
		for queue, weight := range p.Queues {
			q[suffix+"-"+queue] = weight
		}
		p.Queues = q
		settings.Pools[name] = p
	}
	for kind, spec := range settings.Tasks {
		spec.Queue = suffix + "-" + spec.Queue
		settings.Tasks[kind] = spec
	}
	configTask := settings.Tasks[jobs.Ingest]
	configTask.Timeout = 4 * time.Minute
	settings.Tasks[jobs.Ingest] = configTask
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue, err := jobs.New(pool, url, settings, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(queue.Close)
	conn, err := asynq.ParseRedisURI(url)
	if err != nil {
		t.Fatal(err)
	}
	inspector := asynq.NewInspector(conn)
	t.Cleanup(func() { _ = inspector.Close() })
	return queue, inspector, configTask.Queue
}

func stageRecoveryJob(t *testing.T, ctx context.Context, q *jobs.Scheduler, tenant string) jobs.Job {
	t.Helper()
	var job jobs.Job
	if err := pgx.BeginFunc(ctx, q.DB, func(tx pgx.Tx) error {
		var err error
		job, err = q.Stage(ctx, tx, jobs.Job{Kind: jobs.Ingest, Tenant: tenant, Target: "document"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return job
}

func waitDone(t *testing.T, ctx context.Context, q *jobs.Scheduler, id string) jobs.Job {
	t.Helper()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		job, err := q.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State == "done" {
			return job
		}
		if jobs.Terminal(job.State) {
			t.Fatalf("job ended %s: %s", job.State, job.Error)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("job still %s: %v", job.State, ctx.Err())
		case <-tick.C:
		}
	}
}

func TestLedgerRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	suffix := "recovery-" + uuid.NewString()
	q, inspector, name := newRecoveryQueue(t, ctx, suffix)
	t.Cleanup(func() {
		_ = inspector.DeleteQueue(name, true)
		_, err := q.DB.Exec(context.Background(), "DELETE FROM sk_jobs WHERE tenant=$1", suffix)
		if err != nil {
			t.Error(err)
		}
	})
	q.Handlers[jobs.Ingest] = func(context.Context, jobs.Job) (jobs.Outcome, error) { return jobs.Outcome{Result: "completed"}, nil }

	lost := stageRecoveryJob(t, ctx, q, suffix)
	erased := stageRecoveryJob(t, ctx, q, suffix)
	if err := q.Deliver(ctx, erased); err != nil {
		t.Fatal(err)
	}
	// This queue is unique to the test. Removing it reproduces the loss of its Redis records.
	if err := inspector.DeleteQueue(name, true); err != nil {
		t.Fatal(err)
	}
	stop, err := q.Start(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if stop != nil {
			stop()
		}
	})
	t.Run("missing delivery", func(t *testing.T) {
		if done := waitDone(t, ctx, q, lost.ID); done.Attempt != 1 {
			t.Fatalf("unexpected attempt count: %d", done.Attempt)
		}
	})
	t.Run("Redis data loss", func(t *testing.T) {
		if done := waitDone(t, ctx, q, erased.ID); done.Attempt != 1 {
			t.Fatalf("unexpected attempt count: %d", done.Attempt)
		}
	})
	stop()
	stop = nil
	crash := stageRecoveryJob(t, ctx, q, suffix)
	if err := q.Deliver(ctx, crash); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, binary, "-test.run=^TestCrashWorkerProcess$")
	child.Env = append(os.Environ(), "SK_TEST_CRASH_QUEUE="+suffix, "SK_TEST_CRASH_ID="+crash.ID)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 74 {
		t.Fatalf("crash worker: %v\n%s", err, out)
	}
	running, err := q.Get(ctx, crash.ID)
	if err != nil || running.State != "running" || running.Attempt != 1 {
		t.Fatalf("crash was not recorded: %+v %v", running, err)
	}

	stop, err = q.Start(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("worker process exit", func(t *testing.T) {
		if done := waitDone(t, ctx, q, crash.ID); done.Attempt != 2 {
			t.Fatalf("unexpected attempt count: %d", done.Attempt)
		}
	})
}

func TestCrashWorkerProcess(t *testing.T) {
	suffix := os.Getenv("SK_TEST_CRASH_QUEUE")
	if suffix == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	q, _, _ := newRecoveryQueue(t, ctx, suffix)
	q.Handlers[jobs.Ingest] = func(_ context.Context, j jobs.Job) (jobs.Outcome, error) {
		if j.ID == os.Getenv("SK_TEST_CRASH_ID") {
			os.Exit(74)
		}
		return jobs.Outcome{}, errors.New("unexpected task")
	}
	stop, err := q.Start(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	<-ctx.Done()
	t.Fatal("crash task was not picked up")
}
