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
	"strings"
	"time"

	"personAPI/internal/config"
	"personAPI/internal/logger"
	"personAPI/internal/models"

	"github.com/go-playground/validator/v10"
	"github.com/sony/gobreaker"
	"go.uber.org/zap"
)

var validate = validator.New()

type PersonHandler struct {
	db        *sql.DB
	apiClient *ExternalAPIClient
}

func NewPersonHandler(db *sql.DB, cfg *config.Config) *PersonHandler {
	client := &http.Client{
		Timeout: cfg.HTTPTimeout,
		Transport: &http.Transport{
			MaxIdleConns:        10,
			IdleConnTimeout:     30 * time.Second,
			MaxIdleConnsPerHost: 5,
		},
	}

	cbSettings := gobreaker.Settings{
		Name:        "ExternalAPI",
		MaxRequests: 5,
		Interval:    30 * time.Second,
		Timeout:     1 * time.Minute,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			failureRatio := float64(counts.TotalFailures) / float64(counts.Requests)
			return counts.Requests >= 3 && failureRatio >= 0.6
		},
		OnStateChange: func(name string, from, to gobreaker.State) {
			logger.Log.Warn("Circuit breaker state changed",
				zap.String("name", name),
				zap.String("from", from.String()),
				zap.String("to", to.String()))
		},
	}
	cb := gobreaker.NewCircuitBreaker(cbSettings)

	ageAPI := &AgeAPI{
		externalAPI: &externalAPI{
			client:  client,
			baseURL: cfg.ExternalAPI.AgifyURL,
			cb:      cb,
			logger:  logger.Log,
		},
	}

	genderAPI := &GenderAPI{
		externalAPI: &externalAPI{
			client:  client,
			baseURL: cfg.ExternalAPI.GenderizeURL,
			cb:      cb,
			logger:  logger.Log,
		},
	}

	nationalityAPI := &NationalityAPI{
		externalAPI: &externalAPI{
			client:  client,
			baseURL: cfg.ExternalAPI.NationalizeURL,
			cb:      cb,
			logger:  logger.Log,
		},
	}

	return &PersonHandler{
		db: db,
		apiClient: &ExternalAPIClient{
			ageAPI:         ageAPI,
			genderAPI:      genderAPI,
			nationalityAPI: nationalityAPI,
		},
	}
}

func (h *PersonHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createPerson(w, r)
	case http.MethodGet:
		if strings.HasSuffix(r.URL.Path, "/all") {
			h.getAllPersons(w, r)
		} else {
			h.getPersons(w, r)
		}
	default:
		respondWithError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// @Summary Создать человека
// @Description Создает запись о человеке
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

	if req.Emails == nil {
		req.Emails = []string{}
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

	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		logger.Log.Error("Failed to begin transaction", zap.Error(err))
		respondWithError(w, http.StatusInternalServerError, "Database operation failed")
		return
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()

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

	if len(req.Emails) > 0 {
		person.Emails = make([]models.Email, 0, len(req.Emails))
		for _, email := range req.Emails {
			var emailModel models.Email
			err = tx.QueryRowContext(r.Context(), `
				INSERT INTO emails (person_id, address)
				VALUES ($1, $2)
				RETURNING id, person_id, address, created_at`,
				person.ID, email,
			).Scan(
				&emailModel.ID,
				&emailModel.PersonID,
				&emailModel.Address,
				&emailModel.CreatedAt,
			)
			if err != nil {
				logger.Log.Error("Failed to insert email",
					zap.String("email", email),
					zap.Error(err))
				respondWithError(w, http.StatusInternalServerError, "Failed to save email addresses")
				return
			}
			person.Emails = append(person.Emails, emailModel)
		}
	}

	if err = tx.Commit(); err != nil {
		logger.Log.Error("Failed to commit transaction", zap.Error(err))
		respondWithError(w, http.StatusInternalServerError, "Database operation failed")
		return
	}

	logger.Log.Info("Person created",
		zap.Int("id", person.ID),
		zap.Int("emails_count", len(person.Emails)))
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

	for i := range persons {
		emailRows, err := h.db.QueryContext(ctx, `
			SELECT id, address, created_at
			FROM emails
			WHERE person_id = $1
			ORDER BY created_at`,
			persons[i].ID)
		if err != nil {
			logger.Log.Error("Failed to fetch emails",
				zap.Int("person_id", persons[i].ID),
				zap.Error(err))
			continue
		}

		for emailRows.Next() {
			var email models.Email
			if err := emailRows.Scan(
				&email.ID,
				&email.Address,
				&email.CreatedAt,
			); err != nil {
				logger.Log.Error("Email scanning error",
					zap.Int("person_id", persons[i].ID),
					zap.Error(err))
				continue
			}
			email.PersonID = persons[i].ID
			persons[i].Emails = append(persons[i].Emails, email)
		}
		emailRows.Close()
	}

	return persons, nil
}

// @Summary Получить всех пользователей
// @Description Возвращает полный список пользователей с их email-адресами
// @Tags persons
// @Produce json
// @Success 200 {object} map[string]interface{} "{\"data\": [models.Person], \"count\": число}"
// @Failure 500 {object} map[string]string "{\"error\": \"Database error\"}"
// @Router /persons/all [get]
func (h *PersonHandler) getAllPersons(w http.ResponseWriter, r *http.Request) {
	persons, err := h.fetchAllPersons(r.Context())
	if err != nil {
		logger.Log.Error("Failed to fetch all persons", zap.Error(err))
		respondWithError(w, http.StatusInternalServerError, "Database error")
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]interface{}{
		"data":  persons,
		"count": len(persons),
	})
}

func (h *PersonHandler) fetchAllPersons(ctx context.Context) ([]models.Person, error) {
	rows, err := h.db.QueryContext(ctx, `
        SELECT id, first_name, last_name, age, gender, nationality, created_at
        FROM persons
        ORDER BY created_at DESC`)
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

	for i := range persons {
		emailRows, err := h.db.QueryContext(ctx, `
            SELECT id, address, created_at
            FROM emails
            WHERE person_id = $1
            ORDER BY created_at`,
			persons[i].ID)
		if err != nil {
			logger.Log.Error("Failed to fetch emails",
				zap.Int("person_id", persons[i].ID),
				zap.Error(err))
			continue
		}

		for emailRows.Next() {
			var email models.Email
			if err := emailRows.Scan(
				&email.ID,
				&email.Address,
				&email.CreatedAt,
			); err != nil {
				logger.Log.Error("Email scanning error",
					zap.Int("person_id", persons[i].ID),
					zap.Error(err))
				continue
			}
			email.PersonID = persons[i].ID
			persons[i].Emails = append(persons[i].Emails, email)
		}
		emailRows.Close()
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
