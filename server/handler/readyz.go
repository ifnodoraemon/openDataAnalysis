package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/config"
)

// ReadyzHandler probes metadata DB, object storage, and python-executor with
// short timeouts to report readiness for traffic.
func ReadyzHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	checks := map[string]string{}
	ready := true

	if metadataStore == nil || metadataStore.DB == nil {
		checks["metadata_db"] = "not_initialized"
		ready = false
	} else if err := metadataStore.DB.PingContext(ctx); err != nil {
		checks["metadata_db"] = "unavailable"
		ready = false
	} else {
		checks["metadata_db"] = "ok"
	}

	if fileService == nil || fileService.Storage == nil {
		checks["object_storage"] = "not_initialized"
		ready = false
	} else if _, err := fileService.Storage.Exists(ctx, "__readyz_probe__"); err != nil {
		checks["object_storage"] = "unavailable"
		ready = false
	} else {
		checks["object_storage"] = "ok"
	}

	pythonURL := ""
	if config.Cfg != nil {
		pythonURL = strings.TrimSpace(config.Cfg.PythonMCPURL)
	}
	if pythonURL == "" {
		checks["python_executor"] = "not_configured"
		ready = false
	} else if err := probePythonExecutor(ctx, pythonURL); err != nil {
		checks["python_executor"] = "unavailable"
		ready = false
	} else {
		checks["python_executor"] = "ok"
	}

	status := "ready"
	code := http.StatusOK
	if !ready {
		status = "not_ready"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]interface{}{
		"status": status,
		"checks": checks,
	})
}

func probePythonExecutor(ctx context.Context, baseURL string) error {
	healthURL := strings.TrimRight(baseURL, "/") + "/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return http.ErrHandlerTimeout
	}
	return nil
}
