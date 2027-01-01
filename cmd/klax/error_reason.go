package main

import (
	"context"
	"errors"

	"github.com/PiDmitrius/klax/internal/runner"
)

const (
	turnErrAborted            = "aborted"
	turnErrCancelled          = "cancelled"
	turnErrInterrupted        = "interrupted" // klax itself ended before the turn did
	turnErrAttachmentsMissing = "attachments-missing"
	turnErrTranscriptMissing  = "transcript-missing"
	turnErrRunStartFailed     = "run-start-failed"
	turnErrBackendMissing     = "backend-missing"
	turnErrCWDMissing         = "cwd-missing"
	turnErrBackendFailed      = "backend-failed"
	turnErrAuditStartFailed   = "audit-start-failed"
	turnWarnAuditFinishFailed = "audit-finish-failed"
	turnWarnAuditFinishText   = "Не удалось записать событие завершения хода в аудит"
)

var errTranscriptMissing = errors.New(turnErrTranscriptMissing)

func turnErrorReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return turnErrAborted
	case errors.Is(err, runner.ErrNotInstalled):
		return turnErrBackendMissing
	case errors.Is(err, runner.ErrNoWorkDir):
		return turnErrCWDMissing
	}
	switch err.Error() {
	case turnErrInterrupted, turnErrAttachmentsMissing, turnErrTranscriptMissing, turnErrRunStartFailed, turnErrAuditStartFailed:
		return err.Error()
	default:
		return turnErrBackendFailed
	}
}

// turnErrText is what a person reads for a reason, on the page and in a messenger alike.
func turnErrText(reason string) string {
	switch reason {
	case "", turnErrAborted:
		return "Прервано"
	case turnErrCancelled:
		return "Отменено"
	case turnErrInterrupted:
		return "Служба остановилась посреди хода, ответ может быть неполным"
	case turnErrAttachmentsMissing:
		return "Вложения недоступны, сообщение не обработано"
	case turnErrTranscriptMissing:
		return "Журнал этой сессии у агента не найден, продолжить её нельзя. Создайте новую"
	case turnErrRunStartFailed:
		return "Не удалось зафиксировать запуск, сообщение не обработано"
	case turnErrBackendMissing:
		return "Агент не установлен, сообщение не обработано"
	case turnErrCWDMissing:
		return "Рабочий каталог сессии не найден, сообщение не обработано"
	case turnErrBackendFailed:
		return "Агент остановился, не закончив ответ"
	case turnErrAuditStartFailed:
		return "Ошибка инфраструктуры аудита: запрос не был запущен"
	}
	return reason
}
