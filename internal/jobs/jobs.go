package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	Ingest    = "doc.ingest"
	Convert   = "doc.convert"
	PDFPage   = "pdf.page"
	PDFVision = "pdf.vision"
	AgentRun  = "agent.run"
	Summary   = "summary.refresh"
)

type Task struct {
	Queue   string        `yaml:"queue"`
	Timeout time.Duration `yaml:"timeout"`
	Retries int           `yaml:"retries"`
}
type Pool struct {
	Concurrency int            `yaml:"concurrency"`
	Queues      map[string]int `yaml:"queues"`
}
type Settings struct {
	Tasks             map[string]Task `yaml:"tasks"`
	Pools             map[string]Pool `yaml:"pools"`
	RedisURL          string          `yaml:"redis_url"`
	DeliveryInterval  time.Duration   `yaml:"delivery_interval"`
	ReconcileInterval time.Duration   `yaml:"reconcile_interval"`
	OperationTimeout  time.Duration   `yaml:"operation_timeout"`
	ShutdownTimeout   time.Duration   `yaml:"shutdown_timeout"`
	LeaseDuration     time.Duration   `yaml:"lease_duration"`
	HeartbeatInterval time.Duration   `yaml:"heartbeat_interval"`
	RetryBase         time.Duration   `yaml:"retry_base"`
	RetryMax          time.Duration   `yaml:"retry_max"`
	BatchSize         int             `yaml:"batch_size"`
}

func (s Settings) Validate() error {
	if s.DeliveryInterval <= 0 || s.ReconcileInterval <= 0 || s.OperationTimeout <= 0 || s.ShutdownTimeout <= 0 || s.BatchSize < 1 {
		return errors.New("invalid queue timing or batch size")
	}
	if s.HeartbeatInterval <= 0 || s.LeaseDuration <= s.HeartbeatInterval ||
		s.RetryBase < time.Second || s.RetryMax < s.RetryBase {
		return errors.New("invalid queue lease or retry timing")
	}
	queues := make(map[string]bool)
	for name, p := range s.Pools {
		if p.Concurrency < 1 || len(p.Queues) == 0 {
			return fmt.Errorf("invalid queue pool %s", name)
		}
		for q, weight := range p.Queues {
			if q == "" || weight < 1 || queues[q] {
				return fmt.Errorf("invalid or repeated queue %q", q)
			}
			queues[q] = true
		}
	}
	for kind, t := range s.Tasks {
		if !queues[t.Queue] || t.Timeout < time.Second || t.Retries < 0 {
			return fmt.Errorf("invalid task configuration for %s", kind)
		}
	}
	for _, kind := range []string{Ingest, Convert, PDFPage, PDFVision, AgentRun, Summary} {
		if _, ok := s.Tasks[kind]; !ok {
			return fmt.Errorf("missing task configuration for %s", kind)
		}
	}
	return nil
}

