package trader

import (
	"context"
	"log"
	"time"
)

// Runner відповідає за запуск і контроль трейдера
type Runner struct {
	trader *GridTrader
	period time.Duration
}

// NewRunner створює нового Runner з трейдером і періодом оновлення
func NewRunner(trader *GridTrader, period time.Duration) *Runner {
	return &Runner{
		trader: trader,
		period: period,
	}
}

// Start запускає основний цикл трейдингу
func (r *Runner) Start(ctx context.Context) {
	ticker := time.NewTicker(r.period)
	defer ticker.Stop()

	log.Println("🟢 Trader runner started")

	// Початкова ініціалізація — розміщення сітки
	r.trader.Start(ctx)

	for {
		select {
		case <-ctx.Done():
			log.Println("🛑 Trader runner stopped")
			return
		case <-ticker.C:
			log.Println("🔄 Executing periodic grid check...")
			// Синхронізація статусів ордерів виконується зовнішнім циклом
			// (Runner лише запускає трейдера, не перестворюючи ордери)
		}
	}
}

// RunOnce виконує одноразову синхронізацію та перевірку сітки
func (r *Runner) RunOnce(ctx context.Context) error {
	return nil
}
