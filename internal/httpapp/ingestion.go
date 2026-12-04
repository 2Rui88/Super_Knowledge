package httpapp

import (
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"superknowledge/internal/ingestion"
	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
)

func (a App) ingestionAccess(w http.ResponseWriter, r *http.Request) bool {
	if !a.baseScope().AllowsLibraries(a.Principal.Tenant, []string{r.PathValue("library")}) {
		a.failure(w, kb.ErrForbidden)
		return false
	}
	return true
}

func (a App) ingestionStatus(w http.ResponseWriter, r *http.Request) {
	if !a.ingestionAccess(w, r) {
		return
	}
	status, err := a.Ingestion.Get(r.Context(), a.Principal.Tenant, r.PathValue("library"), r.PathValue("id"))
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, http.StatusOK, status)
}

func (a App) retryIngestion(w http.ResponseWriter, r *http.Request) {
	if !a.ingestionAccess(w, r) {
		return
	}
	status, err := a.Ingestion.Retry(r.Context(), a.Principal.Tenant, r.PathValue("library"), r.PathValue("id"))
	if errors.Is(err, ingestion.ErrSuperseded) {
		respond(w, http.StatusConflict, map[string]string{"error": "该入库任务已被更新的上传取代。"})
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, http.StatusAccepted, status)
}

func (a App) cancelIngestion(w http.ResponseWriter, r *http.Request) {
	if !a.ingestionAccess(w, r) {
		return
	}
	status, err := a.Ingestion.Cancel(r.Context(), a.Principal.Tenant, r.PathValue("library"), r.PathValue("id"))
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, http.StatusOK, status)
}

func (a App) authorizeAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.AdminToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+a.AdminToken)) != 1 {
			respond(w, http.StatusForbidden, map[string]string{"error": "需要管理员访问令牌。"})
			return
		}
		next(w, r)
	}
}

func (a App) queueStatus(w http.ResponseWriter, r *http.Request) {
	status, err := a.Queue.Stats(r.Context(), a.Principal.Tenant)
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, http.StatusOK, status)
}

func (a App) deadJobs(w http.ResponseWriter, r *http.Request) {
	if state := r.URL.Query().Get("state"); state != "" && state != "dead" {
		respond(w, http.StatusBadRequest, map[string]string{"error": "此接口仅查询死信。"})
		return
	}
	result, err := a.Queue.Dead(r.Context(), a.Principal.Tenant)
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, http.StatusOK, result)
}

func (a App) retryJob(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	job, err := a.Queue.Get(ctx, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && job.Tenant != a.Principal.Tenant {
		a.failure(w, kb.ErrForbidden)
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	if !jobs.Terminal(job.State) || job.State == "done" {
		respond(w, http.StatusConflict, map[string]string{"error": "只有已失败或取消的任务可重试。"})
		return
	}
	switch job.Kind {
	case jobs.AgentRun, jobs.Summary:
		next, err := a.Runs.Retry(ctx, job)
		if err != nil {
			a.failure(w, err)
			return
		}
		respond(w, http.StatusAccepted, next)
	default:
		next, err := a.Ingestion.RetryJob(ctx, job)
		if errors.Is(err, ingestion.ErrSuperseded) {
			respond(w, http.StatusConflict, map[string]string{"error": "该入库任务已被更新的上传取代。"})
			return
		}
		if err != nil {
			a.failure(w, err)
			return
		}
		respond(w, http.StatusAccepted, next)
	}
}