type Job struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"`
	Queue   string          `json:"queue"`
	Tenant  string          `json:"-"`
	Target  string          `json:"-"`
	Parent  string          `json:"-"`
	Payload json.RawMessage `json:"-"`
	State   string          `json:"state"`
	Attempt int             `json:"attempt"`
	Pending int             `json:"pending_children"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Next    *time.Time      `json:"next_attempt_at,omitempty"`
}

type Outcome struct {
	Result      any
	Children    int
	Write       func(context.Context, pgx.Tx) error
	AfterCommit func(context.Context)
}

type Handler func(context.Context, Job) (Outcome, error)
type Finalizer func(context.Context, pgx.Tx, Job) (Outcome, error)
type Failure func(context.Context, pgx.Tx, Job) error

type Scheduler struct {
	DB              *pgxpool.Pool
	settings        Settings
	conn            asynq.RedisConnOpt
	client          *asynq.Client
	inspector       *asynq.Inspector
	log             *slog.Logger
	dispatchSlots   chan struct{}
	dispatched      sync.WaitGroup
	dispatchContext context.Context
	stopDispatch    context.CancelFunc
	Handlers        map[string]Handler
	Finalizers      map[string]Finalizer
	Failures        map[string]Failure
	Repair          func(context.Context) error
}

func New(db *pgxpool.Pool, url string, settings Settings, log *slog.Logger) (*Scheduler, error) {
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	if settings.RedisURL != "" {
		url = settings.RedisURL
	}
	conn, err := asynq.ParseRedisURI(url)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{DB: db, settings: settings, conn: conn, client: asynq.NewClient(conn),
		dispatchSlots: make(chan struct{}, settings.BatchSize), dispatchContext: ctx, stopDispatch: cancel,
		inspector: asynq.NewInspector(conn), log: log, Handlers: map[string]Handler{}, Finalizers: map[string]Finalizer{}, Failures: map[string]Failure{}}, nil
}
func (s *Scheduler) Close() {
	s.stopDispatch()
	s.dispatched.Wait()
	_ = s.client.Close()
	_ = s.inspector.Close()
}

func (s *Scheduler) Ping() error { return s.client.Ping() }

func (s *Scheduler) Stage(ctx context.Context, tx pgx.Tx, j Job) (Job, error) {
	spec, ok := s.settings.Tasks[j.Kind]
	if !ok {
		return Job{}, fmt.Errorf("unknown task %q", j.Kind)
	}
	if j.ID == "" {
		j.ID = uuid.NewString()
	}
	if len(j.Payload) == 0 {
		j.Payload = json.RawMessage("{}")
	}
	return scan(tx.QueryRow(ctx, `INSERT INTO sk_jobs(id,kind,queue,tenant,target,parent_id,payload)
  VALUES($1,$2,$3,$4,$5,nullif($6,''),$7) RETURNING `+columns,
		j.ID, j.Kind, spec.Queue, j.Tenant, j.Target, j.Parent, j.Payload))
}

const columns = `id,kind,queue,tenant,target,coalesce(parent_id,''),payload,state,attempt,pending_children,result,error,next_attempt_at`

func scan(row pgx.Row) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.Kind, &j.Queue, &j.Tenant, &j.Target, &j.Parent, &j.Payload, &j.State, &j.Attempt, &j.Pending, &j.Result, &j.Error, &j.Next)
	return j, err
}

func (s *Scheduler) Get(ctx context.Context, id string) (Job, error) {
	return scan(s.DB.QueryRow(ctx, `SELECT `+columns+` FROM sk_jobs WHERE id=$1`, id))
}

func (s *Scheduler) GetTx(ctx context.Context, tx pgx.Tx, id string) (Job, error) {
	return scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM sk_jobs WHERE id=$1`, id))
}

func (s *Scheduler) Deliver(ctx context.Context, j Job) error {
	spec := s.settings.Tasks[j.Kind]
	_, err := s.client.EnqueueContext(ctx, asynq.NewTask(j.Kind, []byte(j.ID)), asynq.TaskID(j.ID),
		asynq.Queue(j.Queue), asynq.Timeout(spec.Timeout), asynq.MaxRetry(spec.Retries))
	if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
		return err
	}
	_, err = s.DB.Exec(ctx, `UPDATE sk_jobs SET delivered_at=now() WHERE id=$1 AND delivered_at IS NULL`, j.ID)
	return err
}

// Dispatch attempts immediate delivery. The ledger retains jobs that could not be sent.
func (s *Scheduler) Dispatch(j Job) {
	select {
	case s.dispatchSlots <- struct{}{}:
	default:
		return
	}
	s.dispatched.Go(func() {
		defer func() { <-s.dispatchSlots }()
		ctx, cancel := context.WithTimeout(s.dispatchContext, s.settings.OperationTimeout)
		defer cancel()
		if err := s.Deliver(ctx, j); err != nil && s.dispatchContext.Err() == nil {
			s.log.Warn("deliver job", "job", j.ID, "error", err)
		}
	})
}

func Terminal(state string) bool {
	switch state {
	case "done", "failed", "dead", "cancelled":
		return true
	}
	return false
}

func (s *Scheduler) queueNames() []string {
	names := make([]string, 0, len(s.settings.Tasks))
	for _, pool := range s.settings.Pools {
		for queue := range pool.Queues {
			names = append(names, queue)
		}
	}
	return names
}
