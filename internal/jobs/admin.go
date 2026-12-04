package jobs

import (
	"context"
	"sort"
	"time"
)

type QueueStats struct {
	Name              string         `json:"queue"`
	Pending           int            `json:"pending"`
	Active            int            `json:"active"`
	OldestWaitSeconds float64        `json:"oldest_wait_seconds"`
	RedisAvailable    bool           `json:"redis_available"`
	Ledger            map[string]int `json:"ledger"`
}

func (s *Scheduler) Stats(ctx context.Context, tenant string) ([]QueueStats, error) {
	var stats []QueueStats
	names, redisErr := s.inspector.Queues()
	exists := make(map[string]bool, len(names))
	for _, name := range names {
		exists[name] = true
	}
	for _, pool := range s.settings.Pools {
		for name := range pool.Queues {
			stat := QueueStats{Name: name, Ledger: map[string]int{}, RedisAvailable: redisErr == nil}
			if exists[name] {
				info, err := s.inspector.GetQueueInfo(name)
				if err != nil {
					stat.RedisAvailable = false
				} else {
					stat.Pending, stat.Active, stat.OldestWaitSeconds = info.Pending, info.Active, info.Latency.Seconds()
				}
			}
			rows, err := s.DB.Query(ctx, `SELECT state,count(*) FROM sk_jobs WHERE tenant=$1 AND queue=$2 GROUP BY state`, tenant, name)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var state string
				var count int
				if err := rows.Scan(&state, &count); err != nil {
					rows.Close()
					return nil, err
				}
				stat.Ledger[state] = count
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			stats = append(stats, stat)
		}
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Name < stats[j].Name })
	return stats, nil
}

type DeadJob struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Queue   string    `json:"queue"`
	Target  string    `json:"target"`
	Attempt int       `json:"attempt"`
	Error   string    `json:"error"`
	Created time.Time `json:"created_at"`
}

func (s *Scheduler) Dead(ctx context.Context, tenant string) ([]DeadJob, error) {
	rows, err := s.DB.Query(ctx, `SELECT d.job_id,j.kind,j.queue,j.target,d.attempt,d.error,d.created_at
  FROM sk_dead_letters d JOIN sk_jobs j ON j.id=d.job_id WHERE j.tenant=$1
  ORDER BY d.created_at DESC,d.job_id LIMIT $2`, tenant, s.settings.BatchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []DeadJob{}
	for rows.Next() {
		var j DeadJob
		if err := rows.Scan(&j.ID, &j.Kind, &j.Queue, &j.Target, &j.Attempt, &j.Error, &j.Created); err != nil {
			return nil, err
		}
		result = append(result, j)
	}
	return result, rows.Err()
}
