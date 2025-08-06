package api

import (
	"database/sql"
	"net/http"
)

// @Summary Проверка здоровья сервиса
// @Description Проверяет доступность базы данных
// @Tags utils
// @Produce json
// @Success 200 {object} map[string]string "{"status":"OK"}"
// @Failure 503 {object} map[string]string "{"status":"DB unavailable"}"
// @Router /health [get]
func HealthHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"status":"DB unavailable"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"OK"}`))
	}
}
