package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"personAPI/internal/config"
	"personAPI/internal/logger"

	"github.com/sony/gobreaker"
	"go.uber.org/zap"
)

const (
	maxRetries     = 3
	initialTimeout = 1 * time.Second
	maxTimeout     = 5 * time.Second
)

var (
	ErrAPIUnavailable   = errors.New("external API unavailable")
	ErrInvalidResponse  = errors.New("invalid API response")
	ErrUnexpectedStatus = errors.New("unexpected status code")
	ErrRateLimited      = errors.New("rate limit exceeded")
	ErrTimeout          = errors.New("request timeout")
)

type APIError struct {
	URL         string
	Method      string
	StatusCode  int
	Response    string
	InternalErr error
}

func (e *APIError) Error() string {
	return fmt.Sprintf("API call failed: %s %s (status: %d). Response: %s. Internal: %v",
		e.Method, e.URL, e.StatusCode, e.Response, e.InternalErr)
}

func (e *APIError) Unwrap() error {
	return e.InternalErr
}

type ExternalAPIClient struct {
	client    *http.Client
	agifyURL  string
	genderURL string
	nationURL string
	cb        *gobreaker.CircuitBreaker
}

func NewExternalAPIClient(cfg *config.Config) *ExternalAPIClient {
	logger.Log.Info("Creating external API client",
		zap.String("agify_url", cfg.ExternalAPI.AgifyURL),
		zap.String("genderize_url", cfg.ExternalAPI.GenderizeURL),
		zap.String("nationalize_url", cfg.ExternalAPI.NationalizeURL),
		zap.Duration("timeout", cfg.HTTPTimeout))

	cb := gobreaker.NewCircuitBreaker(gobreaker.Settings{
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
	})

	return &ExternalAPIClient{
		client: &http.Client{
			Timeout: cfg.HTTPTimeout,
			Transport: &http.Transport{
				MaxIdleConns:        10,
				IdleConnTimeout:     30 * time.Second,
				DisableCompression:  false,
				DisableKeepAlives:   false,
				MaxIdleConnsPerHost: 5,
			},
		},
		agifyURL:  cfg.ExternalAPI.AgifyURL,
		genderURL: cfg.ExternalAPI.GenderizeURL,
		nationURL: cfg.ExternalAPI.NationalizeURL,
		cb:        cb,
	}
}

