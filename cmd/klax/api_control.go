package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/PiDmitrius/klax/internal/turnaudit"
)

// A turn publishes immutable boundary replies before closing their channels; HTTP never runs on the executor.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	status  int
}

func apiFailure(code string) *apiError {
	status, message := http.StatusInternalServerError, "Не удалось подготовить выполнение"
	switch code {
	case "read-only":
		status, message = http.StatusForbidden, "Доступ разрешён только для чтения"
	case "session-deleted":
		status, message = http.StatusNotFound, "Сессия удалена"
	case "session-not-found":
		status, message = http.StatusNotFound, "Сессия не найдена"
	case "result-unavailable":
		status, message = http.StatusConflict, "Результат этой границы недоступен"
	case "aborted":
		status, message = http.StatusConflict, "Сообщение удалено из очереди"
	case "cancelled":
		status, message = http.StatusConflict, "Сообщение отменено"
	case "not-queued":
		status, message = http.StatusConflict, "Сообщение уже не в очереди"
	case "audit-start-failed":
		message = "Стартовый гейт отклонил выполнение"
	case "attachments-missing":
		message = "Не удалось подготовить вложения"
	case turnErrTranscriptMissing:
		message = turnErrText(code)
	case "result-save-failed":
		message = "Не удалось сохранить результат хода"
	case "enqueue-failed":
		message = "Не удалось сохранить сообщение"
	case "cancel-failed":
		message = "Не удалось отменить сообщение"
	case "read-save-failed":
		message = "Не удалось сохранить отметку прочитанного"
	case "settings-save-failed":
		message = "Не удалось сохранить настройки"
	case "reorder-save-failed":
		message = "Не удалось сохранить порядок вкладок"
	case "close-save-failed":
		message = "Не удалось сохранить закрытие сессии"
	}
	return &apiError{Code: code, Message: message, status: status}
}

func apiFail(w http.ResponseWriter, status int, code, message string) {
	writeAPIError(w, &apiError{Code: code, Message: message, status: status})
}

func writeAPIError(w http.ResponseWriter, err *apiError) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(err.status)
	_ = json.NewEncoder(w).Encode(struct {
		Error *apiError `json:"error"`
	}{err})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// readBody decodes a request into value; false means it was refused and the refusal is sent.
func readBody(w http.ResponseWriter, r *http.Request, value any, allowEmpty bool) bool {
	if err := decodeAPIRequest(r.Body, value, allowEmpty); err != nil {
		apiFail(w, http.StatusBadRequest, "bad-request", "Некорректный запрос")
		return false
	}
	return true
}

func optionalNonemptyString(raw json.RawMessage, field, fallback string) (string, *apiError) {
	if raw == nil {
		return fallback, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" {
		return "", &apiError{Code: "invalid-" + strings.ReplaceAll(field, "_", "-"), Message: "Поле " + field + " должно быть непустой строкой", status: http.StatusBadRequest}
	}
	return value, nil
}

func optionalBool(raw json.RawMessage, field string) (bool, *apiError) {
	if raw == nil {
		return false, nil
	}
	var value bool
	if json.Unmarshal(raw, &value) == nil {
		return value, nil
	}
	return false, &apiError{Code: "invalid-" + strings.ReplaceAll(field, "_", "-"), Message: "Поле " + field + " должно быть логическим значением", status: http.StatusBadRequest}
}

func (s *uiServer) requireSession(w http.ResponseWriter, sk string, klaxID string) bool {
	if s.d.store.Get(sk, klaxID) == nil {
		writeAPIError(w, apiFailure("session-not-found"))
		return false
	}
	return true
}

type boundaryReply struct {
	event    *turnaudit.Event
	warnings []apiWarning
	err      *apiError
}
type apiWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type turnBoundary struct {
	done  chan struct{}
	reply boundaryReply
}
type turnWait struct {
	mu            sync.Mutex
	start, finish turnBoundary
}

func newTurnWait() *turnWait {
	return &turnWait{start: turnBoundary{done: make(chan struct{})}, finish: turnBoundary{done: make(chan struct{})}}
}
func (t *turnWait) publish(finish bool, reply boundaryReply) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	b := &t.start
	if finish {
		b = &t.finish
	}
	select {
	case <-b.done:
		return
	default:
	}
	b.reply = reply
	close(b.done)
}
func (t *turnWait) fail(code string) {
	if t == nil {
		return
	}
	reply := boundaryReply{err: apiFailure(code)}
	t.publish(false, reply)
	t.publish(true, reply)
}

type sendAdmission struct {
	read       bool // the sender already read the message (the web UI that typed it)
	completion *turnWait
	err        *apiError
}

func awaitTurn(w http.ResponseWriter, r *http.Request, t *turnWait, boundary string) {
	if t == nil {
		writeAPIError(w, apiFailure("result-unavailable"))
		return
	}
	b := &t.start
	if boundary == "finish" {
		b = &t.finish
	}
	select {
	case <-r.Context().Done():
		return
	case <-b.done:
	}
	if r.Context().Err() != nil {
		return
	}
	if b.reply.err != nil {
		writeAPIError(w, b.reply.err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		*turnaudit.Event
		Warnings []apiWarning `json:"warnings,omitempty"`
	}{b.reply.event, b.reply.warnings})
}

func decodeAPIRequest(body io.Reader, value any, allowEmpty bool) error {
	decoder := json.NewDecoder(body)
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil {
		if allowEmpty && err == io.EOF {
			return nil
		}
		return err
	}
	if fields == nil {
		return fmt.Errorf("expected one JSON object")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("expected one JSON object")
	}
	for field, raw := range fields {
		tokens := json.NewDecoder(bytes.NewReader(raw))
		for {
			token, err := tokens.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if token == nil {
				return fmt.Errorf("field %q must not contain null", field)
			}
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	return strict.Decode(value)
}

const retainedTurnResults = 64

func (sr *sessionRunner) pruneResultsLocked() {
	for len(sr.results) > retainedTurnResults {
		var oldest int64
		for seq, result := range sr.results {
			select {
			case <-result.finish.done:
				if oldest == 0 || seq < oldest {
					oldest = seq
				}
			default:
			}
		}
		if oldest == 0 {
			return
		}
		delete(sr.results, oldest)
	}
}
