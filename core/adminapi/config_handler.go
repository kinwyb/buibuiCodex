package adminapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

type revisionSummary struct {
	Revision  uint64    `json:"revision"`
	CreatedAt time.Time `json:"createdAt"`
	Note      string    `json:"note"`
	CreatedBy string    `json:"createdBy"`
	Active    bool      `json:"active"`
	Running   bool      `json:"running"`
}

func (s *Server) handleConfigRevisions(w http.ResponseWriter, r *http.Request) {
	revisions, err := s.opts.Config.ListRevisions(r.Context())
	if err != nil {
		writeConfigServiceError(w, err)
		return
	}
	activeRevision, err := s.opts.Config.ActiveRevision(r.Context())
	if err != nil {
		writeConfigServiceError(w, err)
		return
	}

	items := make([]revisionSummary, 0, len(revisions))
	runningRevision := s.RunningRevision()
	for _, revision := range revisions {
		items = append(items, revisionSummary{
			Revision:  revision.ID,
			CreatedAt: revision.CreatedAt,
			Note:      revision.Note,
			CreatedBy: revision.CreatedBy,
			Active:    revision.ID == activeRevision,
			Running:   revision.ID == runningRevision,
		})
	}
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"revisions":       items,
		"activeRevision":  activeRevision,
		"runningRevision": runningRevision,
		"pendingRestart":  activeRevision != runningRevision,
	}})
}

func (s *Server) handleConfigModule(w http.ResponseWriter, r *http.Request) {
	moduleName := r.PathValue("module")
	if !config.IsConfigModule(moduleName) {
		writeError(w, http.StatusNotFound, "module_not_found", "配置模块不存在")
		return
	}
	activeRevision, workRevision, snapshot, err := s.opts.Config.Module(r.Context(), moduleName)
	if err != nil {
		writeConfigServiceError(w, err)
		return
	}
	etag := fmt.Sprintf("%q", fmt.Sprint(workRevision))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-store")
	var candidateRevision uint64
	if workRevision != activeRevision {
		candidateRevision = workRevision
	}
	runningRevision := s.RunningRevision()
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"module":            snapshot.Module,
		"value":             snapshot.Value,
		"configuredSecrets": snapshot.ConfiguredSecrets,
		"revision":          workRevision,
		"activeRevision":    activeRevision,
		"candidateRevision": candidateRevision,
		"runningRevision":   runningRevision,
		"pendingRestart":    activeRevision != runningRevision,
		"etag":              etag,
	}})
}

func (s *Server) handleConfigModuleUpdate(w http.ResponseWriter, r *http.Request) {
	moduleName := r.PathValue("module")
	if !config.IsConfigModule(moduleName) {
		writeError(w, http.StatusNotFound, "module_not_found", "配置模块不存在")
		return
	}
	expectedRevision, ok := parseIfMatch(r.Header.Get("If-Match"))
	if !ok {
		writeError(w, http.StatusConflict, "config_version_conflict", "If-Match 与工作版本不一致")
		return
	}
	var update config.ModuleUpdate
	if err := decodeRequestJSON(r, &update, false); err != nil {
		writeFieldError(w, http.StatusUnprocessableEntity, "config_invalid", "配置校验失败", "body", err.Error())
		return
	}
	candidateRevision, activeRevision, err := s.opts.Config.UpdateModule(
		r.Context(),
		moduleName,
		expectedRevision,
		update,
	)
	if err != nil {
		writeConfigServiceError(w, err)
		return
	}
	runningRevision := s.RunningRevision()
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"revision":        candidateRevision,
		"activeRevision":  activeRevision,
		"runningRevision": runningRevision,
		"pendingRestart":  activeRevision != runningRevision,
	}})
}

func (s *Server) handleActivateRevision(w http.ResponseWriter, r *http.Request) {
	revisionID, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || revisionID == 0 {
		writeError(w, http.StatusNotFound, "revision_not_found", "配置版本不存在")
		return
	}
	expectedRevision, ok := parseIfMatch(r.Header.Get("If-Match"))
	if !ok {
		writeError(w, http.StatusConflict, "config_version_conflict", "If-Match 与 active revision 不一致")
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeRequestJSON(r, &body, true); err != nil {
		writeFieldError(w, http.StatusUnprocessableEntity, "config_invalid", "请求校验失败", "body", err.Error())
		return
	}
	_, runtime, err := s.opts.Config.ActivateIfMatch(
		r.Context(),
		revisionID,
		expectedRevision,
		body.Note,
	)
	if err != nil {
		writeConfigServiceError(w, err)
		return
	}
	result := HotApplyResult{
		RunningRevision: s.RunningRevision(),
		PendingRestart:  revisionID != s.RunningRevision(),
	}
	applyMode := "restart"
	if applier := s.hot(); applier != nil {
		result = applier.ApplyActivation(r.Context(), revisionID, runtime)
		s.running.Store(result.RunningRevision)
		switch {
		case result.PendingRestart && result.Applied:
			applyMode = "hot_restart"
		case result.PendingRestart:
			applyMode = "restart"
		default:
			applyMode = "hot"
		}
	}
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"activeRevision":  revisionID,
		"runningRevision": result.RunningRevision,
		"pendingRestart":  result.PendingRestart,
		"hotApplied":      result.Applied,
		"applyMode":       applyMode,
	}})
}

func parseIfMatch(value string) (uint64, bool) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "W/") {
		value = strings.TrimSpace(strings.TrimPrefix(value, "W/"))
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	if value == "" || strings.Contains(value, ",") || value == "*" {
		return 0, false
	}
	revision, err := strconv.ParseUint(value, 10, 64)
	if err != nil || revision == 0 {
		return 0, false
	}
	return revision, true
}

func decodeRequestJSON(r *http.Request, target any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return errors.New("request body is required")
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		if allowEmpty {
			return nil
		}
		return errors.New("request body is required")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("request body contains multiple JSON values")
		}
		return err
	}
	return nil
}

func writeConfigServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, config.ErrConfigVersionConflict):
		writeError(w, http.StatusConflict, "config_version_conflict", "If-Match 与当前配置版本不一致")
	case errors.Is(err, db.ErrConfigRevisionNotFound), errors.Is(err, db.ErrConfigActiveNotFound):
		writeError(w, http.StatusNotFound, "revision_not_found", "配置版本不存在")
	case errors.Is(err, config.ErrConfigDecrypt):
		writeError(w, http.StatusUnprocessableEntity, "config_decrypt_failed", "配置解密失败")
	case errors.Is(err, config.ErrConfigChecksum), errors.Is(err, config.ErrConfigSchemaVersion):
		writeError(w, http.StatusUnprocessableEntity, "config_invalid", "配置版本无效")
	default:
		var validationErr *config.ValidationError
		if errors.As(err, &validationErr) {
			writeFieldError(
				w,
				http.StatusUnprocessableEntity,
				"config_invalid",
				"配置校验失败",
				validationErr.Path,
				validationErr.Problem,
			)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "配置操作失败")
	}
}