func (c *ExternalAPIClient) GetAge(ctx context.Context, name string) (int, error) {
	type ageResponse struct {
		Age   int    `json:"age"`
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	url := fmt.Sprintf("%s?name=%s", c.agifyURL, url.QueryEscape(name))
	logger.Log.Info("Fetching age data", zap.String("name", name))

	var result ageResponse
	if err := c.callAPI(ctx, url, &result); err != nil {
		logger.Log.Error("Failed to get age data",
			zap.String("name", name),
			zap.Error(err))
		return 0, fmt.Errorf("age API failed: %w", err)
	}

	if result.Age <= 0 {
		logger.Log.Warn("Invalid age received",
			zap.String("name", name),
			zap.Int("age", result.Age),
			zap.Int("count", result.Count))
		return 0, fmt.Errorf("%w: invalid age %d (count: %d)",
			ErrInvalidResponse, result.Age, result.Count)
	}

	logger.Log.Info("Age data received",
		zap.String("name", name),
		zap.Int("age", result.Age),
		zap.Int("count", result.Count))
	return result.Age, nil
}

func (c *ExternalAPIClient) GetGender(ctx context.Context, name string) (string, error) {
	type genderResponse struct {
		Gender      string  `json:"gender"`
		Probability float64 `json:"probability"`
		Count       int     `json:"count"`
	}

	url := fmt.Sprintf("%s?name=%s", c.genderURL, url.QueryEscape(name))
	logger.Log.Info("Fetching gender data", zap.String("name", name))

	var result genderResponse
	if err := c.callAPI(ctx, url, &result); err != nil {
		logger.Log.Error("Failed to get gender data",
			zap.String("name", name),
			zap.Error(err))
		return "", fmt.Errorf("gender API failed: %w", err)
	}

	if result.Probability < 0.7 {
		logger.Log.Warn("Low gender probability",
			zap.String("name", name),
			zap.Float64("probability", result.Probability),
			zap.Int("count", result.Count))
	}

	if result.Gender == "" {
		logger.Log.Warn("Empty gender received",
			zap.String("name", name),
			zap.Int("count", result.Count))
		return "", fmt.Errorf("%w: empty gender (count: %d)",
			ErrInvalidResponse, result.Count)
	}

	logger.Log.Info("Gender data received",
		zap.String("name", name),
		zap.String("gender", result.Gender),
		zap.Float64("probability", result.Probability),
		zap.Int("count", result.Count))
	return result.Gender, nil
}

func (c *ExternalAPIClient) GetNationality(ctx context.Context, name string) (string, error) {
	type country struct {
		CountryID   string  `json:"country_id"`
		Probability float64 `json:"probability"`
	}

	type nationResponse struct {
		Country []country `json:"country"`
		Name    string    `json:"name"`
		Count   int       `json:"count"`
	}

	url := fmt.Sprintf("%s?name=%s", c.nationURL, url.QueryEscape(name))
	logger.Log.Info("Fetching nationality data", zap.String("name", name))

	var result nationResponse
	if err := c.callAPI(ctx, url, &result); err != nil {
		logger.Log.Error("Failed to get nationality data",
			zap.String("name", name),
			zap.Error(err))
		return "", fmt.Errorf("nationality API failed: %w", err)
	}

	if len(result.Country) == 0 {
		logger.Log.Warn("No countries data received",
			zap.String("name", name),
			zap.Int("count", result.Count))
		return "", fmt.Errorf("%w: no countries data (count: %d)",
			ErrInvalidResponse, result.Count)
	}

	topCountry := result.Country[0]
	if topCountry.CountryID == "" {
		logger.Log.Warn("Empty country code received",
			zap.String("name", name),
			zap.Int("count", result.Count))
		return "", fmt.Errorf("%w: empty country code (count: %d)",
			ErrInvalidResponse, result.Count)
	}

	logger.Log.Info("Nationality data received",
		zap.String("name", name),
		zap.String("country", topCountry.CountryID),
		zap.Float64("probability", topCountry.Probability),
		zap.Int("count", result.Count))
	return topCountry.CountryID, nil
}

func (c *ExternalAPIClient) callAPI(ctx context.Context, url string, result interface{}) error {
	res, err := c.cb.Execute(func() (interface{}, error) {
		return nil, c.callWithRetry(ctx, url, result)
	})

	if err != nil {
		return err
	}

	if res != nil {
		return res.(error)
	}
	return nil
}

func (c *ExternalAPIClient) callWithRetry(ctx context.Context, url string, result interface{}) error {
	var lastErr error
	timeout := initialTimeout

	for i := 0; i < maxRetries; i++ {
		select {
		case <-ctx.Done():
			logger.Log.Warn("Context cancelled during API call",
				zap.String("url", url),
				zap.Error(ctx.Err()))
			return fmt.Errorf("%w: %v", ErrTimeout, ctx.Err())
		default:
		}

		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			logger.Log.Error("Failed to create request",
				zap.String("url", url),
				zap.Error(err))
			return fmt.Errorf("failed to create request: %w", err)
		}

		logger.Log.Debug("Making API request",
			zap.String("url", url),
			zap.Int("attempt", i+1))

		start := time.Now()
		resp, err := c.client.Do(req)
		duration := time.Since(start)

		if err != nil {
			lastErr = &APIError{
				URL:         url,
				Method:      "GET",
				InternalErr: err,
			}

			logger.Log.Warn("API request failed",
				zap.String("url", url),
				zap.Int("attempt", i+1),
				zap.Duration("duration", duration),
				zap.Error(err))

			time.Sleep(timeout)
			timeout = minDuration(timeout*2, maxTimeout)
			continue
		}

		logger.Log.Debug("API response received",
			zap.String("url", url),
			zap.Int("status", resp.StatusCode),
			zap.Duration("duration", duration))

		defer func() {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			logger.Log.Error("Failed to read response body",
				zap.String("url", url),
				zap.Error(err))
			return fmt.Errorf("failed to read response: %w", err)
		}

		if resp.StatusCode != http.StatusOK {
			lastErr = &APIError{
				URL:        url,
				Method:     "GET",
				StatusCode: resp.StatusCode,
				Response:   string(body),
			}

			if resp.StatusCode == http.StatusTooManyRequests {
				logger.Log.Warn("Rate limited by API",
					zap.String("url", url),
					zap.Int("status", resp.StatusCode))
				return fmt.Errorf("%w: %s", ErrRateLimited, url)
			}

			if resp.StatusCode >= 500 {
				logger.Log.Warn("API server error",
					zap.String("url", url),
					zap.Int("status", resp.StatusCode),
					zap.String("response", string(body)))
				time.Sleep(timeout)
				timeout = minDuration(timeout*2, maxTimeout)
				continue
			}

			logger.Log.Error("API returned error status",
				zap.String("url", url),
				zap.Int("status", resp.StatusCode),
				zap.String("response", string(body)))
			return lastErr
		}

		if err := json.Unmarshal(body, result); err != nil {
			logger.Log.Error("Failed to decode API response",
				zap.String("url", url),
				zap.ByteString("body", body),
				zap.Error(err))
			return fmt.Errorf("failed to decode response: %w", err)
		}

		logger.Log.Debug("API call successful",
			zap.String("url", url),
			zap.Any("result", result))
		return nil
	}

	logger.Log.Error("Max retries exceeded for API call",
		zap.String("url", url),
		zap.Int("max_retries", maxRetries),
		zap.Error(lastErr))
	return fmt.Errorf("max retries exceeded for %s: %w", url, lastErr)
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
