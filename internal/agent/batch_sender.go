package agent

import models "github.com/Vitaly898/metricsCollector/internal/model"

// BatchSender отправляет готовый батч метрик выбранным транспортом.
// Реализация должна поддерживать параллельные вызовы SendBatch.
type BatchSender interface {
	// SendBatch возвращает nil после подтверждения доставки или для пустого батча.
	// Приращение PollCount уже включено в metrics; pollCount содержит счётчик снимка
	// и может использоваться отправителем для учёта подтверждений.
	SendBatch(metrics []models.Metrics, pollCount int64) error
}
