// @title Persons API
// @version 1.0
// @description API для работы с данными людей

// @contact.name API Support
// @contact.url http://example.com/support
// @contact.email support@example.com

// @license.name Apache 2.0
// @license.url http://www.apache.org/licenses/LICENSE-2.0.html

// @host localhost:8080
// @BasePath /
// @schemes http
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"personAPI/internal/config"
	"personAPI/internal/logger"
	"personAPI/internal/models"

	"github.com/go-playground/validator/v10"
	"go.uber.org/zap"
)

var validate = validator.New()

type PersonHandler struct {
	db        *sql.DB
	apiClient *ExternalAPIClient
}

func NewPersonHandler(db *sql.DB, cfg *config.Config) *PersonHandler {
	return &PersonHandler{
		db:        db,
		apiClient: NewExternalAPIClient(cfg),
	}
}

func (h *PersonHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createPerson(w, r)
	case http.MethodGet:
		h.getPersons(w, r)
	default:
		respondWithError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// @Summary Создать человека
// @Description Создает запись о человеке с автоматическим определением возраста, пола и национальности
// @Tags persons
// @Accept json
// @Produce json
// @Param person body models.PersonRequest true "Данные человека"
// @Success 201 {object} models.Person
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /persons [post]
func (h *PersonHandler) createPerson(w http.ResponseWriter, r *http.Request) {
	var req models.PersonRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.Log.Warn("Failed to decode request", zap.Error(err))
		respondWithError(w, http.StatusBadRequest, "Invalid JSON format")
		return
	}

	if err := validate.Struct(req); err != nil {
		logger.Log.Warn("Validation failed", zap.Error(err))
		respondWithError(w, http.StatusBadRequest, err.Error())
		return
	}

	age, err := h.apiClient.GetAge(r.Context(), req.FirstName)
	if err != nil {
		logger.Log.Error("Failed to get age", zap.Error(err))
		respondWithError(w, http.StatusFailedDependency, "Failed to get age data")
		return
	}

	gender, err := h.apiClient.GetGender(r.Context(), req.FirstName)
	if err != nil {
		logger.Log.Error("Failed to get gender", zap.Error(err))
		respondWithError(w, http.StatusFailedDependency, "Failed to get gender data")
		return
	}

	nationality, err := h.apiClient.GetNationality(r.Context(), req.LastName)
	if err != nil {
		logger.Log.Error("Failed to get nationality", zap.Error(err))
		respondWithError(w, http.StatusFailedDependency, "Failed to get nationality data")
		return
	}

	var person models.Person
	err = h.db.QueryRowContext(r.Context(), `
		INSERT INTO persons (first_name, last_name, age, gender, nationality) 
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, first_name, last_name, age, gender, nationality, created_at`,
		req.FirstName, req.LastName, age, gender, nationality,
	).Scan(
		&person.ID,
		&person.FirstName,
		&person.LastName,
		&person.Age,
		&person.Gender,
		&person.Nationality,
		&person.CreatedAt,
	)

	if err != nil {
		logger.Log.Error("Database error", zap.Error(err))
		respondWithError(w, http.StatusInternalServerError, "Database operation failed")
		return
	}

	logger.Log.Info("Person created", zap.Int("id", person.ID))
	respondWithJSON(w, http.StatusCreated, person)
}

// @Summary Получить список людей
// @Description Возвращает список людей по фамилии
// @Tags persons
// @Produce json
// @Param last_name query string true "Фамилия для поиска (минимум 2 символа)"
// @Success 200 {object} map[string]interface{} "{\"data\": [models.Person], \"count\": число}"
// @Failure 400 {object} map[string]string "{\"error\": \"Parameter 'last_name' is required\"}"
// @Failure 500 {object} map[string]string "{\"error\": \"Database error\"}"
// @Router /persons [get]
func (h *PersonHandler) getPersons(w http.ResponseWriter, r *http.Request) {
	lastName := r.URL.Query().Get("last_name")
	if lastName == "" {
		respondWithError(w, http.StatusBadRequest, "Parameter 'last_name' is required")
		return
	}

	persons, err := h.fetchPersons(r.Context(), lastName)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Database error")
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]interface{}{
		"data":  persons,
		"count": len(persons),
	})
}

func (h *PersonHandler) fetchPersons(ctx context.Context, lastName string) ([]models.Person, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT id, first_name, last_name, age, gender, nationality, created_at
		FROM persons 
		WHERE last_name = $1
		ORDER BY created_at DESC`,
		lastName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var persons []models.Person
	for rows.Next() {
		var p models.Person
		if err := rows.Scan(
			&p.ID,
			&p.FirstName,
			&p.LastName,
			&p.Age,
			&p.Gender,
			&p.Nationality,
			&p.CreatedAt,
		); err != nil {
			logger.Log.Error("Data scanning error", zap.Error(err))
			continue
		}
		persons = append(persons, p)
	}

	return persons, nil
}

func respondWithJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		logger.Log.Error("Failed to encode response", zap.Error(err))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

func respondWithError(w http.ResponseWriter, status int, message string) {
	respondWithJSON(w, status, map[string]string{"error": message})
}
